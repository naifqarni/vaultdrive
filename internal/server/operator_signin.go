package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Signing in to the admin panel as a named operator, setting an account up,
// and managing operators and their API tokens (operator_accounts.go has the
// accounts themselves, operator_audit.go the log).

// operator is the person behind a panel request.
type operator struct {
	id, name string
	// session is true for a browser signed in with password and code, false
	// for an API token. Managing operators and tokens needs a session.
	session bool
	// secondFactor is false for a session signed in with the password alone
	// (Config.AdminPasswordOnly), and for the tokens made from one.
	secondFactor bool
}

type operatorKey struct{}

func withOperator(ctx context.Context, op *operator) context.Context {
	return context.WithValue(ctx, operatorKey{}, op)
}

func operatorOf(ctx context.Context) *operator {
	op, _ := ctx.Value(operatorKey{}).(*operator)
	return op
}

// Wrong passwords, codes or setup codes allowed per operator name, per
// loginFailWindow (per address and in total: adminFailsPerIP, adminFailsTotal).
const adminFailsPerName = 10

func (a *adminAPI) operatorRoutes(mux *adminMux) {
	mux.HandleFunc("GET /api/state", a.state)
	mux.HandleFunc("POST /api/login", a.public(a.login))
	mux.HandleFunc("POST /api/logout", a.public(a.logout))
	mux.HandleFunc("POST /api/bootstrap", a.public(a.bootstrap))
	mux.HandleFunc("POST /api/enroll", a.public(a.enroll))
	mux.HandleFunc("POST /api/enroll/confirm", a.public(a.enrollConfirm))
	a.handle(mux, "GET /api/me", a.me)
	a.handle(mux, "GET /api/operators", a.listOperators)
	a.handle(mux, "POST /api/operators", a.createOperator)
	a.handle(mux, "POST /api/operators/{id}/reset", a.resetOperator)
	a.handle(mux, "POST /api/operators/{id}/disable", a.disableOperator(true))
	a.handle(mux, "POST /api/operators/{id}/enable", a.disableOperator(false))
	a.handle(mux, "GET /api/tokens", a.listTokens)
	a.handle(mux, "POST /api/tokens", a.createToken)
	a.handle(mux, "DELETE /api/tokens/{id}", a.deleteToken)
	a.handle(mux, "GET /api/operator-log", a.operatorLog)
	a.handle(mux, "GET /api/operator-log/verify", a.verifyOperatorLog)
}

// public serves a route that needs no sign-in but, as it changes
// something, the anti-forgery header.
func (a *adminAPI) public(h func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(adminHeader) != "1" {
			writeJSON(w, http.StatusForbidden, J{"Error": "Missing " + adminHeader + " header"})
			return
		}
		h(w, r)
	}
}

// authorize finds the operator of a request: an API token in the
// Authorization header, or the session cookie. msg says why there is none.
func (a *adminAPI) authorize(r *http.Request) (*operator, string) {
	const signIn = "Sign in with your operator account"
	ctx := r.Context()
	now := store.Now()
	if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		t = strings.TrimSpace(t)
		if !strings.HasPrefix(t, operatorTokenPrefix) {
			if a.legacy && a.tokenOK(t) {
				return nil, "The shared admin token no longer works for the API. Sign in as an operator and make an API token (docs/admin.md)"
			}
			return nil, signIn
		}
		op := &operator{}
		var tokenID string
		var secondFactor int
		err := a.s.st.DB.QueryRowContext(ctx, `SELECT t.id, o.id, o.name, t.second_factor FROM operator_tokens t JOIN operators o ON o.id=t.operator_id
			WHERE t.hash=? AND t.expires>? AND o.status=? AND (?=1 OR (t.second_factor=1 AND o.totp_secret<>''))`,
			sha256Hex(t), now, operatorActive, boolInt(a.passwordOnly())).Scan(&tokenID, &op.id, &op.name, &secondFactor)
		if err != nil {
			return nil, signIn
		}
		op.secondFactor = secondFactor == 1
		if _, err := a.s.st.DB.ExecContext(ctx, `UPDATE operator_tokens SET last_used=? WHERE id=? AND last_used<?`, now, tokenID, now-60); err != nil {
			a.s.log.Warn("admin: token last use", "err", err)
		}
		return op, ""
	}
	ck, err := r.Cookie(adminCookie)
	if err != nil || ck.Value == "" {
		return nil, signIn
	}
	op := &operator{session: true}
	var secondFactor int
	// Without AdminPasswordOnly, a session counts only if it was signed in
	// with a code by an operator who has an authenticator: one signed in
	// with the password alone while the setting was on stops working.
	err = a.s.st.DB.QueryRowContext(ctx, `SELECT o.id, o.name, s.second_factor FROM operator_sessions s JOIN operators o ON o.id=s.operator_id
		WHERE s.id=? AND s.expires>? AND o.status=? AND (?=1 OR (s.second_factor=1 AND o.totp_secret<>''))`,
		sha256Hex(ck.Value), now, operatorActive, boolInt(a.passwordOnly())).Scan(&op.id, &op.name, &secondFactor)
	if err != nil {
		return nil, signIn
	}
	op.secondFactor = secondFactor == 1
	return op, ""
}

// passwordOnly reports whether operators may sign in without an
// authenticator code (Config.AdminPasswordOnly, development servers only).
func (a *adminAPI) passwordOnly() bool { return a.s.cfg.AdminPasswordOnly }

func (a *adminAPI) tokenOK(t string) bool {
	h := sha256.Sum256([]byte(t))
	return subtle.ConstantTimeCompare(h[:], a.tokenHash[:]) == 1
}

// logOperator appends an action to the operator log, as the request's
// operator (or op when given, for the sign-in routes).
func (a *adminAPI) logOperator(r *http.Request, op *operator, tenant, action, target string) {
	if op == nil {
		op = operatorOf(r.Context())
	}
	if op == nil {
		op = &operator{id: "", name: "(nobody)"}
	}
	if tenant == "" {
		tenant = "operator"
	}
	e := opEntry{OperatorID: op.id, OperatorName: op.name, Action: action, Target: target, Tenant: tenant,
		ClientIP: a.clientIP(r), RequestID: obs.RequestID(r.Context())}
	if err := appendOperatorLog(r.Context(), a.s.st, e); err != nil {
		a.s.log.Error("admin: operator log", "err", err, "action", action, "operator", op.name)
	}
}

// clientIP is the address an admin request came from. The admin listener
// normally has no reverse proxy in front of it (an SSH tunnel to loopback,
// a published loopback port), so its peers are on loopback or, through a
// Docker port, the network's gateway: any client could then choose the
// address the operator log records and the sign-in limits count by sending
// X-Forwarded-For. The proxies trusted for the API (-trusted-proxies) are
// not trusted here either: the public proxy, or a container in the network
// they name, could otherwise do the same. X-Forwarded-For is read only from
// the proxies named for this listener (-admin-trusted-proxies).
func (a *adminAPI) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	proxies := a.s.cfg.AdminTrustedProxies
	return forwardedAddr(r, addr.Unmap(), func(x netip.Addr) bool {
		for _, p := range proxies {
			if p.Contains(x) {
				return true
			}
		}
		return false
	}).String()
}

// limited reports whether sign-in attempts from r, or for name, are
// blocked; fail counts one more failure.
func (a *adminAPI) limited(r *http.Request, name string) bool {
	ip := "admin-ip:" + a.clientIP(r)
	return a.s.blocked(ip, adminFailsPerIP) || a.s.blocked("admin-all", adminFailsTotal) ||
		(name != "" && a.s.blocked("admin-name:"+name, adminFailsPerName))
}

func (a *adminAPI) fail(r *http.Request, name string) {
	a.s.failed("admin-ip:"+a.clientIP(r), adminFailsPerIP)
	a.s.failed("admin-all", adminFailsTotal)
	if name != "" {
		a.s.failed("admin-name:"+name, adminFailsPerName)
	}
}

func decodeAdmin(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, J{"Error": "Bad request"})
		return false
	}
	return true
}

// logName is a typed name as it may go in the log: short, and printable.
func logName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ',' || r == '=' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(name)))
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// state tells the sign-in page what to offer: sign-in, setting up the first
// operator with the old shared token, or neither (no operator yet, and no
// token: "vaultdrive operator add" makes the first one).
func (a *adminAPI) state(w http.ResponseWriter, r *http.Request) {
	op, _ := a.authorize(r)
	n, err := activeOperators(a.s.st.DB)
	if err != nil {
		a.s.log.Error("admin: state", "err", err)
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	out := J{"SignedIn": op != nil, "Operators": n > 0, "Bootstrap": n == 0 && a.legacy, "PasswordOnly": a.passwordOnly()}
	if op != nil {
		out["Name"] = op.name
	}
	writeJSON(w, http.StatusOK, out)
}

// login signs a browser in with name, password and authenticator code. With
// AdminPasswordOnly the code may be left out; a code that is given must
// still be right. Without it, an operator who has no authenticator (set up
// while the setting was on) cannot sign in until reset for a new setup code.
func (a *adminAPI) login(w http.ResponseWriter, r *http.Request) {
	var req struct{ Name, Password, Code, Token string }
	if !decodeAdmin(w, r, &req) {
		return
	}
	name := logName(req.Name)
	if a.limited(r, name) {
		writeJSON(w, http.StatusTooManyRequests, J{"Error": "Too many failed attempts. Try again later"})
		return
	}
	if req.Token != "" && req.Name == "" {
		// The page of an older version, or a script, sending the shared token.
		a.fail(r, "")
		msg := "Sign in with your operator name, password and code"
		if a.legacy && a.tokenOK(req.Token) {
			msg = "The shared admin token no longer signs in. Set up an operator account instead"
		}
		writeJSON(w, http.StatusUnauthorized, J{"Error": msg})
		return
	}
	var id, stored, secret string
	var status int
	var lastStep int64
	err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT id, status, password_hash, totp_secret, totp_last_step FROM operators WHERE name=?`, name).
		Scan(&id, &status, &stored, &secret, &lastStep)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.s.log.Error("admin: login", "err", err)
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	if stored == "" {
		stored = dummyOperatorHash
	}
	passOK := checkOperatorPassword(stored, req.Password) && id != ""
	code := strings.ReplaceAll(strings.TrimSpace(req.Code), " ", "")
	// A password alone is enough only with AdminPasswordOnly and no code given.
	withoutCode := passOK && status == operatorActive && a.passwordOnly() && code == ""
	var step int64
	if passOK && status == operatorActive && secret != "" && !withoutCode {
		plain, err := a.s.st.OpenString(store.SealOperatorTOTP, id, secret)
		if err != nil {
			a.s.log.Error("admin: login", "err", err)
			writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
			return
		}
		step = matchTOTP(plain, code, lastStep)
	}
	if withoutCode {
		if _, err := a.s.st.DB.ExecContext(r.Context(), `UPDATE operators SET last_sign_in=? WHERE id=?`, store.Now(), id); err != nil {
			a.s.log.Error("admin: login", "err", err)
			writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
			return
		}
	} else if step != 0 {
		// Each code works once.
		res, err := a.s.st.DB.ExecContext(r.Context(), `UPDATE operators SET totp_last_step=?, last_sign_in=? WHERE id=? AND totp_last_step<?`,
			step, store.Now(), id, step)
		if err != nil {
			a.s.log.Error("admin: login", "err", err)
			writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			step = 0
		}
	}
	if step == 0 && !withoutCode {
		a.fail(r, name)
		reason := "wrong password"
		switch {
		case id == "":
			reason = "unknown name"
		case !passOK:
		case status != operatorActive:
			reason = operatorStatusNames[status]
		case secret == "":
			reason = "no authenticator"
		default:
			reason = "wrong code"
		}
		a.s.log.Warn("admin: failed sign-in", "client_ip", a.clientIP(r), "name", name, "reason", reason)
		a.logOperator(r, &operator{id: id, name: name}, "", "operator.sign_in_failed", "name="+name+",reason="+reason)
		// The same answer for every reason, so that a right password is not
		// told apart from a wrong one; the logs say why (an account without
		// an authenticator needs a reset: docs/admin.md).
		writeJSON(w, http.StatusUnauthorized, J{"Error": "Wrong name, password or code"})
		return
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	value := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now()
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM operator_sessions WHERE expires<?`, now.Unix()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO operator_sessions(id,operator_id,created,expires,client_ip,second_factor) VALUES(?,?,?,?,?,?)`,
			sha256Hex(value), id, now.Unix(), now.Add(adminSessionTTL).Unix(), a.clientIP(r), boolInt(!withoutCode))
		return err
	})
	if err != nil {
		a.s.log.Error("admin: login", "err", err)
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: adminCookie, Value: value, Path: "/", MaxAge: int(adminSessionTTL.Seconds()), HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r),
	})
	op := &operator{id: id, name: name, session: true, secondFactor: !withoutCode}
	r = r.WithContext(withOperator(r.Context(), op))
	target := "operator=" + id
	if withoutCode {
		target += ",second_factor=none"
	}
	a.record(r, "", "operator.sign_in", target)
	writeJSON(w, http.StatusOK, J{"Name": name})
}

func (a *adminAPI) logout(w http.ResponseWriter, r *http.Request) {
	if ck, err := r.Cookie(adminCookie); err == nil && ck.Value != "" {
		if op, _ := a.authorize(r); op != nil && op.session {
			a.logOperator(r, op, "", "operator.sign_out", "")
		}
		if _, err := a.s.st.DB.ExecContext(r.Context(), `DELETE FROM operator_sessions WHERE id=?`, sha256Hex(ck.Value)); err != nil {
			a.s.log.Error("admin: logout", "err", err)
		}
	}
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r)})
	writeJSON(w, http.StatusOK, J{})
}

// bootstrap makes the first operator account of a server that signed in
// with the shared token: the token and a name give a setup code. It works
// only while no operator is active; after that the token does nothing.
func (a *adminAPI) bootstrap(w http.ResponseWriter, r *http.Request) {
	var req struct{ Token, Name string }
	if !decodeAdmin(w, r, &req) {
		return
	}
	if a.limited(r, "") {
		writeJSON(w, http.StatusTooManyRequests, J{"Error": "Too many failed attempts. Try again later"})
		return
	}
	if !a.legacy {
		writeJSON(w, http.StatusNotFound, J{"Error": "There is no shared admin token to start from. Run vaultdrive operator add on the server"})
		return
	}
	if !a.tokenOK(req.Token) {
		a.fail(r, "")
		a.s.log.Warn("admin: wrong token", "client_ip", a.clientIP(r))
		writeJSON(w, http.StatusUnauthorized, J{"Error": "Wrong token"})
		return
	}
	name, err := normOperatorName(req.Name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, J{"Error": strings.ToUpper(err.Error()[:1]) + err.Error()[1:]})
		return
	}
	code := randomCode(20)
	var id string
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		n, err := activeOperators(tx)
		if err != nil {
			return err
		}
		if n > 0 {
			return errBootstrapDone
		}
		id, err = newEnrollment(tx, name, bootstrapActor, code, true, false)
		return err
	})
	switch {
	case errors.Is(err, errBootstrapDone):
		writeJSON(w, http.StatusConflict, J{"Error": "An operator account exists already. The shared token no longer signs in; ask an operator for an account"})
		return
	case errors.Is(err, errOperatorExists):
		writeJSON(w, http.StatusConflict, J{"Error": "There is already an operator with that name"})
		return
	case err != nil:
		a.s.log.Error("admin: bootstrap", "err", err)
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	a.logOperator(r, &operator{id: "", name: bootstrapActor}, "", "operator.create", "operator="+id+",name="+name)
	writeJSON(w, http.StatusOK, J{"Name": name, "SetupCode": code, "Expires": time.Now().Add(operatorEnrollTTL).Unix()})
}

var errBootstrapDone = errors.New("bootstrap done")

// pendingByCode finds the pending account a setup code is for.
func (a *adminAPI) pendingByCode(ctx context.Context, code string) (id, name string, err error) {
	code = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
	if code == "" {
		return "", "", sql.ErrNoRows
	}
	err = a.s.st.DB.QueryRowContext(ctx, `SELECT id, name FROM operators WHERE enroll_hash=? AND status=? AND enroll_expires>?`,
		sha256Hex(code), operatorPending, store.Now()).Scan(&id, &name)
	return id, name, err
}

// enroll is the first step of setting an account up: the setup code and a
// new password give the key for the authenticator app.
func (a *adminAPI) enroll(w http.ResponseWriter, r *http.Request) {
	var req struct{ SetupCode, Password string }
	if !decodeAdmin(w, r, &req) {
		return
	}
	if a.limited(r, "") {
		writeJSON(w, http.StatusTooManyRequests, J{"Error": "Too many failed attempts. Try again later"})
		return
	}
	id, name, err := a.pendingByCode(r.Context(), req.SetupCode)
	if err != nil {
		a.fail(r, "")
		writeJSON(w, http.StatusUnauthorized, J{"Error": "This setup code is wrong, used or expired. Ask for a new one"})
		return
	}
	if err := checkOperatorPasswordRules(req.Password); err != nil {
		writeJSON(w, http.StatusBadRequest, J{"Error": strings.ToUpper(err.Error()[:1]) + err.Error()[1:]})
		return
	}
	hash, err := hashOperatorPassword(req.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	key := make([]byte, 20)
	rand.Read(key)
	secret := base32NoPad.EncodeToString(key)
	sealed, err := a.s.st.SealString(store.SealOperatorTOTP, id, secret)
	if err != nil {
		a.s.log.Error("admin: enroll", "err", err)
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	if _, err := a.s.st.DB.ExecContext(r.Context(), `UPDATE operators SET password_hash=?, totp_pending=? WHERE id=? AND status=?`,
		hash, sealed, id, operatorPending); err != nil {
		a.s.log.Error("admin: enroll", "err", err)
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	writeJSON(w, http.StatusOK, J{"Name": name, "Secret": secret, "URI": totpURI(name, secret), "PasswordOnly": a.passwordOnly()})
}

// enrollConfirm finishes setting an account up: a code from the
// authenticator app proves it holds the key, and the account is active.
// With AdminPasswordOnly the code may be left out: the account is active
// with no authenticator, and needs a reset once the setting is off.
func (a *adminAPI) enrollConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct{ SetupCode, Code string }
	if !decodeAdmin(w, r, &req) {
		return
	}
	if a.limited(r, "") {
		writeJSON(w, http.StatusTooManyRequests, J{"Error": "Too many failed attempts. Try again later"})
		return
	}
	id, name, err := a.pendingByCode(r.Context(), req.SetupCode)
	if err != nil {
		a.fail(r, "")
		writeJSON(w, http.StatusUnauthorized, J{"Error": "This setup code is wrong, used or expired. Ask for a new one"})
		return
	}
	var pending, hash string
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT totp_pending, password_hash FROM operators WHERE id=?`, id).Scan(&pending, &hash); err != nil {
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	if pending == "" || hash == "" {
		writeJSON(w, http.StatusConflict, J{"Error": "Choose a password first"})
		return
	}
	code := strings.ReplaceAll(strings.TrimSpace(req.Code), " ", "")
	skip := code == "" && a.passwordOnly()
	var step int64
	if !skip {
		plain, err := a.s.st.OpenString(store.SealOperatorTOTP, id, pending)
		if err != nil {
			a.s.log.Error("admin: enroll", "err", err)
			writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
			return
		}
		step = matchTOTP(plain, code, 0)
	}
	if step == 0 && !skip {
		a.fail(r, name)
		writeJSON(w, http.StatusUnauthorized, J{"Error": "Wrong code. Check the time on the device with the authenticator app"})
		return
	}
	first := false
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		n, err := activeOperators(tx)
		if err != nil {
			return err
		}
		first = n == 0
		set := `totp_secret=totp_pending`
		if skip {
			set = `totp_secret=''`
		}
		res, err := tx.Exec(`UPDATE operators SET status=?, `+set+`, totp_pending='', totp_last_step=?, enroll_hash='', enroll_expires=0
			WHERE id=? AND status=? AND totp_pending=?`, operatorActive, step, id, operatorPending, pending)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errOperatorChanged
		}
		return nil
	})
	if errors.Is(err, errOperatorChanged) {
		writeJSON(w, http.StatusConflict, J{"Error": "The account changed meanwhile. Start again"})
		return
	}
	if err != nil {
		a.s.log.Error("admin: enroll", "err", err)
		writeJSON(w, http.StatusInternalServerError, J{"Error": "Internal error"})
		return
	}
	op := &operator{id: id, name: name}
	target := "operator=" + id
	if skip {
		target += ",second_factor=none"
	}
	a.logOperator(r, op, "", "operator.enrolled", target)
	if first && a.legacy {
		a.logOperator(r, op, "", "operator.shared_token_retired", "")
		a.s.log.Warn("admin: the first operator account is active; the shared VAULTDRIVE_ADMIN_TOKEN no longer signs in and can be removed")
	}
	writeJSON(w, http.StatusOK, J{"Name": name})
}

var errOperatorChanged = errors.New("operator changed")

func (a *adminAPI) me(r *http.Request) (any, error) {
	op := operatorOf(r.Context())
	return J{"ID": op.id, "Name": op.name, "Session": op.session, "PasswordOnly": a.passwordOnly()}, nil
}

// needSession refuses an API token for managing operators and tokens: those
// need someone who just proved both factors.
func needSession(r *http.Request) error {
	if op := operatorOf(r.Context()); op == nil || !op.session {
		return adminErr(http.StatusForbidden, "Sign in to the panel to do this; an API token cannot")
	}
	return nil
}

func (a *adminAPI) listOperators(r *http.Request) (any, error) {
	list, err := ListOperators(r.Context(), a.s.st)
	if err != nil {
		return nil, err
	}
	return J{"Operators": list}, nil
}

func operatorErr(err error) error {
	switch {
	case errors.Is(err, errOperatorName):
		return adminErr(http.StatusBadRequest, "A name is 1 to 64 lower-case letters, digits, dots, dashes or underscores")
	case errors.Is(err, errOperatorExists):
		return adminErr(http.StatusConflict, "There is already an operator with that name")
	case errors.Is(err, errNoOperator):
		return adminErr(http.StatusNotFound, "No such operator")
	case errors.Is(err, errLastOperator):
		return adminErr(http.StatusConflict, "This is the only active operator. Add another one first")
	case errors.Is(err, errNotDisabled):
		return adminErr(http.StatusConflict, "This operator is not disabled")
	case errors.Is(err, errIsDisabled):
		return adminErr(http.StatusConflict, "This operator is disabled already")
	case errors.Is(err, errNeverSetUp):
		return adminErr(http.StatusConflict, "This operator never finished setting up. Reset them for a new setup code")
	}
	return err
}

// createOperator makes a pending account and returns its setup code, for
// the person it is for.
//
// It takes the caller's Password and Code (confirmOperator): a new
// operator is a way into the panel for whoever gets the setup code.
func (a *adminAPI) createOperator(r *http.Request) (any, error) {
	var req struct {
		operatorConfirm
		Name string
	}
	if err := decodeConfirm(r, &req); err != nil {
		return nil, err
	}
	if err := a.confirmOperator(r, req.operatorConfirm); err != nil {
		return nil, err
	}
	name, err := normOperatorName(req.Name)
	if err != nil {
		return nil, operatorErr(err)
	}
	by := operatorOf(r.Context()).name
	code := randomCode(20)
	var id string
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		var err error
		id, err = newEnrollment(tx, name, by, code, true, false)
		return err
	})
	if err != nil {
		return nil, operatorErr(err)
	}
	a.logOperator(r, nil, "", "operator.create", "operator="+id+",name="+name)
	return J{"ID": id, "Name": name, "SetupCode": code, "Expires": time.Now().Add(operatorEnrollTTL).Unix()}, nil
}

// targetOperator loads the operator a route names, who must not be the
// caller.
func (a *adminAPI) targetOperator(r *http.Request) (id, name string, err error) {
	id = r.PathValue("id")
	err = a.s.st.DB.QueryRowContext(r.Context(), `SELECT name FROM operators WHERE id=?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", adminErr(http.StatusNotFound, "No such operator")
	}
	if err == nil && id == operatorOf(r.Context()).id {
		err = adminErr(http.StatusConflict, "Ask another operator to do this for your own account")
	}
	return id, name, err
}

// resetOperator puts another operator back to pending, with a new setup
// code: for someone who lost their password or authenticator app.
//
// It takes the caller's Password and Code (confirmOperator): a reset hands
// whoever gets the setup code that operator's account.
func (a *adminAPI) resetOperator(r *http.Request) (any, error) {
	var req operatorConfirm
	if err := decodeConfirm(r, &req); err != nil {
		return nil, err
	}
	if err := a.confirmOperator(r, req); err != nil {
		return nil, err
	}
	id, name, err := a.targetOperator(r)
	if err != nil {
		return nil, err
	}
	code := randomCode(20)
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		_, err := newEnrollment(tx, name, operatorOf(r.Context()).name, code, false, false)
		return err
	})
	if err != nil {
		return nil, operatorErr(err)
	}
	a.logOperator(r, nil, "", "operator.reset", "operator="+id+",name="+name)
	return J{"ID": id, "Name": name, "SetupCode": code, "Expires": time.Now().Add(operatorEnrollTTL).Unix()}, nil
}

func (a *adminAPI) disableOperator(disabled bool) adminHandler {
	return func(r *http.Request) (any, error) {
		// Both ask for the caller's Password and Code: disabling the
		// others would keep them out of a stolen session's way, and
		// enabling gives an account its way in back.
		var req operatorConfirm
		if err := decodeConfirm(r, &req); err != nil {
			return nil, err
		}
		if err := a.confirmOperator(r, req); err != nil {
			return nil, err
		}
		id, name, err := a.targetOperator(r)
		if err != nil {
			return nil, err
		}
		err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
			_, err := setOperatorDisabledTx(tx, name, disabled)
			return err
		})
		if err != nil {
			return nil, operatorErr(err)
		}
		action := "operator.disable"
		if !disabled {
			action = "operator.enable"
		}
		a.logOperator(r, nil, "", action, "operator="+id+",name="+name)
		return J{}, nil
	}
}

// listTokens lists the caller's own API tokens.
func (a *adminAPI) listTokens(r *http.Request) (any, error) {
	rows, err := a.s.st.DB.QueryContext(r.Context(), `SELECT id, label, created, expires, last_used FROM operator_tokens
		WHERE operator_id=? ORDER BY created DESC`, operatorOf(r.Context()).id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []J{}
	for rows.Next() {
		var id, label string
		var created, expires, used int64
		if err := rows.Scan(&id, &label, &created, &expires, &used); err != nil {
			return nil, err
		}
		list = append(list, J{"ID": id, "Label": label, "Created": created, "Expires": expires, "LastUsed": used})
	}
	return J{"Tokens": list}, rows.Err()
}

// createToken makes an API token for scripts, acting as the caller. It is
// shown once; the server keeps its hash.
//
// It takes the caller's Password and Code (confirmOperator): a token
// outlives the session that made it.
func (a *adminAPI) createToken(r *http.Request) (any, error) {
	var req struct {
		operatorConfirm
		Label string
		Days  int
	}
	if err := decodeConfirm(r, &req); err != nil {
		return nil, err
	}
	if err := a.confirmOperator(r, req.operatorConfirm); err != nil {
		return nil, err
	}
	if req.Days == 0 {
		req.Days = operatorTokenDays
	}
	if req.Days < 1 || req.Days > maxOperatorTokenDays {
		return nil, adminErr(http.StatusBadRequest, "A token lasts 1 to 365 days")
	}
	label := logName(req.Label)
	raw := make([]byte, 32)
	rand.Read(raw)
	token := operatorTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	id := "tok_" + randomCode(10)
	now := time.Now()
	exp := now.Add(time.Duration(req.Days) * 24 * time.Hour).Unix()
	op := operatorOf(r.Context())
	if _, err := a.s.st.DB.ExecContext(r.Context(), `INSERT INTO operator_tokens(id,hash,operator_id,label,created,expires,second_factor) VALUES(?,?,?,?,?,?,?)`,
		id, sha256Hex(token), op.id, label, now.Unix(), exp, boolInt(op.secondFactor)); err != nil {
		return nil, err
	}
	a.logOperator(r, nil, "", "operator.token_create", "token="+id+",label="+label)
	return J{"ID": id, "Token": token, "Expires": exp}, nil
}

// deleteToken revokes one of the caller's tokens. A token may revoke
// itself, so a script that leaked can be stopped with it.
func (a *adminAPI) deleteToken(r *http.Request) (any, error) {
	id := r.PathValue("id")
	res, err := a.s.st.DB.ExecContext(r.Context(), `DELETE FROM operator_tokens WHERE id=? AND operator_id=?`, id, operatorOf(r.Context()).id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, adminErr(http.StatusNotFound, "No such token")
	}
	a.logOperator(r, nil, "", "operator.token_revoke", "token="+id)
	return J{}, nil
}
