package server

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"net/http"
	"net/mail"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// createOrg makes an organization with its first administrator in one
// step: the organization with its name, user limit and storage pool, and
// an account for the administrator, who owns it.
//
// The administrator's keys are made here from a one-time password, which
// the answer carries once for the operator to pass on. The administrator
// signs in with it, changes it, and sets up the organization's key in the
// web app (Organization, Multi-user support); only their browser can make
// that key.
func (a *adminAPI) createOrg(r *http.Request) (any, error) {
	var req struct {
		Name, AdminEmail, AdminName string
		MaxSpace, MaxMembers        int64
		AdminMaxSpace               int64
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	if !a.s.planEnabled() {
		return nil, adminErr(http.StatusConflict, "Organizations are off on this server (the plan is \"free\")")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > maxOrgNameLength {
		return nil, adminErr(http.StatusBadRequest, "Give the organization a name of at most "+strconv.Itoa(maxOrgNameLength)+" characters")
	}
	email := normEmail(req.AdminEmail)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || strings.ContainsAny(email, " <>") {
		return nil, adminErr(http.StatusBadRequest, "Enter the first administrator's email address")
	}
	if req.MaxSpace < 0 || req.MaxSpace > maxAdminQuota || req.MaxMembers < 0 || req.MaxMembers > maxAdminMembers || req.AdminMaxSpace < 0 {
		return nil, adminErr(http.StatusBadRequest, "MaxSpace must be a number of bytes between 0 and 1 PiB, and MaxMembers a number between 0 and 1,000,000")
	}
	def := a.s.plan()
	pool, quota := req.MaxSpace, req.AdminMaxSpace
	if pool == 0 {
		pool = def.OrgMaxSpace
	}
	if quota == 0 {
		quota = min(a.s.cfg.SignupQuota, pool)
	}
	if quota > pool {
		return nil, adminErr(http.StatusBadRequest, "The administrator's storage is more than the organization's")
	}
	var taken int
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM users WHERE LOWER(name)=?1 OR id IN (SELECT user_id FROM addresses WHERE LOWER(email)=?1)`,
		email).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, adminErr(http.StatusConflict, "An account with this email address already exists. Its owner can set up an organization from the web app")
	}
	if err := a.s.st.DB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM organizations WHERE LOWER(name)=?`, strings.ToLower(name)).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, adminErr(http.StatusConflict, "An organization with this name already exists")
	}

	raw := make([]byte, 10)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	password := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw))
	userID, err := account.Create(a.s.st, account.Params{Name: email, Email: email, Password: []byte(password), MaxSpace: quota})
	if err != nil {
		return nil, err
	}
	orgID, memberID, now := store.NewID(), store.NewID(), store.Now()
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		if display := strings.TrimSpace(req.AdminName); display != "" && len(display) <= maxMemberNameLength {
			if _, err := tx.Exec(`UPDATE users SET display_name=? WHERE id=?`, display, userID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO organizations(id,name,created,max_space,max_members) VALUES(?,?,?,?,?)`,
			orgID, name, now, req.MaxSpace, req.MaxMembers); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,?,1,1,1,?,?)`,
			memberID, orgID, userID, memberRoleAdmin, planMaxVPN, now)
		return err
	})
	if err != nil {
		// Do not leave an account nobody knows the password of.
		if derr := a.s.st.Tx(func(tx *sql.Tx) error { return deleteUserTx(tx, userID) }); derr != nil {
			a.s.log.Error("create organization: removing the administrator's account", "err", derr, "user", userID)
		}
		return nil, err
	}
	a.record(r, orgID, "operator.org_create", "organization="+orgID+",admin="+email)
	return J{"ID": orgID, "Name": name, "AdminEmail": email, "AdminUserID": userID, "TemporaryPassword": password}, nil
}
