package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Activity feed: who did what to which item, and when, across the caller's
// own volumes and everything shared with them, modelled on Nextcloud's
// Activity app (docs/activity.md).
//
// Proton's clients have no such view and no such route, so this is a
// vaultdrive extension, read by the small Activity page that web/build.sh
// adds to the Drive web app (web/activity). The server stores IDs only:
// names are encrypted, so the client decrypts them from the links it can
// still open, and shows a deleted item as such. The activity emails
// (activity_mail.go) cannot name items either, and link to that page.

// Activity actions, as served in Action.
const (
	actFolderCreate    = "folder.create"
	actFileUpload      = "file.upload"
	actFileEdit        = "file.edit"
	actRevisionRestore = "file.revision_restore"
	actRename          = "rename"
	actMove            = "move"
	actCopy            = "copy"
	actTrash           = "trash"
	actRestore         = "restore"
	actDelete          = "delete"
	actShareInvite     = "share.invite"
	actShareJoin       = "share.join"
	actShareRemove     = "share.remove_member"
	actShareStop       = "share.stop"
	actPublicLink      = "public_link.create"
	actPublicLinkStop  = "public_link.delete"
)

// Activity types group the actions, as Nextcloud's activity settings do;
// each type is shown in the stream and mailed or not, per user.
const (
	typeFileChanged = "file_changed"
	typeShared      = "shared"
	typePublicLinks = "public_links"
)

var activityTypes = []string{typeFileChanged, typeShared, typePublicLinks}

func activityType(action string) string {
	switch {
	case strings.HasPrefix(action, "share."):
		return typeShared
	case strings.HasPrefix(action, "public_link."):
		return typePublicLinks
	}
	return typeFileChanged
}

// activity is one entry of the feed, recorded in the same transaction as the
// change it describes, so a rolled-back change leaves no entry.
type activity struct {
	Action           string
	Actor            string // user ID; empty for a public-link visitor
	Target           string // user ID of the person invited or removed
	LinkID, ParentID string
	FromParentID     string // the old folder of a move
	LinkType         int
	Detail           string // the email of an invited or removed person
}

func addActivity(q querier, volumeID string, a activity) error {
	_, err := q.Exec(`INSERT INTO activity(volume_id,link_id,link_type,parent_id,from_parent_id,actor_user,target_user,action,detail,created)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, volumeID, a.LinkID, a.LinkType, a.ParentID, a.FromParentID, a.Actor, a.Target, a.Action, a.Detail, store.Now())
	return err
}

// linkActivity records an action on a link as it is now.
func linkActivity(q querier, volumeID, actor, action string, l *link) error {
	return addActivity(q, volumeID, activity{Action: action, Actor: actor, LinkID: l.ID, ParentID: l.ParentID.String, LinkType: l.Type})
}

// shareActivity records an action on the shared link of a share.
func shareActivity(q querier, shareID string, a activity) error {
	var volumeID string
	var parent sql.NullString
	err := q.QueryRow(`SELECT s.volume_id, s.link_id, l.type, l.parent_id FROM shares s JOIN links l ON l.volume_id=s.volume_id AND l.id=s.link_id
		WHERE s.id=?`, shareID).Scan(&volumeID, &a.LinkID, &a.LinkType, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	a.ParentID = parent.String
	return addActivity(q, volumeID, a)
}

// ---- Settings ----

// Email batching, Nextcloud's notify_setting_batchtime.
const (
	batchHourly = 0
	batchDaily  = 1
	batchWeekly = 2
	batchASAP   = 3
)

type activityTypeSetting struct {
	Type          string
	Stream, Email bool
}

type activitySettings struct {
	Types      []activityTypeSetting
	EmailBatch int
	Self       bool // list your own actions in the stream
	SelfEmail  bool // and in the emails
}

func defaultActivitySettings() activitySettings {
	st := activitySettings{EmailBatch: batchHourly, Self: true}
	for _, t := range activityTypes {
		st.Types = append(st.Types, activityTypeSetting{Type: t, Stream: true})
	}
	return st
}

func (st *activitySettings) typeSetting(t string) activityTypeSetting {
	for _, ts := range st.Types {
		if ts.Type == t {
			return ts
		}
	}
	return activityTypeSetting{Type: t, Stream: true}
}

func (st *activitySettings) emailOn() bool {
	for _, ts := range st.Types {
		if ts.Email {
			return true
		}
	}
	return false
}

func loadActivitySettings(q querier, userID string) (activitySettings, error) {
	st := defaultActivitySettings()
	var raw string
	err := q.QueryRow(`SELECT data FROM activity_settings WHERE user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	var saved activitySettings
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return st, err
	}
	st.EmailBatch, st.Self, st.SelfEmail = saved.EmailBatch, saved.Self, saved.SelfEmail
	for i, ts := range st.Types {
		for _, v := range saved.Types {
			if v.Type == ts.Type {
				st.Types[i] = v
			}
		}
	}
	return st, nil
}

// activityEmailAddress is where a user's activity emails go: the recovery
// and notification address of their account settings, or else their first
// address that can receive mail. "" when there is none or no mailer.
func (s *Server) activityEmailAddress(userID string) (string, error) {
	if s.cfg.Mailer == nil {
		return "", nil
	}
	st, err := s.loadSettings(userID)
	if err != nil {
		return "", err
	}
	if e, ok := st["Email"].(map[string]any); ok {
		if v, ok := e["Value"].(string); ok && strings.Contains(v, "@") {
			return v, nil
		}
	}
	rows, err := s.st.SystemQ("activity emails").Query(`SELECT email FROM addresses WHERE user_id=? ORDER BY ord`, userID)
	if err != nil {
		return "", err
	}
	var emails []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return "", err
		}
		emails = append(emails, publicEmail(e))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	for _, e := range emails {
		if s.externalAddress(e) {
			return e, nil
		}
	}
	return "", nil
}

func (s *Server) activitySettingsJSON(userID string, st activitySettings) (J, error) {
	addr, err := s.activityEmailAddress(userID)
	if err != nil {
		return nil, err
	}
	types := []J{}
	for _, t := range st.Types {
		types = append(types, J{"Type": t.Type, "Stream": t.Stream, "Email": t.Email})
	}
	return J{"Settings": J{
		"Types": types, "EmailBatch": st.EmailBatch, "Self": st.Self, "SelfEmail": st.SelfEmail,
		"EmailAvailable": s.cfg.Mailer != nil, "EmailAddress": addr,
	}}, nil
}

func (s *Server) getActivitySettings(c *ctx) (J, error) {
	st, err := loadActivitySettings(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	return s.activitySettingsJSON(c.userID, st)
}

// updateActivitySettings changes the fields sent and keeps the others.
func (s *Server) updateActivitySettings(c *ctx) (J, error) {
	var req struct {
		Types           []activityTypeSetting
		EmailBatch      *int
		Self, SelfEmail *bool
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.EmailBatch != nil && (*req.EmailBatch < batchHourly || *req.EmailBatch > batchASAP) {
		return nil, errBadInput
	}
	for _, t := range req.Types {
		if !slices.Contains(activityTypes, t.Type) {
			return nil, errBadInput
		}
	}
	var st activitySettings
	err := s.st.TxContext(store.WithLocks(c.Context(), "user:"+c.userID), func(tx *sql.Tx) error {
		var err error
		if st, err = loadActivitySettings(tx, c.userID); err != nil {
			return err
		}
		wasOn := st.emailOn()
		for _, t := range req.Types {
			for i := range st.Types {
				if st.Types[i].Type == t.Type {
					st.Types[i] = t
				}
			}
		}
		if req.EmailBatch != nil {
			st.EmailBatch = *req.EmailBatch
		}
		if req.Self != nil {
			st.Self = *req.Self
		}
		if req.SelfEmail != nil {
			st.SelfEmail = *req.SelfEmail
		}
		b, err := json.Marshal(st)
		if err != nil {
			return err
		}
		on := st.emailOn()
		if _, err := tx.Exec(`INSERT INTO activity_settings(user_id,data,email_on) VALUES(?,?,?)
			ON CONFLICT(user_id) DO UPDATE SET data=excluded.data, email_on=excluded.email_on`, c.userID, string(b), on); err != nil {
			return err
		}
		// Turning emails on starts from now, not with a mail of everything so far.
		if on && !wasOn {
			_, err = tx.Exec(`UPDATE activity_settings SET mailed_id=(SELECT COALESCE(MAX(id),0) FROM activity), mailed_at=?
				WHERE user_id=?`, store.Now(), c.userID)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.activitySettingsJSON(c.userID, st)
}

// ---- Reading the feed ----

const (
	activityPageSize    = 50
	activityMaxPageSize = 150
	// activityScanLimit bounds the entries one request reads while skipping
	// those the caller may not see (outside what was shared with them).
	activityScanLimit = 2000
)

type activityRow struct {
	ID                                       int64
	VolumeID, LinkID, ParentID, FromParentID string
	Actor, Target, Act, Detail               string
	LinkType                                 int
	Created                                  int64
}

// feedQuery selects a user's activity.
type feedQuery struct {
	userID       string
	volume, link string // narrow to one volume or one item
	filter       string // all, self (by you), others (by others), or an activity type
	before       int64  // newest first, entries older than this; 0 for the newest
	after        int64  // with forward: oldest first, entries newer than this (the mailer)
	forward      bool
	size         int
	stream       bool // apply the user's stream settings
	email        bool // keep only what the user's email settings mail
}

// feed reads one page of a user's activity: the entries they may see,
// whether more may follow, and the ID of the last entry scanned, from which
// the next page continues.
//
// It reads across organizations (a system scope) on purpose: the person
// sees the entries naming them (target_user) from organizations whose
// shares they have since left, such as being removed from one, which the
// scope of their requests no longer reaches. Every read is bounded by the
// person: their own volumes and memberships, entries naming them, and
// canSeeActivity on each entry.
func (s *Server) feed(fq feedQuery) (rows []activityRow, more bool, last int64, err error) {
	st, err := loadActivitySettings(s.st.SystemQ("activity emails"), fq.userID)
	if err != nil {
		return nil, false, 0, err
	}
	volumes, err := s.activityVolumes(fq.userID)
	if err != nil {
		return nil, false, 0, err
	}
	if fq.volume != "" {
		if _, ok := volumes[fq.volume]; !ok {
			return nil, false, 0, errNotFound
		}
		volumes = map[string]bool{fq.volume: volumes[fq.volume]}
	}
	args := []any{fq.userID}
	where := `(target_user=?`
	if len(volumes) > 0 {
		where += ` OR volume_id IN (?` + strings.Repeat(",?", len(volumes)-1) + `)`
		for v := range volumes {
			args = append(args, v)
		}
	}
	// A deleted shared drive takes its history with it: nothing in it can
	// be opened or named any more, not even by the people it was shared with.
	where += `) AND volume_id NOT IN (SELECT id FROM volumes WHERE state<>1)`
	if fq.volume != "" {
		where += ` AND volume_id=?`
		args = append(args, fq.volume)
	}
	if fq.link != "" {
		where += ` AND link_id=?`
		args = append(args, fq.link)
	}

	rights := map[string]*access{}
	scanned := 0
	last = fq.before
	if fq.forward {
		last = fq.after
	}
	for scanned < activityScanLimit {
		batch, err := s.activityBatch(where, args, fq.forward, last, fq.size+1)
		if err != nil {
			return nil, false, 0, err
		}
		for _, r := range batch {
			if len(rows) == fq.size || scanned == activityScanLimit {
				return rows, true, last, nil
			}
			scanned++
			last = r.ID
			if !fq.wants(&st, &r) {
				continue
			}
			ok, err := s.canSeeActivity(rights, fq.userID, volumes, &r)
			if err != nil {
				return nil, false, 0, err
			}
			if ok {
				rows = append(rows, r)
			}
		}
		if len(batch) < fq.size+1 {
			return rows, false, last, nil
		}
	}
	return rows, true, last, nil
}

// wants applies the filter and the user's settings to an entry.
func (fq *feedQuery) wants(st *activitySettings, r *activityRow) bool {
	self := r.Actor != "" && r.Actor == fq.userID
	typ := activityType(r.Act)
	switch fq.filter {
	case "", "all":
	case "self":
		if !self {
			return false
		}
	case "others":
		if self {
			return false
		}
	default:
		if typ != fq.filter {
			return false
		}
	}
	ts := st.typeSetting(typ)
	if fq.stream && (!ts.Stream || (self && !st.Self && fq.filter != "self")) {
		return false
	}
	if fq.email {
		if !ts.Email || (self && !st.SelfEmail) {
			return false
		}
		// The invitee was already told by the invitation email (notify.go).
		if r.Act == actShareInvite && r.Target == fq.userID {
			return false
		}
	}
	return true
}

// activityVolumes maps each volume whose activity the user may read to
// whether they own it.
func (s *Server) activityVolumes(userID string) (map[string]bool, error) {
	rows, err := s.st.SystemQ("activity emails").Query(`SELECT id, 1 FROM volumes WHERE user_id=? AND state=1
		UNION SELECT DISTINCT s.volume_id, 0 FROM members m JOIN shares s ON s.id=m.share_id
		JOIN volumes v ON v.id=s.volume_id WHERE m.user_id=? AND v.user_id<>? AND v.state=1`, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var owner int
		if err := rows.Scan(&id, &owner); err != nil {
			return nil, err
		}
		out[id] = out[id] || owner == 1
	}
	return out, rows.Err()
}

// activityBatch reads the next entries after cursor: older ones, or newer
// ones with forward. The rows are read in full before the caller runs more
// queries: the server must not ask for a second connection while holding
// the first (make test-one-conn).
func (s *Server) activityBatch(where string, args []any, forward bool, cursor int64, n int) ([]activityRow, error) {
	a := append([]any{}, args...)
	order := `DESC`
	switch {
	case forward:
		where += ` AND id>?`
		a = append(a, cursor)
		order = `ASC`
	case cursor > 0:
		where += ` AND id<?`
		a = append(a, cursor)
	}
	a = append(a, n)
	rows, err := s.st.SystemQ("activity emails").Query(`SELECT id, volume_id, link_id, link_type, parent_id, from_parent_id, actor_user, target_user, action, detail, created
		FROM activity WHERE `+where+` ORDER BY id `+order+` LIMIT ?`, a...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []activityRow
	for rows.Next() {
		var r activityRow
		if err := rows.Scan(&r.ID, &r.VolumeID, &r.LinkID, &r.LinkType, &r.ParentID, &r.FromParentID, &r.Actor, &r.Target, &r.Act,
			&r.Detail, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// canSeeActivity reports whether a user may see an entry. The owner of a
// volume sees all of its activity, the person invited or removed sees that
// entry, and a member sees what happened to items they still reach, or, for
// an item since deleted or moved away, in a folder they reach.
func (s *Server) canSeeActivity(cache map[string]*access, userID string, volumes map[string]bool, r *activityRow) (bool, error) {
	if volumes[r.VolumeID] || r.Target == userID {
		return true, nil
	}
	a, ok := cache[r.VolumeID]
	if !ok {
		var err error
		a, err = s.volumeAccessIn(s.st.SystemQ("activity emails"), userID, r.VolumeID)
		if errors.Is(err, errNotFound) {
			a = nil
		} else if err != nil {
			return false, err
		}
		cache[r.VolumeID] = a
	}
	if a == nil {
		return false, nil
	}
	for _, id := range []string{r.LinkID, r.ParentID, r.FromParentID} {
		if id == "" {
			continue
		}
		p, err := a.perms(s.st.SystemQ("activity emails"), id)
		if err != nil {
			return false, err
		}
		if p != 0 {
			return true, nil
		}
	}
	return false, nil
}

// activityActor describes a person: display name and primary address. An
// empty user is a visitor of a public link.
func (s *Server) activityActor(cache map[string]J, userID string) (J, error) {
	if userID == "" {
		return nil, nil
	}
	if j, ok := cache[userID]; ok {
		return j, nil
	}
	var name, display string
	var email sql.NullString
	err := s.st.SystemQ("activity emails").QueryRow(`SELECT u.name, u.display_name, (SELECT email FROM addresses WHERE user_id=u.id ORDER BY ord LIMIT 1)
		FROM users u WHERE u.id=?`, userID).Scan(&name, &display, &email)
	if errors.Is(err, sql.ErrNoRows) {
		cache[userID] = J{"DisplayName": "", "Email": ""} // a deleted account
		return cache[userID], nil
	}
	if err != nil {
		return nil, err
	}
	if display == "" {
		display = name
	}
	if display == name {
		display = publicEmail(name)
	}
	cache[userID] = J{"DisplayName": display, "Email": publicEmail(email.String)}
	return cache[userID], nil
}

// listActivity serves GET /drive/v2/activity: the newest entries first, a page
// at a time. AnchorID continues after the previous page; VolumeID and LinkID
// narrow the feed to one volume or one item, and Filter to all, self (by
// you), others (by others) or one activity type. The stream settings apply
// to the whole feed, not to the history of one item.
func (s *Server) listActivity(c *ctx) (J, error) {
	q := c.r.URL.Query()
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 {
		size = activityPageSize
	}
	anchor, _ := strconv.ParseInt(q.Get("AnchorID"), 10, 64)
	filter := q.Get("Filter")
	switch filter {
	case "", "all", "self", "others", typeFileChanged, typeShared, typePublicLinks:
	default:
		return nil, errBadInput
	}
	rows, more, last, err := s.feed(feedQuery{userID: c.userID, volume: q.Get("VolumeID"), link: q.Get("LinkID"), filter: filter,
		before: anchor, size: min(size, activityMaxPageSize), stream: q.Get("LinkID") == ""})
	if err != nil {
		return nil, err
	}
	actors := map[string]J{}
	// VolumeType tells a client which API reads the item: a photos
	// volume's items are read through the photos routes, which refuse
	// any other volume.
	types := map[string]int{}
	out := []J{}
	for _, r := range rows {
		vt, ok := types[r.VolumeID]
		if !ok {
			t, err := volumeType(c.Context(), c.db(), r.VolumeID)
			if err != nil {
				return nil, err
			}
			vt = t
			types[r.VolumeID] = vt
		}
		actor, err := s.activityActor(actors, r.Actor)
		if err != nil {
			return nil, err
		}
		out = append(out, J{
			"ID": strconv.FormatInt(r.ID, 10), "Time": r.Created, "Action": r.Act, "Type": activityType(r.Act),
			"VolumeID": r.VolumeID, "VolumeType": vt, "LinkID": r.LinkID, "LinkType": r.LinkType,
			"ParentLinkID": r.ParentID, "FromParentLinkID": r.FromParentID,
			"Actor": actor, "IsSelf": r.Actor != "" && r.Actor == c.userID, "IsTarget": r.Target == c.userID,
			"Detail": r.Detail,
		})
	}
	res := J{"Activities": out, "More": more}
	if more {
		res["AnchorID"] = strconv.FormatInt(last, 10)
	}
	return res, nil
}

func (s *Server) activityRoutes() {
	s.handle("GET /drive/v2/activity", true, s.listActivity)
	s.handle("GET /drive/v2/activity/settings", true, s.getActivitySettings)
	s.handle("PUT /drive/v2/activity/settings", true, s.updateActivitySettings)
}
