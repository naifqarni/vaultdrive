package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Public links of a calendar ("Share with anyone" in the calendar's
// settings; packages/calendar/sharing/shareUrl in WebClients) and the ICS
// feed each one serves (docs/calendar.md, "Public links").
//
// The client makes the link's secrets and keeps them out of the server's
// reach except in the feed's URL:
//
//   - a cache key (16 random bytes, base64url) that names the link; the
//     server keeps a salted SHA-256 of it and the key encrypted to the
//     calendar key, which the owner's app decrypts to show the link again;
//   - for a full link, a passphrase key (32 random bytes): the calendar
//     passphrase XORed with it is stored (EncryptedPassphrase), and the key
//     travels in the URL (PassphraseKey).
//
// A feed request recovers the passphrase from the two, unlocks the calendar
// keys with it, and decrypts the events it serves; nothing of it is kept.
// A busy-times link (ACCESS_LEVEL.LIMITED) has no passphrase: its feed
// serves the events' cleartext times only, as "Busy".

const (
	calLinkLimited = 0
	calLinkFull    = 1

	// maxCalendarLinks is MAX_LINKS_PER_CALENDAR.
	maxCalendarLinks = 5
	// maxFeedEvents bounds one feed.
	maxFeedEvents = 20000
)

var (
	errCalendarLinkLimit = errf(http.StatusUnprocessableEntity, codeNotAllowed, "You can create up to 5 links per calendar")
	errCalendarLink      = errf(http.StatusUnprocessableEntity, codeNotExists, "This link does not exist")
)

func (s *Server) calendarLinkRoutes() {
	s.handle("GET /calendar/v1/{calendarID}/urls", true, s.listCalendarLinks)
	s.handle("POST /calendar/v1/{calendarID}/urls", true, s.createCalendarLink)
	s.handle("PUT /calendar/v1/{calendarID}/urls/{urlID}", true, s.updateCalendarLink)
	s.handle("DELETE /calendar/v1/{calendarID}/urls/{urlID}", true, s.deleteCalendarLink)
}

func init() {
	calendarModelEventObjects[calModelURL] = struct {
		Field string
		JSON  func(q querier, m *calMember, objectID string) (J, error)
	}{"CalendarURL", func(q querier, m *calMember, id string) (J, error) {
		if m.Permissions&calPermAdmin == 0 {
			return nil, errNotFound
		}
		u, err := calendarLinkByID(q, m.CalendarID, id)
		if err != nil {
			return nil, err
		}
		return J{"CalendarUrl": u.json()}, nil
	}}
	calendarDeleteHooks = append(calendarDeleteHooks, func(cx context.Context, q dbQuerier, calendarID string) error {
		_, err := q.Exec(`DELETE FROM calendar_urls WHERE calendar_id=?`, calendarID)
		return err
	})
}

type calLink struct {
	ID, CalendarID                          string
	AccessLevel                             int
	Salt, Hash, EncCacheKey                 string
	EncPassphrase, PassphraseID, EncPurpose sql.NullString
	CreateTime                              int64
}

const calLinkCols = `id, calendar_id, access_level, cache_key_salt, cache_key_hash, encrypted_cache_key,
	encrypted_passphrase, passphrase_id, encrypted_purpose, create_time`

func scanCalLink(row interface{ Scan(...any) error }) (*calLink, error) {
	var u calLink
	if err := row.Scan(&u.ID, &u.CalendarID, &u.AccessLevel, &u.Salt, &u.Hash, &u.EncCacheKey,
		&u.EncPassphrase, &u.PassphraseID, &u.EncPurpose, &u.CreateTime); err != nil {
		return nil, err
	}
	return &u, nil
}

func nullJSON(v sql.NullString) any {
	if !v.Valid {
		return nil
	}
	return v.String
}

func (u *calLink) json() J {
	return J{
		"CalendarUrlID":       u.ID,
		"CalendarID":          u.CalendarID,
		"PassphraseID":        nullJSON(u.PassphraseID),
		"AccessLevel":         u.AccessLevel,
		"EncryptedPurpose":    nullJSON(u.EncPurpose),
		"EncryptedCacheKey":   u.EncCacheKey,
		"EncryptedPassphrase": nullJSON(u.EncPassphrase),
		"CreateTime":          u.CreateTime,
	}
}

func calendarLinkByID(q querier, calendarID, id string) (*calLink, error) {
	u, err := scanCalLink(q.QueryRow(`SELECT `+calLinkCols+` FROM calendar_urls WHERE id=? AND calendar_id=?`, id, calendarID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errCalendarLink
	}
	return u, err
}

// calendarLinkOwner checks that the caller administers a personal calendar,
// the only kind that has links.
func (c *ctx) calendarLinkOwner(q dbQuerier, calID string) (*calMember, error) {
	m, err := c.calendarMember(q, calID, calPermAdmin)
	if err != nil {
		return nil, err
	}
	var typ int
	if err := q.QueryRow(`SELECT type FROM calendars WHERE id=?`, calID).Scan(&typ); err != nil {
		return nil, err
	}
	if typ != 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only personal calendars can be shared with a link")
	}
	return m, nil
}

func (s *Server) listCalendarLinks(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, calPermAdmin); err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT `+calLinkCols+` FROM calendar_urls WHERE calendar_id=? ORDER BY create_time, id`, calID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		u, err := scanCalLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u.json())
	}
	return J{"CalendarUrls": out}, rows.Err()
}

type calendarLinkRequest struct {
	AccessLevel         *int
	CacheKeySalt        string
	CacheKeyHash        string
	EncryptedPassphrase *string
	EncryptedPurpose    *string
	EncryptedCacheKey   string
	PassphraseID        *string
}

func validArmoredMessage(s string) bool {
	_, err := crypto.NewPGPMessageFromArmored(s)
	return err == nil
}

func (s *Server) createCalendarLink(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	var req calendarLinkRequest
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.AccessLevel == nil || (*req.AccessLevel != calLinkLimited && *req.AccessLevel != calLinkFull) {
		return nil, errBadInput
	}
	if salt, err := base64.StdEncoding.DecodeString(req.CacheKeySalt); err != nil || len(salt) < 8 {
		return nil, errBadInput
	}
	if h, err := base64.StdEncoding.DecodeString(req.CacheKeyHash); err != nil || len(h) != sha256.Size {
		return nil, errBadInput
	}
	if !validArmoredMessage(req.EncryptedCacheKey) {
		return nil, errBadInput
	}
	purpose := sql.NullString{}
	if req.EncryptedPurpose != nil && *req.EncryptedPurpose != "" {
		if !validArmoredMessage(*req.EncryptedPurpose) {
			return nil, errBadInput
		}
		purpose = sql.NullString{String: *req.EncryptedPurpose, Valid: true}
	}
	encPass, passID := sql.NullString{}, sql.NullString{}
	if *req.AccessLevel == calLinkFull {
		if req.EncryptedPassphrase == nil || req.PassphraseID == nil || *req.PassphraseID == "" {
			return nil, errBadInput
		}
		if b, err := base64.StdEncoding.DecodeString(*req.EncryptedPassphrase); err != nil || len(b) == 0 || len(b) > 256 {
			return nil, errBadInput
		}
		encPass = sql.NullString{String: *req.EncryptedPassphrase, Valid: true}
		passID = sql.NullString{String: *req.PassphraseID, Valid: true}
	}
	var out *calLink
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		if _, err := c.calendarLinkOwner(tx, calID); err != nil {
			return err
		}
		// The organization's public link policy, as for Drive's links.
		if on, err := publicLinksAllowed(tx, c.tenantID); err != nil {
			return err
		} else if !on {
			return refuse(c.tenantID, "calendar.public_link_refused", "calendarID="+calID, errPublicLinksOff)
		}
		if passID.Valid {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_passphrases WHERE id=? AND calendar_id=? AND flags & 1 = 1`,
				passID.String, calID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return errf(http.StatusUnprocessableEntity, codeNotExists, "The calendar passphrase is not current")
			}
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_urls WHERE calendar_id=?`, calID).Scan(&n); err != nil {
			return err
		}
		if n >= maxCalendarLinks {
			return errCalendarLinkLimit
		}
		id, now := store.NewID(), store.Now()
		if _, err := tx.Exec(`INSERT INTO calendar_urls(id,calendar_id,access_level,cache_key_salt,cache_key_hash,encrypted_cache_key,
			encrypted_passphrase,passphrase_id,encrypted_purpose,create_time) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			id, calID, *req.AccessLevel, req.CacheKeySalt, req.CacheKeyHash, req.EncryptedCacheKey, encPass, passID, purpose, now); err != nil {
			return err
		}
		if err := addCalendarModelEvent(c.Context(), tx, calID, calModelURL, id, calActionCreate, ""); err != nil {
			return err
		}
		var err error
		out, err = calendarLinkByID(tx, calID, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"CalendarUrl": out.json()}, nil
}

func (s *Server) updateCalendarLink(c *ctx) (J, error) {
	calID, urlID := c.r.PathValue("calendarID"), c.r.PathValue("urlID")
	var req struct{ EncryptedPurpose *string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	purpose := sql.NullString{}
	if req.EncryptedPurpose != nil && *req.EncryptedPurpose != "" {
		if !validArmoredMessage(*req.EncryptedPurpose) {
			return nil, errBadInput
		}
		purpose = sql.NullString{String: *req.EncryptedPurpose, Valid: true}
	}
	var out *calLink
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
			return err
		}
		if _, err := calendarLinkByID(tx, calID, urlID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE calendar_urls SET encrypted_purpose=? WHERE id=? AND calendar_id=?`, purpose, urlID, calID); err != nil {
			return err
		}
		if err := addCalendarModelEvent(c.Context(), tx, calID, calModelURL, urlID, calActionUpdate, ""); err != nil {
			return err
		}
		var err error
		out, err = calendarLinkByID(tx, calID, urlID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"CalendarUrl": out.json()}, nil
}

func (s *Server) deleteCalendarLink(c *ctx) (J, error) {
	calID, urlID := c.r.PathValue("calendarID"), c.r.PathValue("urlID")
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
			return err
		}
		if _, err := calendarLinkByID(tx, calID, urlID); err != nil {
			return err
		}
		return removeCalendarURL(tx, calID, urlID)
	})
	return nil, err
}

// removeCalendarURL deletes a calendar's public link and tells the
// calendar's members' apps it is gone.
func removeCalendarURL(tx *sql.Tx, calID, urlID string) error {
	if _, err := tx.Exec(`DELETE FROM calendar_urls WHERE id=? AND calendar_id=?`, urlID, calID); err != nil {
		return err
	}
	return addCalendarModelEvent(context.TODO(), tx, calID, calModelURL, urlID, calActionDelete, "")
}

// ---- The feed ----

// reCalendarFeed is the path of a link's feed, as buildLink makes it:
// /calendar/v1/url/{urlID}/calendar.ics. Go's router cannot register it
// next to /calendar/v1/{calendarID}/events/{eventID} and its siblings (a
// path such as url/events/calendar.ics would match both), so serve() routes
// it before the router.
var reCalendarFeed = regexp.MustCompile(`^/calendar/v1/url/([^/]+)/calendar\.ics$`)

// decodeURLKey reads a key from the feed's query: base64url as the client
// writes it, with or without padding; standard base64 is accepted too.
func decodeURLKey(v string) ([]byte, error) {
	v = strings.TrimRight(strings.TrimSpace(v), "=")
	if b, err := base64.RawURLEncoding.DecodeString(v); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(v)
}

// calendarFeed serves a public link's ICS feed. Any wrong part of the URL
// answers "not found", without saying which.
func (s *Server) calendarFeed(w http.ResponseWriter, r *http.Request, urlID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.allowAnon(r); err != nil {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	notFound := func() { http.Error(w, "calendar not found", http.StatusNotFound) }
	ics, err := s.calendarFeedICS(r, urlID)
	if errors.Is(err, errCalendarLink) {
		notFound()
		return
	}
	if err != nil {
		s.log.Error("calendar feed", "request_id", requestID(r), "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `inline; filename="calendar.ics"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-Robots-Tag", "noindex")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(ics)
	}
}

func (s *Server) calendarFeedICS(r *http.Request, urlID string) ([]byte, error) {
	q := r.URL.Query()
	db := s.st.SystemQ("public calendar link: the feed of its calendar")
	var calID string
	if err := db.QueryRowContext(r.Context(), `SELECT calendar_id FROM calendar_urls WHERE id=?`, urlID).Scan(&calID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errCalendarLink
		}
		return nil, err
	}
	u, err := calendarLinkByID(db, calID, urlID)
	if err != nil {
		return nil, err
	}
	// A suspended or closed owner's links, and those of an organization
	// that no longer allows public links, are closed, as Drive's are
	// (activeURLIn).
	var off bool
	var tenant string
	if err := db.QueryRowContext(r.Context(), `SELECT `+linkHolderOff("u")+`, `+linkPolicyTenant("u", "u.tenant_id")+`
		FROM calendars c JOIN users u ON u.id=c.owner_user_id WHERE c.id=?`,
		calID).Scan(&off, &tenant); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errCalendarLink
		}
		return nil, err
	}
	if off {
		return nil, errCalendarLink
	}
	if on, err := publicLinksAllowed(db, tenant); err != nil {
		return nil, err
	} else if !on {
		return nil, errCalendarLink
	}
	cacheKey := q.Get("CacheKey")
	sum := sha256.Sum256([]byte(u.Salt + cacheKey))
	want, _ := base64.StdEncoding.DecodeString(u.Hash)
	if cacheKey == "" || subtle.ConstantTimeCompare(sum[:], want) != 1 {
		return nil, errCalendarLink
	}
	var keys *crypto.KeyRing
	if u.AccessLevel == calLinkFull {
		keys, err = linkKeyRing(db, u, q.Get("PassphraseKey"))
		if err != nil {
			return nil, err
		}
		defer keys.ClearPrivateParams()
	}
	var name string
	if err := db.QueryRow(`SELECT m.name FROM calendar_members m JOIN calendars c ON c.id=m.calendar_id
		WHERE m.calendar_id=? AND m.user_id=c.owner_user_id ORDER BY m.permissions DESC LIMIT 1`, calID).Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	events, err := queryCalEvents(db, `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND is_personal_single_edit=0
		ORDER BY start_time, id LIMIT ?`, calID, maxFeedEvents)
	if err != nil {
		return nil, err
	}
	return buildFeed(name, events, keys, time.Now()), nil
}

// linkKeyRing recovers the calendar passphrase of a full link from the
// PassphraseKey of its URL and unlocks the calendar keys of that passphrase.
func linkKeyRing(q querier, u *calLink, passphraseKey string) (*crypto.KeyRing, error) {
	key, err := decodeURLKey(passphraseKey)
	if err != nil || !u.EncPassphrase.Valid || !u.PassphraseID.Valid {
		return nil, errCalendarLink
	}
	enc, err := base64.StdEncoding.DecodeString(u.EncPassphrase.String)
	if err != nil || len(enc) != len(key) {
		return nil, errCalendarLink
	}
	raw := make([]byte, len(enc))
	for i := range enc {
		raw[i] = enc[i] ^ key[i]
	}
	passphrase := []byte(base64.StdEncoding.EncodeToString(raw))
	rows, err := q.Query(`SELECT private_key FROM calendar_keys WHERE calendar_id=? AND passphrase_id=? ORDER BY flags DESC, created`,
		u.CalendarID, u.PassphraseID.String)
	if err != nil {
		return nil, err
	}
	var armored []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return nil, err
		}
		armored = append(armored, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ring, err := crypto.NewKeyRing(nil)
	if err != nil {
		return nil, err
	}
	for _, a := range armored {
		k, err := crypto.NewKeyFromArmored(a)
		if err != nil {
			continue
		}
		unlocked, err := k.Unlock(passphrase)
		if err != nil {
			continue
		}
		if err := ring.AddKey(unlocked); err != nil {
			return nil, err
		}
	}
	if ring.CountEntities() == 0 {
		return nil, errCalendarLink // a wrong key, or the passphrase was reset
	}
	return ring, nil
}

// busyProps are the properties a busy-times feed keeps: when, and how
// often.
var busyProps = map[string]bool{
	"UID": true, "DTSTAMP": true, "DTSTART": true, "DTEND": true, "DURATION": true, "RRULE": true,
	"RDATE": true, "EXDATE": true, "RECURRENCE-ID": true, "SEQUENCE": true, "STATUS": true, "TRANSP": true,
}

// reProtonParam is a Proton-only parameter of a property (X-PM-TOKEN of an
// ATTENDEE), left out of feeds.
var reProtonParam = regexp.MustCompile(`;X-PM-[A-Z0-9-]+=("[^"]*"|[^;:]*)`)

// buildFeed writes the VCALENDAR of a feed. keys is nil for a busy-times
// link: only the cleartext cards are read, and each event is "Busy". A full
// feed has every detail the calendar key opens, participants included, as
// the link's dialog says.
func buildFeed(name string, events []*calEvent, keys *crypto.KeyRing, now time.Time) []byte {
	var b strings.Builder
	line := func(s string) { writeFolded(&b, s) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//vaultdrive//Calendar feed//EN")
	line("CALSCALE:GREGORIAN")
	line("METHOD:PUBLISH")
	if name != "" && keys != nil {
		line("X-WR-CALNAME:" + icsEscape(name))
	}
	tzids := map[string]bool{}
	var body strings.Builder
	for _, e := range events {
		props := feedEventProps(e, keys)
		if len(props) == 0 {
			continue
		}
		writeFolded(&body, "BEGIN:VEVENT")
		for _, p := range props {
			writeFolded(&body, p)
		}
		writeFolded(&body, "END:VEVENT")
		if e.FullDay == 0 {
			for _, tz := range []string{e.StartTimezone, e.EndTimezone} {
				if tz != "" && tz != "UTC" {
					tzids[tz] = true
				}
			}
		}
	}
	zones := make([]string, 0, len(tzids))
	for tz := range tzids {
		zones = append(zones, tz)
	}
	sort.Strings(zones)
	for _, tz := range zones {
		if v, ok := vtimezone(tz, now); ok {
			b.WriteString(v)
		}
	}
	b.WriteString(body.String())
	line("END:VCALENDAR")
	return []byte(b.String())
}

// feedEventProps merges an event's cards into one VEVENT's property lines.
func feedEventProps(e *calEvent, keys *crypto.KeyRing) []string {
	var sharedSK, calSK *crypto.SessionKey
	if keys != nil {
		sharedSK = sessionKeyFrom(keys, e.SharedKeyPacket)
		calSK = sessionKeyFrom(keys, e.CalendarKeyPacket)
		if calSK == nil {
			calSK = sharedSK
		}
	}
	seen := map[string]bool{}
	var out []string
	add := func(data string) {
		for _, p := range veventProps(data) {
			name := propName(p)
			if strings.HasPrefix(name, "X-PM-") {
				continue
			}
			if keys == nil && !busyProps[name] {
				continue
			}
			if (name == "UID" || name == "DTSTAMP") && seen[name] {
				continue
			}
			seen[name] = true
			if i := strings.IndexByte(p, ':'); i > 0 && strings.Contains(p[:i], ";X-PM-") {
				p = reProtonParam.ReplaceAllString(p[:i], "") + p[i:]
			}
			out = append(out, p)
		}
	}
	read := func(cards string, sk *crypto.SessionKey) {
		for _, cd := range storedCards(cards) {
			switch cd.Type {
			case calCardClear, calCardSigned:
				add(cd.Data)
			case calCardEncrypted, calCardEncSigned:
				if sk == nil {
					continue
				}
				data, err := base64.StdEncoding.DecodeString(cd.Data)
				if err != nil {
					continue
				}
				plain, err := sk.Decrypt(data)
				if err != nil {
					continue
				}
				add(string(plain.GetBinary()))
			}
		}
	}
	read(e.SharedCards, sharedSK)
	read(e.CalendarCards, calSK)
	if keys != nil {
		read(e.AttendeesCards, sharedSK)
	}
	if !seen["DTSTART"] {
		return nil
	}
	if !seen["UID"] {
		out = append([]string{"UID:" + icsEscape(e.UID)}, out...)
	}
	if !seen["DTSTAMP"] {
		out = append(out, "DTSTAMP:"+time.Unix(e.ModifyTime, 0).UTC().Format("20060102T150405Z"))
	}
	if keys == nil {
		out = append(out, "SUMMARY:Busy")
	}
	return out
}

func sessionKeyFrom(keys *crypto.KeyRing, packet sql.NullString) *crypto.SessionKey {
	if !packet.Valid || packet.String == "" {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(packet.String)
	if err != nil {
		return nil
	}
	sk, err := keys.DecryptSessionKey(raw)
	if err != nil {
		return nil
	}
	return sk
}

// unfoldICS joins folded lines (RFC 5545, 3.1) and splits the text into
// content lines.
func unfoldICS(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n ", "")
	text = strings.ReplaceAll(text, "\n\t", "")
	// A bare CR inside a value would end the line early in a reader.
	text = strings.ReplaceAll(text, "\r", "")
	return strings.Split(text, "\n")
}

// veventProps returns the property lines of the first VEVENT of an
// iCalendar text, without those of its nested components (VALARM).
func veventProps(text string) []string {
	var out []string
	depth := 0
	for _, l := range unfoldICS(text) {
		if l == "" {
			continue
		}
		upper := strings.ToUpper(l)
		switch {
		case upper == "BEGIN:VEVENT" && depth == 0:
			depth = 1
			continue
		case strings.HasPrefix(upper, "BEGIN:") && depth > 0:
			depth++
			continue
		case strings.HasPrefix(upper, "END:") && depth > 0:
			depth--
			if depth == 0 {
				return out
			}
			continue
		}
		if depth == 1 {
			out = append(out, l)
		}
	}
	return out
}

func propName(line string) string {
	end := strings.IndexAny(line, ";:")
	if end < 0 {
		end = len(line)
	}
	return strings.ToUpper(line[:end])
}

func icsEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`).Replace(s)
}

// writeFolded writes a content line, folded at 75 octets without splitting
// a UTF-8 character.
func writeFolded(b *strings.Builder, line string) {
	const maxOctets = 75
	first := true
	for len(line) > 0 {
		limit := maxOctets
		if !first {
			limit = maxOctets - 1
			b.WriteByte(' ')
		}
		if len(line) <= limit {
			b.WriteString(line)
			break
		}
		cut := limit
		for cut > 0 && line[cut]&0xC0 == 0x80 {
			cut--
		}
		b.WriteString(line[:cut])
		b.WriteString("\r\n")
		line = line[cut:]
		first = false
	}
	b.WriteString("\r\n")
}
