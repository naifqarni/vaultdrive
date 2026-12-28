package server

import (
	"database/sql"
	"encoding/csv"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The audit log of an organization, for its administrators.
//
// The Account app's Activity monitor page has two tabs this serves:
// "Organization" (what was done to members, sharing and settings) and
// "Accounts" (sign-ins and security changes of chosen members). Both read
// audit_events (audit.go), limited to the caller's organization. The log
// is always on and cannot be wiped from here: it is the record an
// organization keeps of itself.

// orgEventNames names every audited action for people. Actions that are
// about one account's sign-in and security are shown on the Accounts tab,
// with the client's own event number.
var orgEventNames = map[string]struct {
	name string
	auth int // AUTH_LOG_EVENTS in the web client; 0 for an organization event
}{
	"auth.login":                       {"Sign in success", 1},
	"auth.logout":                      {"Sign out", 2},
	"auth.second_factor":               {"Authentication success", 12},
	"session.revoke_others":            {"Other sessions signed out", 70},
	"session.revoke":                   {"Session signed out", 71},
	"account.password_change":          {"Account password change", 20},
	"account.password_upgrade":         {"Account password change", 20},
	"account.keys_change":              {"Key password change", 21},
	"account.recovery_reset":           {"Password reset with recovery phrase", 24},
	"account.password_reset_email":     {"Password reset by email", 24},
	"account.password_reset_sms":       {"Password reset by text message", 24},
	"account.recovery_reset_option":    {"Recovery by email or text message changed", 0},
	"account.key_reactivated":          {"Old keys unlocked", 0},
	"account.recovery_contact_add":     {"Recovery contact added", 0},
	"account.recovery_contact_remove":  {"Recovery contact removed", 0},
	"account.recovery_contact_request": {"Recovery contact asked for help", 0},
	"account.recovery_contact_approve": {"Recovery contact approved a request for help", 0},
	"account.recovery_contact_recover": {"Old keys unlocked with a recovery contact", 0},
	"account.recovery_contact_update":  {"Recovery contact renewed", 0},
	"account.recovery_contact_reset":   {"Recovery contact request called off or declined", 0},
	"account.recovery_phrase_set":      {"Recovery phrase change", 23},
	"account.recovery_phrase_disable":  {"Recovery phrase disabled", 36},
	"account.2fa_totp_enable":          {"Authenticator app enabled", 32},
	"account.2fa_totp_disable":         {"Authenticator app disabled", 33},
	"account.2fa_disable":              {"Two-factor authentication disabled", 33},
	"account.2fa_key_add":              {"Security key added", 34},
	"account.2fa_key_remove":           {"Security key removed", 35},
	"auth.2fa_required_refused":        {"Refused: two-factor authentication required", 0},
	"auth.login_two_factor_locked":     {"Sign-in refused: two-factor authentication not set up in time", 0},

	"member.create":                       {"User added", 0},
	"member.delete":                       {"User removed", 0},
	"member.invite":                       {"User invited", 0},
	"member.role_change":                  {"User role changed", 0},
	"member.quota_change":                 {"User storage changed", 0},
	"member.disable":                      {"User disabled", 0},
	"member.enable":                       {"User enabled", 0},
	"member.rename":                       {"User renamed", 0},
	"member.roles_change":                 {"User permissions changed", 0},
	"member.admin_sign_in":                {"Administrator signed in as user", 0},
	"member.device_admin_reset":           {"Administrator let in a new device of a user", 0},
	"member.address_add":                  {"Address added to a user", 0},
	"member.address_order":                {"User's addresses reordered", 0},
	"member.unprivatize_keys":             {"Organization stored a copy of a user's keys", 0},
	"member.revoke_sessions":              {"User's sessions signed out", 0},
	"member.unprivatize_request":          {"Asked a user to give the organization access", 0},
	"member.unprivatize_accept":           {"User gave the organization access", 0},
	"organization.join":                   {"User joined", 0},
	"organization.leave":                  {"User left", 0},
	"organization.require_2fa":            {"Two-factor authentication required", 0},
	"organization.require_2fa_off":        {"Two-factor authentication no longer required", 0},
	"organization.key_activate":           {"Organization key activated", 0},
	"organization.link_request":           {"Link with another organization requested", 0},
	"organization.link_accept":            {"Link with another organization accepted", 0},
	"organization.link_accepted":          {"Other organization accepted the link", 0},
	"organization.link_remove":            {"Link with another organization removed", 0},
	"organization.link_removed":           {"Other organization removed the link", 0},
	"organization.sharing_policy":         {"Sharing outside the organization changed", 0},
	"organization.outside_access_removed": {"Outside access removed by a stricter sharing policy", 0},
	"organization.guest_create":           {"Guest account created", 0},
	"organization.guest_remove":           {"Guest account removed", 0},
	"drive.share_outside_refused":         {"Sharing outside the organization refused", 0},
	"drive.public_link_refused":           {"Public link refused by the organization's policy", 0},
	"organization.link_access_revoked":    {"Access between unlinked organizations removed", 0},
	"organization.sso_change":             {"Single sign-on settings changed", 0},
	"sso.member_converted":                {"User moved to single sign-on", 0},
	"sso.member_created":                  {"User created by single sign-on", 0},
	"sso.member_deactivated":              {"User deactivated by single sign-on", 0},
	"sso.member_reactivated":              {"User reactivated by single sign-on", 0},
	"sso.backchannel_logout":              {"User signed out by single sign-on", 0},
	"sso.team_synced":                     {"Team updated by single sign-on", 0},
	"sso.team_removed":                    {"Team removed by single sign-on", 0},
	"sso.teams_released":                  {"Teams no longer managed by single sign-on", 0},
	"storage.tier_applied":                {"Storage tier applied to a user", 0},
	"organization.scim_change":            {"User provisioning (SCIM) settings changed", 0},
	"scim.user_provision":                 {"User provisioned by the identity provider", 0},
	"scim.user_deactivate":                {"User deactivated by the identity provider", 0},
	"scim.user_reactivate":                {"User reactivated by the identity provider", 0},
	"scim.user_remove":                    {"User removed by the identity provider", 0},
	"member.two_factor_grace":             {"User given a new period to set up two-factor authentication", 0},
	"organization.legal_hold_place":       {"Legal hold placed", 0},
	"organization.legal_hold_release":     {"Legal hold released", 0},
	"organization.networks_change":        {"Allowed networks changed", 0},
	"auth.network_refused":                {"Access refused from a network outside the allowed list", 0},
	"member.revoke_session":               {"User signed out of one session", 0},
	"organization.session_policy":         {"Session rules changed", 0},
	"auth.session_policy_end":             {"Session ended by the session rules", 0},
	"auth.session_limit_held":             {"Sign-in held at the session limit", 0},
	"auth.session_limit_refused":          {"Sign-in refused at the session limit", 0},
	"session.limit_sign_out_others":       {"Other sessions signed out at the session limit", 0},
	"session.limit_sign_out_one":          {"A session signed out at the session limit", 0},
	"organization.session_member_rule":    {"A user's session limits changed", 0},
	"organization.report_export":          {"Report downloaded", 0},

	"drive.org_volume_create":     {"Shared drive created", 0},
	"drive.share_create":          {"Item shared", 0},
	"drive.share_delete":          {"Sharing stopped", 0},
	"drive.locked_volume_restore": {"Old files restored", 0},
	"drive.locked_volume_delete":  {"Old files deleted", 0},
	"drive.share_invite":          {"Person invited to a shared item", 0},
	"drive.share_member_change":   {"Access to a shared item changed", 0},
	"drive.share_member_remove":   {"Person removed from a shared item", 0},
	"drive.public_link_create":    {"Public link created", 0},
	"drive.public_link_change":    {"Public link changed", 0},
	"drive.public_link_delete":    {"Public link deleted", 0},
	"drive.share_succession":      {"Shared item handed to a new manager", 0},
	"drive.public_link_stop":      {"Public link removed with a user who left", 0},
	"calendar.public_link_stop":   {"Calendar link removed with a user who left", 0},
	"drive.delete_permanently":    {"Items deleted permanently", 0},
	"drive.empty_trash":           {"Trash emptied", 0},
	"drive.watermark_change":      {"Watermark of a shared item changed", 0},
	"drive.file_view":             {"File viewed", 0},
	"drive.file_download":         {"File downloaded", 0},
	"drive.file_print":            {"File printed", 0},

	"organization.watermark_change":           {"Organization watermark changed", 0},
	"organization.rename":                     {"Organization renamed", 0},
	"organization.logo_change":                {"Organization logo changed", 0},
	"organization.logo_remove":                {"Organization logo removed", 0},
	"organization.settings_change":            {"Organization settings changed", 0},
	"organization.password_reset_by_code_on":  {"Password reset by email or text message allowed", 0},
	"organization.password_reset_by_code_off": {"Password reset by email or text message turned off", 0},
	"drive.org_volume_rename":                 {"Shared drive renamed", 0},
	"drive.org_volume_delete":                 {"Shared drive deleted", 0},

	"drive.public_link_emails_change": {"People who may open a public link changed", 0},
	"drive.public_link_code_sent":     {"Public link code sent", 0},
	"drive.public_link_code_verified": {"Public link code entered", 0},
	"drive.public_link_code_failed":   {"Wrong public link code entered", 0},
	"drive.public_link_code_refused":  {"Public link code refused: address not on the list, or daily limit reached", 0},
	"drive.public_link_code_locked":   {"Public link locked after too many wrong codes", 0},
	"organization.audit_export":       {"Audit log downloaded", 0},
	"organization.audit_retention":    {"Audit log retention changed", 0},
	"audit.pruned":                    {"Old events removed by retention", 0},
	"audit.rollback_accepted":         {"Lost events accepted by the server operator after a restore or crash", 0},

	"operator.org_create":        {"Organization created by the server operator", 0},
	"operator.org_invite_resent": {"Administrator's invitation sent again by the server operator", 0},
	"operator.org_limits":        {"Limits changed by the server operator", 0},
	"operator.org_sso":           {"Single sign-on set by the server operator", 0},
	"operator.org_sso_removed":   {"Single sign-on removed by the server operator", 0},

	"operator.org_suspend":              {"Organization suspended by the server operator", 0},
	"operator.org_unsuspend":            {"Organization unsuspended by the server operator", 0},
	"operator.org_domain":               {"Custom domain set by the server operator", 0},
	"operator.org_domain_check":         {"Custom domain checked by the server operator", 0},
	"operator.org_domain_removed":       {"Custom domain removed by the server operator", 0},
	"org.domain_in_use":                 {"Own address in use: accounts now sign in only there", 0},
	"operator.org_main_address_allowed": {"Main address allowed for a while by the server operator", 0},
	"operator.org_main_address_closed":  {"Main address closed by the server operator", 0},
	"operator.org_home_reset":           {"Own address marked as not used yet by the server operator", 0},
	"operator.user_suspend":             {"User suspended by the server operator", 0},
	"operator.user_unsuspend":           {"User unsuspended by the server operator", 0},
	"operator.user_quota":               {"User storage changed by the server operator", 0},
	"operator.user_delete":              {"User deleted by the server operator", 0},
	"operator.user_2fa_disable":         {"Two-factor authentication removed by the server operator", 0},
	"operator.member_2fa_grace":         {"Two-factor grace period given by the server operator", 0},
	"operator.org_networks_off":         {"Allowed networks turned off by the server operator", 0},
	"operator.user_2fa_reset":           {"Two-factor authentication reset by the server operator", 0},
	"member.two_factor_reset":           {"Two-factor authentication reset by an administrator", 0},
}

// orgEventName is the name of an action, also of one added after this list.
func orgEventName(action string) string {
	if n, ok := orgEventNames[action]; ok {
		return n.name
	}
	if strings.HasPrefix(action, "operator.") {
		return "Change by the server operator (" + strings.TrimPrefix(action, "operator.") + ")"
	}
	return action
}

const (
	orgEventsPageSize  = 50
	orgEventsExportMax = 10000
)

func (s *Server) orgEventRoutes() {
	s.handle("GET /account/organization/events/organization", true, s.listOrgEvents)
	s.handle("GET /account/organization/events/organization/event-types", true, s.orgEventTypes)
	s.rawRoute("GET /account/organization/events/export/organization", s.exportOrgEvents)
	s.handle("GET /account/organization/events/auth", true, s.listOrgAuthEvents)
	s.handle("GET /account/organization/events/integrity", true, s.orgAuditIntegrity)
	s.handle("POST /account/organization/events/integrity", true, s.checkOrgAuditIntegrity)
	s.handle("PUT /core/v4/organizations/settings/logauth", true, s.setOrgLogAuth)
	s.handle("PUT /core/v4/organizations/settings/audit-retention", true, s.setOrgAuditRetention)
	s.handle("DELETE /logs/organization/auth", true, func(c *ctx) (J, error) {
		if _, err := c.requireOrgAdmin(); err != nil {
			return nil, err
		}
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The audit log of an organization cannot be wiped. Entries are removed when they pass the organization's retention time.")
	})
}

// setOrgLogAuth is the Activity monitor's switch. The log is always kept,
// so turning it on changes nothing and turning it off is refused.
func (s *Server) setOrgLogAuth(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	var req struct{ LogAuth int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.LogAuth != 1 && req.LogAuth != 2 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The audit log of an organization is always on")
	}
	return s.orgSettings(org.id)
}

// orgEventTime reads a time filter: RFC 3339, as the web client sends it,
// or Unix seconds.
func orgEventTime(v string) (int64, bool) {
	if v == "" {
		return 0, false
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.Unix(), true
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil
}

type orgEventRow struct {
	at                                 int64
	action, target, ip, email, display string
}

// orgEventQuery builds the WHERE clause both tabs share: the caller's
// organization, one of the given actions, and the time range.
func orgEventQuery(c *ctx, orgID string, actions []string) (string, []any) {
	q := c.r.URL.Query()
	where := ` WHERE e.tenant_id=? AND e.action IN (` + strings.TrimSuffix(strings.Repeat("?,", len(actions)), ",") + `)`
	args := []any{orgID}
	for _, a := range actions {
		args = append(args, a)
	}
	if t, ok := orgEventTime(q.Get("StartTime")); ok {
		where, args = where+` AND e.time>=?`, append(args, t)
	}
	if t, ok := orgEventTime(q.Get("EndTime")); ok {
		where, args = where+` AND e.time<=?`, append(args, t)
	}
	return where, args
}

// orgEventFrom names each event's actor as they were when they acted
// (actor_email, actor_name, 20261211030000_audit_actor.sql). Events from
// before that record carry no name; they are named from the account only
// while it is still in the organization, never from what a person who left
// is called now, elsewhere.
const orgEventFrom = ` FROM audit_events e LEFT JOIN users u ON u.id=e.actor_user AND u.tenant_id=e.tenant_id
	LEFT JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)`

func (s *Server) orgEventRows(c *ctx, where string, args []any, asc bool, limit, offset int) ([]orgEventRow, int64, error) {
	var total int64
	if err := c.db().QueryRowContext(c.Context(), `SELECT COUNT(*)`+orgEventFrom+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := ` ORDER BY e.id DESC`
	if asc {
		order = ` ORDER BY e.id`
	}
	rows, err := c.db().QueryContext(c.Context(), `SELECT e.time, e.action, e.target,
		CASE WHEN e.actor_outside=1 THEN '' ELSE e.client_ip END, COALESCE(NULLIF(e.actor_email,''), a.email, ''),
		COALESCE(NULLIF(e.actor_name,''), NULLIF(u.display_name,''), u.name, '')`+orgEventFrom+where+order+` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []orgEventRow
	for rows.Next() {
		var r orgEventRow
		if err := rows.Scan(&r.at, &r.action, &r.target, &r.ip, &r.email, &r.display); err != nil {
			return nil, 0, err
		}
		r.email, r.display = publicEmail(r.email), publicEmail(r.display)
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// orgActions lists the organization-tab actions the request asks for: all
// of them, or the ones named in EventTypes[].
func orgActions(c *ctx) []string {
	asked := map[string]bool{}
	q := c.r.URL.Query()
	for _, t := range append(q["EventTypes[]"], q["EventTypes"]...) {
		asked[t] = true
	}
	var out []string
	for a, n := range orgEventNames {
		if n.auth == 0 && (len(asked) == 0 || asked[a]) {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

// orgEvents runs the Organization tab's query for one page or an export.
func (s *Server) orgEvents(c *ctx, orgID string, limit, offset int) ([]orgEventRow, int64, error) {
	actions := orgActions(c)
	if len(actions) == 0 {
		return nil, 0, nil
	}
	q := c.r.URL.Query()
	where, args := orgEventQuery(c, orgID, actions)
	if email := strings.ToLower(strings.TrimSpace(q.Get("Email"))); email != "" {
		where, args = where+` AND LOWER(a.email)=?`, append(args, email)
	}
	if search := strings.TrimSpace(q.Get("Search")); search != "" {
		// The detail as stored, or as shown: the address of the user an
		// event is about (nameOrgEventTargets).
		pattern := likePattern(strings.ToLower(search))
		where, args = where+` AND (LOWER(e.target) COLLATE "C" ILIKE ? ESCAPE '\' OR ((e.action COLLATE "C" ILIKE 'member.%' OR e.action COLLATE "C" ILIKE 'sso.%') AND e.target IN (
			SELECT k.prefix||m.id FROM org_members m JOIN (SELECT 'id=' AS prefix UNION ALL SELECT 'member=') k ON 1=1
			WHERE m.org_id=? AND LOWER(COALESCE((SELECT email FROM addresses WHERE user_id=m.user_id ORDER BY ord LIMIT 1), m.invite_email, '')) COLLATE "C" ILIKE ? ESCAPE '\')))`,
			append(args, pattern, orgID, pattern)
	}
	rows, total, err := s.orgEventRows(c, where, args, strings.EqualFold(q.Get("Sort"), "asc"), limit, offset)
	if err != nil {
		return nil, 0, err
	}
	s.nameOrgEventTargets(c, orgID, rows)
	return rows, total, nil
}

// nameOrgEventTargets puts an address in place of the member ID in the
// detail of member events, where the member still exists.
func (s *Server) nameOrgEventTargets(c *ctx, orgID string, rows []orgEventRow) {
	for i, r := range rows {
		for _, key := range []string{"id=", "member="} {
			if !strings.HasPrefix(r.target, key) || (!strings.HasPrefix(r.action, "member.") && !strings.HasPrefix(r.action, "sso.")) {
				continue
			}
			id, _, _ := strings.Cut(strings.TrimPrefix(r.target, key), ",")
			var email sql.NullString
			err := c.db().QueryRowContext(c.Context(), `SELECT COALESCE((SELECT email FROM addresses WHERE user_id=m.user_id ORDER BY ord LIMIT 1), m.invite_email)
				FROM org_members m WHERE m.id=? AND m.org_id=?`, id, orgID).Scan(&email)
			if err == nil && email.String != "" {
				rows[i].target = email.String
			}
		}
	}
}

func pageParam(c *ctx) int {
	n, _ := strconv.Atoi(c.r.URL.Query().Get("Page"))
	if n < 0 {
		n = 0
	}
	return n
}

func (r orgEventRow) actor() (email, name string) {
	if r.email == "" && strings.HasPrefix(r.action, "operator.") {
		return "", "Server operator"
	}
	return r.email, r.display
}

func (s *Server) listOrgEvents(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.activity_log.read")
	if err != nil {
		return nil, err
	}
	rows, total, err := s.orgEvents(c, org.id, orgEventsPageSize, pageParam(c)*orgEventsPageSize)
	if err != nil {
		return nil, err
	}
	items := []J{}
	for _, r := range rows {
		email, name := r.actor()
		items = append(items, J{"Time": time.Unix(r.at, 0).UTC().Format(time.RFC3339), "EventType": r.action,
			"EventTypeName": orgEventName(r.action), "EventDetail": r.target, "User": email, "UserName": name})
	}
	return J{"Items": items, "Total": total}, nil
}

func (s *Server) orgEventTypes(c *ctx) (J, error) {
	if _, err := c.requireOrgAdminFor("account.activity_log.read"); err != nil {
		return nil, err
	}
	items := []J{}
	for a, n := range orgEventNames {
		if n.auth == 0 {
			items = append(items, J{"EventType": a, "EventTypeName": n.name})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i]["EventType"].(string) < items[j]["EventType"].(string) })
	return J{"Items": items}, nil
}

// exportOrgEvents answers the Organization tab's download with a CSV file
// of the events the filters match, up to orgEventsExportMax.
func (s *Server) exportOrgEvents(c *ctx) {
	if err := s.authenticate(c); err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	org, err := c.requireOrgAdminFor("account.activity_log.export")
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	// Downloading the log is itself recorded.
	format := strings.ToLower(c.r.URL.Query().Get("Format"))
	s.appendAudit(c.Context(), auditRecord{tenant: org.id, user: c.userID, session: c.uid, action: "organization.audit_export",
		target: "format=" + map[bool]string{true: "jsonl", false: "csv"}[format == "jsonl"], ip: s.clientIP(c.r)})
	if format == "jsonl" {
		s.exportOrgEventsJSON(c, org.id)
		return
	}
	rows, total, err := s.orgEvents(c, org.id, orgEventsExportMax, 0)
	if err != nil {
		s.writeErr(c.w, c.r, err)
		return
	}
	code := "1000"
	if total > orgEventsExportMax {
		code = strconv.Itoa(codeNotAllowed) // the client then says the download was cut
	}
	c.w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	c.w.Header().Set("Content-Disposition", "attachment; filename=organization-events.csv")
	c.w.Header().Set("X-Pm-Code", code)
	w := csv.NewWriter(c.w)
	w.Write([]string{"Time", "User", "User name", "Event", "Details", "IP"})
	for _, r := range rows {
		email, name := r.actor()
		w.Write([]string{time.Unix(r.at, 0).UTC().Format(time.RFC3339), csvSafe(email), csvSafe(name), orgEventName(r.action), csvSafe(r.target), r.ip})
	}
	w.Flush()
}

// csvSafe keeps a spreadsheet from reading a value as a formula.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// listOrgAuthEvents is the Accounts tab: sign-ins and security changes of
// the members whose addresses are in Emails[].
func (s *Server) listOrgAuthEvents(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.activity_log.read")
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	// One array parameter, not a "?" per address: the statement's text stays
	// the same whatever the number of addresses, so a request cannot make
	// the database driver prepare and keep a new statement per list length.
	var emails []string
	for _, e := range append(q["Emails[]"], q["Emails"]...) {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			emails = append(emails, e)
		}
	}
	if len(emails) == 0 {
		return J{"Items": []J{}, "Total": 0}, nil
	}
	var actions []string
	for a, n := range orgEventNames {
		if n.auth != 0 {
			actions = append(actions, a)
		}
	}
	sort.Strings(actions)
	where, args := orgEventQuery(c, org.id, actions)
	// Only members of this organization, whatever addresses are asked for.
	where += ` AND e.actor_user IN (SELECT m.user_id FROM org_members m JOIN addresses ma ON ma.user_id=m.user_id
		WHERE m.org_id=? AND LOWER(ma.email) = ANY(?))`
	args = append(args, org.id, emails)
	if ip := strings.TrimSpace(q.Get("IP")); ip != "" {
		where, args = where+` AND e.client_ip=?`, append(args, ip)
	}
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 || size > 100 {
		size = orgEventsPageSize
	}
	rows, total, err := s.orgEventRows(c, where, args, false, size, pageParam(c)*size)
	if err != nil {
		return nil, err
	}
	items := []J{}
	for _, r := range rows {
		items = append(items, J{"Data": J{
			"Time": r.at, "Event": orgEventNames[r.action].auth, "Description": orgEventName(r.action), "Status": nil,
			"User": J{"Email": r.email, "Name": r.display}, "IP": r.ip, "Location": nil, "InternetProvider": nil,
			"AppVersion": nil, "Device": "", "ProtectionDesc": nil, "Protection": nil, "UserID": 0,
		}})
	}
	return J{"Items": items, "Total": total}, nil
}
