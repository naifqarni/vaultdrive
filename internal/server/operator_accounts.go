package server

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Operator accounts of the admin panel (docs/admin.md, "Operators").
//
// Each person who runs the server has their own account: a name, a
// password and an authenticator app (TOTP), all three needed to sign in.
// A new account starts pending with a one-time setup code, valid for a day,
// that its owner uses once to choose the password and register the app;
// nobody else ever sees either. The setup code comes from another operator
// in the panel, from "vaultdrive operator add" on the server, or, for the
// first account of a server that used the old shared token
// (VAULTDRIVE_ADMIN_TOKEN), from that token. Once one operator is active the
// shared token signs nothing in any more.

const (
	operatorPending  = 0
	operatorActive   = 1
	operatorDisabled = 2

	operatorEnrollTTL   = 24 * time.Hour
	minOperatorPassword = 12
	maxOperatorPassword = 1024

	// Personal API tokens: "vdop_" and 32 random bytes.
	operatorTokenPrefix  = "vdop_"
	operatorTokenDays    = 90
	maxOperatorTokenDays = 365

	// cliOperator is the actor of the operator commands, which run on the
	// server with access to its database.
	cliOperator = "cli"

	// bootstrapActor is the creator of an account made with the old shared
	// token.
	bootstrapActor = "shared admin token"
)

// operatorPasswordIterations is the PBKDF2-SHA256 work factor of new
// password hashes (OWASP's 2023 figure). The stored hash carries its own
// count, so raising it later keeps old hashes working.
var operatorPasswordIterations = 600_000

var reOperatorName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

var (
	errOperatorName   = errors.New("an operator name is 1 to 64 lower-case letters, digits, dots, dashes or underscores, starting with a letter or digit")
	errOperatorExists = errors.New("there is already an operator with that name")
	errNoOperator     = errors.New("no such operator")
	errLastOperator   = errors.New("this is the only active operator; add another one first")
	errNotDisabled    = errors.New("this operator is not disabled")
	errIsDisabled     = errors.New("this operator is disabled already")
	errNeverSetUp     = errors.New("this operator never finished setting up; reset them for a new setup code")
)

// normOperatorName lower-cases and checks an operator name.
func normOperatorName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !reOperatorName.MatchString(name) {
		return "", errOperatorName
	}
	return name, nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// randomCode is n random bytes in lower-case base32, without padding.
func randomCode(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return strings.ToLower(base32NoPad.EncodeToString(b))
}

func randomOperatorID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return "op_" + hex.EncodeToString(b)
}

// hashOperatorPassword hashes a password as
// pbkdf2-sha256$ITERATIONS$SALT$KEY (salt and key in unpadded base64url).
func hashOperatorPassword(password string) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, password, salt, operatorPasswordIterations, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return "pbkdf2-sha256$" + strconv.Itoa(operatorPasswordIterations) + "$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key), nil
}

// dummyOperatorHash is checked against when the name is unknown, so a wrong
// name takes as long as a wrong password.
var dummyOperatorHash, _ = hashOperatorPassword("not a password, only for timing")

func checkOperatorPassword(stored, password string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(p[1])
	if err != nil || iter < 1000 || iter > 10_000_000 {
		return false
	}
	enc := base64.RawURLEncoding
	salt, err1 := enc.DecodeString(p[2])
	want, err2 := enc.DecodeString(p[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

func checkOperatorPasswordRules(password string) error {
	switch {
	case len(password) < minOperatorPassword:
		return fmt.Errorf("the password must be at least %d characters long", minOperatorPassword)
	case len(password) > maxOperatorPassword:
		return errors.New("the password is too long")
	}
	return nil
}

// totpURI is the otpauth:// address an authenticator app takes.
func totpURI(name, secret string) string {
	label := url.PathEscape("vaultdrive admin:" + name)
	return "otpauth://totp/" + label + "?secret=" + secret + "&issuer=" + url.QueryEscape("vaultdrive admin") +
		"&algorithm=SHA1&digits=6&period=30"
}

func activeOperators(q interface {
	QueryRow(string, ...any) *sql.Row
}) (int64, error) {
	var n int64
	err := q.QueryRow(`SELECT COUNT(*) FROM operators WHERE status=?`, operatorActive).Scan(&n)
	return n, err
}

// newEnrollment makes a pending account (create), or puts an existing one
// back to pending, with a fresh setup code, and ends its sessions and
// tokens. by is who did it, kept as the creator of a new account. A
// bootstrap run again takes over the pending account the last one made. An
// account is put back to pending only if another active operator is left,
// unless allowLast (the command line, which needs the database anyway).
func newEnrollment(tx *sql.Tx, name, by, code string, create, allowLast bool) (id string, err error) {
	now := store.Now()
	exp := time.Now().Add(operatorEnrollTTL).Unix()
	var status int
	var createdBy string
	err = tx.QueryRow(`SELECT id, status, created_by FROM operators WHERE name=?`, name).Scan(&id, &status, &createdBy)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !create {
			return "", errNoOperator
		}
		id = randomOperatorID()
		_, err = tx.Exec(`INSERT INTO operators(id,name,status,enroll_hash,enroll_expires,created,created_by) VALUES(?,?,?,?,?,?,?)`,
			id, name, operatorPending, sha256Hex(code), exp, now, by)
		return id, err
	case err != nil:
		return "", err
	case create && (status != operatorPending || createdBy != bootstrapActor || by != bootstrapActor):
		return "", errOperatorExists
	}
	if status == operatorActive && !allowLast {
		n, err := activeOperators(tx)
		if err != nil {
			return "", err
		}
		if n <= 1 {
			return "", errLastOperator
		}
	}
	if _, err := tx.Exec(`UPDATE operators SET status=?, password_hash='', totp_secret='', totp_pending='', totp_last_step=0,
		enroll_hash=?, enroll_expires=? WHERE id=?`, operatorPending, sha256Hex(code), exp, id); err != nil {
		return "", err
	}
	return id, endOperatorAccess(tx, id)
}

// endOperatorAccess signs an operator out everywhere and revokes their API
// tokens.
func endOperatorAccess(tx *sql.Tx, id string) error {
	if _, err := tx.Exec(`DELETE FROM operator_sessions WHERE operator_id=?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM operator_tokens WHERE operator_id=?`, id)
	return err
}

// cliUser names the system user running an operator command, for the logs.
func cliUser() string {
	user := os.Getenv("SUDO_USER")
	if user == "" {
		user = os.Getenv("USER")
	}
	return cliActor(user)
}

// logCLIAction appends an account command's action (vaultdrive user ...) to
// the operator log, under tenant ("operator" when empty).
func logCLIAction(st *store.Store, tenant, action, target string) error {
	if tenant == "" {
		tenant = "operator"
	}
	return appendOperatorLog(context.Background(), st, opEntry{OperatorID: cliOperator, OperatorName: cliUser(),
		Action: action, Target: target, Tenant: tenant})
}

// cliActor names whoever ran an operator command: "cli", with the system
// user when the environment names one.
func cliActor(user string) string {
	if user = strings.TrimSpace(user); user != "" {
		return cliOperator + ":" + user
	}
	return cliOperator
}

// AddOperator makes a pending operator account and returns its one-time
// setup code (valid for 24 hours). It is "vaultdrive operator add"; user is
// the system user who ran it, for the operator log.
func AddOperator(st *store.Store, name, user string) (string, error) {
	return enrollOperatorCLI(st, name, user, true)
}

// ResetOperator puts an operator back to pending, with a new setup code:
// their password, authenticator app, sessions and API tokens stop working.
// It is "vaultdrive operator reset", for someone who lost their password or
// their app.
func ResetOperator(st *store.Store, name, user string) (string, error) {
	return enrollOperatorCLI(st, name, user, false)
}

func enrollOperatorCLI(st *store.Store, name, user string, create bool) (string, error) {
	name, err := normOperatorName(name)
	if err != nil {
		return "", err
	}
	code := randomCode(20)
	by := cliActor(user)
	var id string
	err = st.Tx(func(tx *sql.Tx) error {
		var err error
		id, err = newEnrollment(tx, name, by, code, create, true)
		return err
	})
	if err != nil {
		return "", err
	}
	action := "operator.create"
	if !create {
		action = "operator.reset"
	}
	return code, appendOperatorLog(context.Background(), st, opEntry{OperatorID: cliOperator, OperatorName: by,
		Action: action, Target: "operator=" + id + ",name=" + name, Tenant: "operator"})
}

// SetOperatorDisabled disables an operator (signed out, tokens revoked,
// sign-in refused) or enables them again. It is "vaultdrive operator
// disable" and "enable".
func SetOperatorDisabled(st *store.Store, name, user string, disabled bool) error {
	name, err := normOperatorName(name)
	if err != nil {
		return err
	}
	var id string
	err = st.Tx(func(tx *sql.Tx) error {
		var err error
		id, err = setOperatorDisabledTx(tx, name, disabled)
		return err
	})
	if err != nil {
		return err
	}
	action := "operator.disable"
	if !disabled {
		action = "operator.enable"
	}
	return appendOperatorLog(context.Background(), st, opEntry{OperatorID: cliOperator, OperatorName: cliActor(user),
		Action: action, Target: "operator=" + id + ",name=" + name, Tenant: "operator"})
}

func setOperatorDisabledTx(tx *sql.Tx, name string, disabled bool) (string, error) {
	var id, password string
	var status int
	err := tx.QueryRow(`SELECT id, status, password_hash FROM operators WHERE name=?`, name).Scan(&id, &status, &password)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNoOperator
	}
	if err != nil {
		return "", err
	}
	if !disabled {
		if status != operatorDisabled {
			return "", errNotDisabled
		}
		if password == "" {
			// An account set up without an authenticator
			// (AdminPasswordOnly) has a password, and may be enabled.
			return "", errNeverSetUp
		}
		_, err = tx.Exec(`UPDATE operators SET status=? WHERE id=?`, operatorActive, id)
		return id, err
	}
	if status == operatorDisabled {
		return "", errIsDisabled
	}
	if status != operatorActive {
		// A pending account has nothing to sign in with yet: disabling it
		// voids its setup code, and any password chosen with it, so that
		// enabling it later cannot finish a setup someone else started.
		_, err = tx.Exec(`UPDATE operators SET status=?, enroll_hash='', enroll_expires=0, password_hash='', totp_pending='' WHERE id=?`, operatorDisabled, id)
		return id, err
	}
	if _, err := tx.Exec(`UPDATE operators SET status=? WHERE id=?`, operatorDisabled, id); err != nil {
		return "", err
	}
	return id, endOperatorAccess(tx, id)
}

// OperatorInfo is one operator account as the panel and the command list
// it.
type OperatorInfo struct {
	ID            string
	Name          string
	Status        string
	Created       int64
	CreatedBy     string
	LastSignIn    int64
	SetupExpires  int64 `json:",omitempty"`
	Authenticator bool
}

var operatorStatusNames = map[int]string{operatorPending: "pending", operatorActive: "active", operatorDisabled: "disabled"}

// ListOperators lists every operator account by name.
func ListOperators(ctx context.Context, st *store.Store) ([]OperatorInfo, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT id, name, status, created, created_by, last_sign_in, enroll_expires, totp_secret<>''
		FROM operators ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []OperatorInfo{}
	for rows.Next() {
		var o OperatorInfo
		var status int
		if err := rows.Scan(&o.ID, &o.Name, &status, &o.Created, &o.CreatedBy, &o.LastSignIn, &o.SetupExpires, &o.Authenticator); err != nil {
			return nil, err
		}
		o.Status = operatorStatusNames[status]
		if status != operatorPending {
			o.SetupExpires = 0
		}
		list = append(list, o)
	}
	return list, rows.Err()
}
