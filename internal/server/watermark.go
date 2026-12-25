package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Watermarks (docs/watermark.md, "the standard").
//
// The server stores only encrypted bytes, so it cannot draw a watermark on
// them. It keeps the policy instead: per organization, set by its
// administrators, and per share, set by whoever manages the share. Clients
// ask for the policy that applies to an item before they show, download or
// print it, draw the watermark themselves after decrypting (the SDK in
// sdk/watermark does this for the web), and report what they did, which
// lands in the organization's audit log. A modified client can skip all of
// this: watermarks deter and trace, they do not enforce.

// Watermark policy version this server speaks. Clients ignore fields they do
// not know and refuse to draw a policy whose Version is higher than theirs
// only by falling back to the defaults of the fields they know.
const watermarkVersion = 1

// watermarkPolicy is the policy as it is stored and served.
type watermarkPolicy struct {
	Version  int
	Enabled  bool
	Template string  // text with placeholders, see docs/watermark.md
	Opacity  float64 // 0.02 to 1
	FontSize int     // CSS pixels at 1x, 8 to 96
	Angle    int     // degrees, -90 to 90; negative rises to the right
	Color    string  // #RRGGBB
	Spacing  float64 // gap between repetitions, in multiples of the text size, 0.5 to 4
	Apply    struct {
		Preview, Download, Print bool
	}
	// IncludeOwner also watermarks the item for the owner of its drive.
	IncludeOwner bool
	// Locked (organizations only): shares cannot turn the watermark off or
	// replace it with their own.
	Locked bool
}

func defaultWatermark() watermarkPolicy {
	p := watermarkPolicy{Version: watermarkVersion, Template: "{email} · {date} {time} · {ip}", Opacity: 0.18,
		FontSize: 16, Angle: -30, Color: "#808080", Spacing: 1.5}
	p.Apply.Preview, p.Apply.Download, p.Apply.Print = true, true, true
	return p
}

var watermarkColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

const (
	watermarkTemplateMax = 200 // characters
	watermarkLinesMax    = 3
)

// check validates a policy sent by a client and fills in its version.
func (p *watermarkPolicy) check() error {
	bad := func(msg string) error { return errf(http.StatusUnprocessableEntity, codeInvalidValue, msg) }
	p.Version = watermarkVersion
	p.Template = strings.ReplaceAll(p.Template, "\r\n", "\n")
	switch {
	case utf8.RuneCountInString(p.Template) > watermarkTemplateMax:
		return bad("The watermark text is too long")
	case strings.Count(p.Template, "\n") >= watermarkLinesMax:
		return bad("The watermark text has too many lines")
	case p.Enabled && strings.TrimSpace(p.Template) == "":
		return bad("The watermark text is empty")
	case p.Opacity < 0.02 || p.Opacity > 1:
		return bad("The watermark opacity must be between 0.02 and 1")
	case p.FontSize < 8 || p.FontSize > 96:
		return bad("The watermark text size must be between 8 and 96")
	case p.Angle < -90 || p.Angle > 90:
		return bad("The watermark angle must be between -90 and 90 degrees")
	case !watermarkColor.MatchString(p.Color):
		return bad("The watermark color must be #RRGGBB")
	case p.Spacing < 0.5 || p.Spacing > 4:
		return bad("The watermark spacing must be between 0.5 and 4")
	}
	for _, r := range p.Template {
		if r != '\n' && (r < 0x20 || r == 0x7f) {
			return bad("The watermark text has control characters")
		}
	}
	return nil
}

const (
	wmScopeOrg   = "org"
	wmScopeShare = "share"

	wmModeInherit = "inherit" // no row: the organization's policy applies
	wmModeCustom  = "custom"
	wmModeOff     = "off"
)

// readWatermark loads one stored policy; ok is false when there is none.
func readWatermark(q querier, scope, id string) (mode string, p watermarkPolicy, ok bool, err error) {
	var data string
	err = q.QueryRow(`SELECT mode, data FROM watermark_policies WHERE scope=? AND scope_id=?`, scope, id).Scan(&mode, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return wmModeInherit, defaultWatermark(), false, nil
	}
	if err != nil {
		return "", p, false, err
	}
	p = defaultWatermark()
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return "", p, false, err
	}
	return mode, p, true, nil
}

func (s *Server) writeWatermark(c *ctx, scope, id, mode string, p watermarkPolicy) error {
	if mode == wmModeInherit {
		_, err := c.db().ExecContext(c.Context(), `DELETE FROM watermark_policies WHERE scope=? AND scope_id=?`, scope, id)
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = c.db().ExecContext(c.Context(), `INSERT INTO watermark_policies(scope,scope_id,mode,data,updated,updated_by) VALUES(?,?,?,?,?,?)
		ON CONFLICT(scope,scope_id) DO UPDATE SET mode=excluded.mode, data=excluded.data, updated=excluded.updated, updated_by=excluded.updated_by`,
		scope, id, mode, string(data), store.Now(), c.userID)
	return err
}

// volumeTenant is the organization (tenant) whose data a volume holds: the
// organization of a shared drive, else its owner's tenant. owner is the
// person whose drive it is, for the owner exemption; a shared drive belongs
// to its organization, not to the administrator who made it (who is only
// its volume's user_id), so it has none.
func volumeTenant(q querier, volumeID string) (tenant, owner string, err error) {
	err = q.QueryRow(`SELECT CASE WHEN v.org_id<>'' THEN v.org_id ELSE u.tenant_id END, CASE WHEN v.org_id<>'' THEN '' ELSE v.user_id END
		FROM volumes v JOIN users u ON u.id=v.user_id WHERE v.id=?`, volumeID).Scan(&tenant, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errNotFound
	}
	return tenant, owner, err
}

// effectiveWatermark resolves the policy for a link: the nearest share at or
// above the link with a policy of its own, else the organization's. A
// locked organization policy wins over every share.
func effectiveWatermark(q querier, volumeID, linkID, topLinkID string) (p watermarkPolicy, source, shareID string, err error) {
	tenant, _, err := volumeTenant(q, volumeID)
	if err != nil {
		return p, "", "", err
	}
	_, org, hasOrg, err := readWatermark(q, wmScopeOrg, tenant)
	if err != nil {
		return p, "", "", err
	}
	if hasOrg && org.Locked && org.Enabled {
		return org, wmScopeOrg, "", nil
	}
	for cur, depth := linkID, 0; cur != "" && depth < 1000; depth++ {
		var mode, data string
		err := q.QueryRow(`SELECT w.scope_id, w.mode, w.data FROM shares s JOIN watermark_policies w ON w.scope='share' AND w.scope_id=s.id
			WHERE s.volume_id=? AND s.link_id=? ORDER BY s.created, s.id LIMIT 1`, volumeID, cur).Scan(&shareID, &mode, &data)
		if err == nil {
			p = defaultWatermark()
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				return p, "", "", err
			}
			if mode == wmModeOff {
				p.Enabled = false
			}
			return p, wmScopeShare, shareID, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return p, "", "", err
		}
		if cur == topLinkID {
			break
		}
		var parent sql.NullString
		err = q.QueryRow(`SELECT parent_id FROM links WHERE volume_id=? AND id=?`, volumeID, cur).Scan(&parent)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return p, "", "", err
		}
		cur = parent.String
	}
	if hasOrg {
		return org, wmScopeOrg, "", nil
	}
	p = defaultWatermark()
	p.Enabled = false
	return p, "none", "", nil
}

// watermarkJSON is the answer to the clients that draw a watermark: the
// policy, where it comes from, and the values of the placeholders only the
// server knows.
func (s *Server) watermarkJSON(c *ctx, p watermarkPolicy, source, shareID string, exempt bool, viewer J) J {
	p.Locked = false // an organization detail, not for viewers
	w := J{"Source": source, "ShareID": shareID, "Exempt": exempt}
	if exempt {
		// The owner sees no watermark, but a client may show them what others
		// see, marked as a sample, so they can tell it works.
		if p.Enabled {
			w["OwnerSample"] = p
		}
		p.Enabled = false
	}
	w["Policy"] = p
	viewer["IP"] = s.clientIP(c.r)
	viewer["Time"] = store.Now()
	return J{"Watermark": w, "Viewer": viewer}
}

// viewerJSON names the signed-in caller for the {email} and {name} placeholders.
func (s *Server) viewerJSON(c *ctx) J {
	var name, display, email string
	_ = c.db().QueryRowContext(c.Context(), `SELECT u.name, u.display_name, COALESCE((SELECT a.email FROM addresses a WHERE a.user_id=u.id ORDER BY a.ord LIMIT 1),'')
		FROM users u WHERE u.id=?`, c.userID).Scan(&name, &display, &email)
	if display == "" {
		display = publicEmail(name)
	}
	return J{"Email": publicEmail(email), "DisplayName": display, "Anonymous": false}
}

// linkWatermark serves GET /drive/v2/volumes/{volumeID}/links/{linkID}/watermark.
func (s *Server) linkWatermark(c *ctx) (J, error) {
	v, l := c.r.PathValue("volumeID"), c.r.PathValue("linkID")
	ok, err := s.canRead(readRights{}, c.db(), c.userID, v, l)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNotFound
	}
	p, source, shareID, err := effectiveWatermark(c.db(), v, l, "")
	if err != nil {
		return nil, err
	}
	_, owner, err := volumeTenant(c.db(), v)
	if err != nil {
		return nil, err
	}
	return s.watermarkJSON(c, p, source, shareID, owner != "" && owner == c.userID && !p.IncludeOwner, s.viewerJSON(c)), nil
}

// publicWatermark serves GET /drive/urls/{token}/watermark for visitors of
// a public link: the share's policy, or one of a share further down when
// LinkID names an item inside it.
func (s *Server) publicWatermark(c *ctx) (J, error) {
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	// A link restricted to email addresses tells nothing, and records
	// nothing, for a visitor who has not proved one (public_email.go).
	if err := s.visitorGate(c, u); err != nil {
		return nil, err
	}
	link, err := s.publicLinkIn(c.db(), u, c.r.URL.Query().Get("LinkID"))
	if err != nil {
		return nil, err
	}
	p, source, shareID, err := effectiveWatermark(c.db(), u.VolumeID, link, u.LinkID)
	if err != nil {
		return nil, err
	}
	return s.watermarkJSON(c, p, source, shareID, false, J{"Email": "", "DisplayName": "", "Anonymous": true}), nil
}

// publicLinkIn checks that a link is the public link's own or below it, and
// returns it; "" means the link's own.
func (s *Server) publicLinkIn(q querier, u *shareURL, linkID string) (string, error) {
	if linkID == "" || linkID == u.LinkID {
		return u.LinkID, nil
	}
	a := &access{volumeID: u.VolumeID, public: true, roots: map[string]int{u.LinkID: u.Permissions}}
	p, err := a.perms(q, linkID)
	if err != nil {
		return "", err
	}
	if p&permRead != permRead {
		return "", errNotFound
	}
	return linkID, nil
}

// Actions a client reports, and their names in the audit log.
var watermarkEvents = map[string]string{
	"view":     "drive.file_view",
	"download": "drive.file_download",
	"print":    "drive.file_print",
}

type watermarkEventReq struct {
	Action      string
	Watermarked bool // the client drew the watermark
	Count       int  // files in a multi-file download, at least 1
}

func (r *watermarkEventReq) check() (string, error) {
	action, ok := watermarkEvents[r.Action]
	if !ok || r.Count < 0 || r.Count > 10000 {
		return "", errBadInput
	}
	return action, nil
}

// linkWatermarkEvent serves POST .../links/{linkID}/watermark/events: a
// client opened, downloaded or printed an item.
func (s *Server) linkWatermarkEvent(c *ctx) (J, error) {
	var req watermarkEventReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	action, err := req.check()
	if err != nil {
		return nil, err
	}
	v, l := c.r.PathValue("volumeID"), c.r.PathValue("linkID")
	ok, err := s.canRead(readRights{}, c.db(), c.userID, v, l)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNotFound
	}
	tenant, _, err := volumeTenant(c.db(), v)
	if err != nil {
		return nil, err
	}
	s.auditAccess(c, tenant, c.userID, c.uid, action, "volume="+v+",link="+l+watermarkedSuffix(req.Watermarked))
	return J{}, nil
}

// publicWatermarkEvent is linkWatermarkEvent for visitors of a public link.
func (s *Server) publicWatermarkEvent(c *ctx) (J, error) {
	var req struct {
		watermarkEventReq
		LinkID string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	action, err := req.check()
	if err != nil {
		return nil, err
	}
	u, err := s.publicURLByToken(c, c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if err := s.visitorGate(c, u); err != nil {
		return nil, err
	}
	link, err := s.publicLinkIn(c.db(), u, req.LinkID)
	if err != nil {
		return nil, err
	}
	tenant, _, err := volumeTenant(c.db(), u.VolumeID)
	if err != nil {
		return nil, err
	}
	s.auditAccess(c, tenant, "", "", action, "url="+u.ID+",volume="+u.VolumeID+",link="+link+watermarkedSuffix(req.Watermarked))
	return J{}, nil
}

func watermarkedSuffix(w bool) string {
	if w {
		return ",watermarked=1"
	}
	return ""
}

// watermarkEventDedup is how long the same person's same action on the
// same item from the same address is recorded once.
const watermarkEventDedup = 60

// auditAccess records a view, download or print in the audit log of the
// organization that owns the item (not the viewer's), so its administrators
// see who opened their files. Repeats within a minute are dropped.
func (s *Server) auditAccess(c *ctx, tenant, user, session, action, target string) {
	ctx := context.WithoutCancel(c.Context())
	ip, now := s.clientIP(c.r), store.Now()
	var n int
	if err := c.db().QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND time>=? AND actor_user=? AND action=?
		AND target=? AND client_ip=?`, tenant, now-watermarkEventDedup, user, action, target, ip).Scan(&n); err == nil && n > 0 {
		return
	}
	s.appendAudit(ctx, auditRecord{tenant: tenant, at: now, user: user, session: session, action: action, target: target, ip: ip})
}

// ---- Settings ----

type watermarkSetReq struct {
	Mode   string // inherit, custom or off (shares); custom or off (organizations)
	Policy watermarkPolicy
}

// orgWatermark serves GET /drive/v2/organization/watermark.
func (s *Server) orgWatermark(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.security_policy.read")
	if err != nil {
		return nil, err
	}
	_, p, ok, err := readWatermark(c.db(), wmScopeOrg, org.id)
	if err != nil {
		return nil, err
	}
	if !ok {
		p.Enabled = false
	}
	return J{"Policy": p, "Default": defaultWatermark()}, nil
}

// setOrgWatermark serves PUT /drive/v2/organization/watermark.
func (s *Server) setOrgWatermark(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	var req watermarkSetReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := req.Policy.check(); err != nil {
		return nil, err
	}
	if err := s.writeWatermark(c, wmScopeOrg, org.id, wmModeCustom, req.Policy); err != nil {
		return nil, err
	}
	return J{"Policy": req.Policy}, nil
}

// shareWatermark serves GET /drive/v2/shares/{shareID}/watermark, for the
// people who manage the share: its own setting and the organization's.
func (s *Server) shareWatermark(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	mode, p, _, err := readWatermark(c.db(), wmScopeShare, sh.ID)
	if err != nil {
		return nil, err
	}
	tenant, _, err := volumeTenant(c.db(), sh.VolumeID)
	if err != nil {
		return nil, err
	}
	_, org, hasOrg, err := readWatermark(c.db(), wmScopeOrg, tenant)
	if err != nil {
		return nil, err
	}
	var orgJSON any
	if hasOrg {
		orgJSON = org
	}
	eff, source, _, err := effectiveWatermark(c.db(), sh.VolumeID, sh.LinkID, "")
	if err != nil {
		return nil, err
	}
	return J{"Mode": mode, "Policy": p, "Organization": orgJSON, "Locked": hasOrg && org.Locked && org.Enabled,
		"Effective": J{"Policy": eff, "Source": source}}, nil
}

// setShareWatermark serves PUT /drive/v2/shares/{shareID}/watermark.
func (s *Server) setShareWatermark(c *ctx) (J, error) {
	sh, err := s.manageShare(c.db(), c.userID, c.r.PathValue("shareID"))
	if err != nil {
		return nil, err
	}
	// The watermark is the owner's and the administrators' policy. An
	// editor who manages access only because the owner lets editors share
	// holds that lent, and must not turn it off or weaken it (sharing.go).
	if err := sh.mayGrant(permAdmin); err != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only the owner or an administrator can change the watermark")
	}
	var req watermarkSetReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	switch req.Mode {
	case wmModeInherit, wmModeOff:
		req.Policy = defaultWatermark()
		req.Policy.Enabled = req.Mode != wmModeOff
	case wmModeCustom:
		if err := req.Policy.check(); err != nil {
			return nil, err
		}
	default:
		return nil, errBadInput
	}
	req.Policy.Locked = false
	tenant, _, err := volumeTenant(c.db(), sh.VolumeID)
	if err != nil {
		return nil, err
	}
	if _, org, ok, err := readWatermark(c.db(), wmScopeOrg, tenant); err != nil {
		return nil, err
	} else if ok && org.Locked && org.Enabled && req.Mode != wmModeInherit {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your organization sets the watermark for everything it shares")
	}
	if err := s.writeWatermark(c, wmScopeShare, sh.ID, req.Mode, req.Policy); err != nil {
		return nil, err
	}
	// The route's own audit entry (audit.go) goes to the log of the person
	// who made the change. When that is not the organization that owns the
	// item (someone from outside who manages the share), its administrators
	// must still see that the watermark of their file changed.
	if tenant != c.tenantID {
		s.auditAccess(c, tenant, c.userID, c.uid, "drive.watermark_change", "shareID="+sh.ID+",mode="+req.Mode)
	}
	return s.shareWatermark(c)
}

// linkShare finds the share of a shared item and puts it in the path, so
// clients that know items, not shares (the Drive SDK hides share IDs), can
// use the share settings: .../links/{linkID}/watermark/settings.
func (s *Server) linkShare(h handler) handler {
	return func(c *ctx) (J, error) {
		var shareID string
		err := c.db().QueryRowContext(c.Context(), `SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id
			WHERE s.volume_id=? AND s.link_id=? AND (s.type=? OR (s.type=1 AND v.org_id<>'')) ORDER BY s.created, s.id LIMIT 1`,
			c.r.PathValue("volumeID"), c.r.PathValue("linkID"), shareStandard).Scan(&shareID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		if err != nil {
			return nil, err
		}
		c.r.SetPathValue("shareID", shareID)
		return h(c)
	}
}

func (s *Server) watermarkRoutes() {
	s.handle("GET /drive/v2/organization/watermark", true, s.orgWatermark)
	s.handle("PUT /drive/v2/organization/watermark", true, s.setOrgWatermark)
	// GET /drive/v2/shares/{shareID}/watermark is in the dispatch of sharingRoutes.
	s.handle("PUT /drive/v2/shares/{shareID}/watermark", true, s.setShareWatermark)
	s.handle("GET /drive/v2/volumes/{volumeID}/links/{linkID}/watermark", true, s.linkWatermark)
	s.handle("POST /drive/v2/volumes/{volumeID}/links/{linkID}/watermark/events", true, s.linkWatermarkEvent)
	s.handle("GET /drive/v2/volumes/{volumeID}/links/{linkID}/watermark/settings", true, s.linkShare(s.shareWatermark))
	s.handle("PUT /drive/v2/volumes/{volumeID}/links/{linkID}/watermark/settings", true, s.linkShare(s.setShareWatermark))
	s.handle("GET /drive/urls/{token}/watermark", false, s.publicWatermark)
	s.handle("POST /drive/urls/{token}/watermark/events", false, s.publicWatermarkEvent)
}

// deleteShareWatermarks removes the watermark policies of the shares of
// linkID that are about to be deleted (all but a volume's root share).
func deleteShareWatermarks(tx *sql.Tx, volumeID, linkID string) error {
	_, err := tx.Exec(`DELETE FROM watermark_policies WHERE scope='share' AND scope_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`, volumeID, linkID)
	return err
}
