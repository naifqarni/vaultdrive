package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Calendars, their keys and passphrases, and the owner's member. See
// calendar.go for how the Calendar routes are split.

func (s *Server) calendarCoreRoutes() {
	s.handle("GET /calendar/v1", true, s.listCalendars)
	s.handle("POST /calendar/v1", true, s.createCalendar)
	s.handle("GET /calendar/v1/{calendarID}", true, s.getCalendar)
	s.handle("DELETE /calendar/v1/{calendarID}", true, s.deleteCalendar)
	s.handle("POST /calendar/v1/{calendarID}/keys", true, s.setupCalendar)
	s.handle("GET /calendar/v1/user-settings", true, s.getCalendarUserSettings)
	s.handle("PUT /calendar/v1/user-settings", true, s.updateCalendarUserSettings)
	s.handle("GET /calendar/v2/{calendarID}/bootstrap", true, s.calendarBootstrap)
	s.handle("GET /calendar/v1/{calendarID}/keys/all", true, s.getCalendarKeys)
	s.handle("GET /calendar/v1/{calendarID}/passphrases", true, s.getCalendarPassphrases)
	s.handle("PUT /calendar/v1/{calendarID}/keys/{keyID}", true, s.reactivateCalendarKey)
	s.handle("POST /calendar/v1/keys/reset", true, s.resetCalendarKeys)
	s.handle("PUT /calendar/v1/{calendarID}/settings", true, s.updateCalendarSettings)
	// The caller's own member here; calendar_collab.go extends the route to
	// other members (Permissions, PassphraseKeyPacket) through
	// calendarUpdateOtherMember.
	s.handle("PUT /calendar/v1/{calendarID}/members/{memberID}", true, s.updateCalendarMember)
	s.handle("GET /calendar/v1/timezones", true, s.getCalendarTimezones)
	s.handle("GET /calendar/v1/vtimezones", true, s.getVtimezones)
	s.calendarBookingRoutes()
}

// calendarJSON is a calendar with the caller's own members
// (CalendarWithOwnMembers).
func (s *Server) calendarJSON(q querier, userID, calendarID string) (J, error) {
	var typ int
	var ownerEmail string
	err := q.QueryRow(`SELECT c.type, COALESCE((SELECT m.email FROM calendar_members m
		WHERE m.calendar_id=c.id AND m.permissions & ? <> 0 ORDER BY m.created LIMIT 1), '')
		FROM calendars c WHERE c.id=?`, calPermSuperOwner, calendarID).Scan(&typ, &ownerEmail)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	members, err := calendarMembers(q, calendarID)
	if err != nil {
		return nil, err
	}
	own := []J{}
	for _, m := range members {
		if m.UserID == userID {
			own = append(own, calendarMemberJSON(m))
		}
	}
	if len(own) == 0 {
		return nil, errNotFound
	}
	return J{"ID": calendarID, "Type": typ, "Owner": J{"Email": ownerEmail}, "Members": own}, nil
}

// listCalendars lists the calendars the user has a member in, oldest first
// (OrderBy 0, the only order the client asks for). With ReturnFlags=0, as
// the Calendar app asks to start faster, members come without their Flags:
// the app reads them from each calendar's bootstrap, and takes a calendar
// without flags for an active one until then.
func (s *Server) listCalendars(c *ctx) (J, error) {
	withFlags := c.r.URL.Query().Get("ReturnFlags") != "0"
	rows, err := c.db().QueryContext(c.Context(), `SELECT DISTINCT m.calendar_id, c.created FROM calendar_members m
		JOIN calendars c ON c.id=m.calendar_id WHERE m.user_id=? ORDER BY c.created, m.calendar_id`, c.userID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		var created int64
		if err := rows.Scan(&id, &created); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		cal, err := s.calendarJSON(c.db(), c.userID, id)
		if err != nil {
			return nil, err
		}
		if !withFlags {
			for _, m := range cal["Members"].([]J) {
				delete(m, "Flags")
			}
		}
		out = append(out, cal)
	}
	return J{"Calendars": out}, nil
}

func (s *Server) getCalendar(c *ctx) (J, error) {
	cal, err := s.calendarJSON(c.db(), c.userID, c.r.PathValue("calendarID"))
	if err != nil {
		return nil, err
	}
	return J{"Calendar": cal}, nil
}

// userAddressEmail returns the email of one of the user's addresses.
func userAddressEmail(q querier, userID, addressID string) (string, error) {
	var email string
	err := q.QueryRow(`SELECT email FROM addresses WHERE id=? AND user_id=?`, addressID, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errf(422, codeInvalidValue, "Address not found")
	}
	return email, err
}

// createCalendar makes a personal calendar with the caller as its owner
// (CalendarCreateArguments). It has no key until the client sets it up
// (POST keys), so the member starts with INCOMPLETE_SETUP.
func (s *Server) createCalendar(c *ctx) (J, error) {
	var req struct {
		Name, Description, Color, AddressID string
		Display                             *int
		URL                                 string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	// MAX_CHARS_API counts characters: the app's truncated names end in "…".
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 100 || utf8.RuneCountInString(req.Description) > 255 || req.AddressID == "" {
		return nil, errBadInput
	}
	// The colour and display are checked as on update (updateOwnCalendarMember):
	// the colour reaches every member's apps and styles.
	if (req.Color != "" && !calendarColor.MatchString(req.Color)) || (req.Display != nil && *req.Display != 0 && *req.Display != 1) {
		return nil, errBadInput
	}
	calType, feedURL := 0, ""
	if req.URL != "" {
		// A calendar subscribed by URL (calendar_subscriptions.go).
		u, err := normalizeSubscriptionURL(req.URL)
		if err != nil {
			return nil, err
		}
		calType, feedURL = calTypeSubscription, u
	}
	display := 1
	if req.Display != nil {
		display = *req.Display
	}
	calID, memberID, now := store.NewID(), store.NewID(), store.Now()
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		email, err := userAddressEmail(tx, c.userID, req.AddressID)
		if err != nil {
			return err
		}
		var owned int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM calendars WHERE owner_user_id=?`, c.userID).Scan(&owned); err != nil {
			return err
		}
		if owned >= maxCalendarsPerUser {
			return errf(422, codeNotAllowed, "You have reached the maximum number of calendars")
		}
		var priority int
		if err := tx.QueryRow(`SELECT COALESCE(MAX(priority),0)+1 FROM calendar_members WHERE user_id=?`, c.userID).Scan(&priority); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO calendars(id,owner_user_id,type,created) VALUES(?,?,?,?)`, calID, c.userID, calType, now); err != nil {
			return err
		}
		if feedURL != "" {
			if err := addCalendarSubscription(tx, calID, feedURL, now); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,name,description,color,display,priority,flags,created)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, memberID, calID, c.userID, req.AddressID, email, calPermOwns,
			req.Name, req.Description, req.Color, display, priority, calFlagIncompleteSetup, now); err != nil {
			return err
		}
		if err := insertCalendarSettings(tx, store.NewID(), memberID, calID); err != nil {
			return err
		}
		if err := addCalendarUserEvent(tx, c.userID, userEventCalendar, calActionCreate, calID); err != nil {
			return err
		}
		if err := ensureDefaultCalendar(tx, c.userID); err != nil {
			return err
		}
		out, err = s.calendarJSON(tx, c.userID, calID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"Calendar": out}, nil
}

// deleteCalendar removes a calendar the caller owns, with everything in it.
func (s *Server) deleteCalendar(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermSuperOwner); err != nil {
			return err
		}
		// Every member's apps drop the calendar.
		if err := notifyCalendarUsers(tx, calID, userEventCalendar, calActionDelete, calID); err != nil {
			return err
		}
		if err := deleteCalendarRows(tx, calID); err != nil {
			return err
		}
		return ensureDefaultCalendar(tx, c.userID)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// deleteCalendarRows deletes a calendar and the rows that name it. Tables
// that other files add (calendar_collab.go) are emptied there, through
// calendarDeleteHooks.
func deleteCalendarRows(q querier, calID string) error {
	for _, h := range calendarDeleteHooks {
		if err := h(q, calID); err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		`DELETE FROM calendar_model_events WHERE calendar_id=?`,
		`DELETE FROM calendar_events WHERE calendar_id=?`,
		`DELETE FROM calendar_settings WHERE calendar_id=?`,
		`DELETE FROM calendar_member_passphrases WHERE passphrase_id IN (SELECT id FROM calendar_passphrases WHERE calendar_id=?)`,
		`DELETE FROM calendar_keys WHERE calendar_id=?`,
		`DELETE FROM calendar_passphrases WHERE calendar_id=?`,
		`DELETE FROM calendar_members WHERE calendar_id=?`,
		`DELETE FROM calendars WHERE id=?`,
	} {
		if _, err := q.Exec(stmt, calID); err != nil {
			return err
		}
	}
	return nil
}

// maxCalendarsPerUser is how many calendars one account may own, as on
// Proton's paid plans.
const maxCalendarsPerUser = 25

// calendarDeleteHooks run first when a calendar is deleted, to delete rows
// of tables this file does not know.
var calendarDeleteHooks []func(q querier, calendarID string) error

// armoredSplit joins a key packet and a data packet (base64, as the client
// sends a calendar passphrase) into an armored PGP message.
func armoredSplit(keyPacketB64, dataPacketB64 string) (string, error) {
	kp, err1 := base64.StdEncoding.DecodeString(keyPacketB64)
	dp, err2 := base64.StdEncoding.DecodeString(dataPacketB64)
	if err1 != nil || err2 != nil || len(kp) == 0 || len(dp) == 0 {
		return "", errBadInput
	}
	armored, err := crypto.NewPGPSplitMessage(kp, dp).GetPGPMessage().GetArmored()
	if err != nil {
		return "", errBadInput
	}
	return armored, nil
}

// setupCalendar stores a calendar's first key and passphrase
// (CalendarSetupData): the private key locked with the passphrase, and the
// passphrase encrypted to the owner's address key, split into its key and
// data packets, with the owner's signature.
func (s *Server) setupCalendar(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	var req calendarSetupInput
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := req.check(); err != nil {
		return nil, err
	}
	armored := req.armored
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		m, err := c.calendarMember(tx, calID, calPermSuperOwner)
		if err != nil {
			return err
		}
		if req.AddressID != "" && req.AddressID != m.AddressID {
			return errf(422, codeInvalidValue, "Address is not the owner's")
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_keys WHERE calendar_id=?`, calID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(422, codeAlreadyExists, "Calendar is already set up")
		}
		passID, keyID, now := store.NewID(), store.NewID(), store.Now()
		if _, err := tx.Exec(`INSERT INTO calendar_passphrases(id,calendar_id,flags,created) VALUES(?,?,?,?)`, passID, calID, calFlagActive, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO calendar_member_passphrases(passphrase_id,member_id,passphrase,signature) VALUES(?,?,?,?)`,
			passID, m.ID, armored, req.Signature); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO calendar_keys(id,calendar_id,passphrase_id,private_key,flags,created) VALUES(?,?,?,?,?,?)`,
			keyID, calID, passID, req.PrivateKey, calKeyActive|calKeyPrimary, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE calendar_members SET flags=? WHERE calendar_id=?`, calFlagActive, calID); err != nil {
			return err
		}
		if err := addCalendarModelEvent(tx, calID, calModelKey, keyID, calActionCreate, ""); err != nil {
			return err
		}
		if err := addCalendarUserEvent(tx, c.userID, userEventCalendarMember, calActionUpdate, m.ID); err != nil {
			return err
		}
		// Invitations that waited for the account's first calendar
		// (calendar_held_invites.go).
		if err := s.deliverHeldInvites(c, tx); err != nil {
			return err
		}
		out = J{
			"Key": J{"ID": keyID, "CalendarID": calID, "PrivateKey": req.PrivateKey, "PassphraseID": passID, "Flags": calKeyActive | calKeyPrimary},
			"Passphrase": J{"ID": passID, "CalendarID": calID, "Flags": calFlagActive, "MemberPassphrases": []J{
				{"MemberID": m.ID, "Passphrase": armored, "Signature": req.Signature},
			}, "Invitations": []J{}},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.kickCalendarSubscription(calID)
	return out, nil
}

// calendarUserSettingsDefaults are the Calendar settings of an account that
// never changed them (CalendarUserSettings). Week numbers are off by default (Proton's are on).
func calendarUserSettingsDefaults() J {
	return J{
		"DefaultCalendarID": nil, "WeekLength": 7, "DisplayWeekNumber": 0, "AutoDetectPrimaryTimezone": 1,
		"PrimaryTimezone": "UTC", "DisplaySecondaryTimezone": 0, "SecondaryTimezone": nil, "ViewPreference": 1,
		"InviteLocale": nil, "AutoImportInvite": 0,
		"AutoAddConferenceLink": J{"Provider": nil, "DisplayNotification": 0},
		// DisplayHijri is vaultdrive's own: 1 shows the Hijri (Umm al-Qura) date beside each day
		// in the web Calendar (web/ledger/calendar/VdHijri.tsx). Proton's clients ignore it.
		"DisplayHijri": 0,
	}
}

// calendarUserSettingsJSON is the account's Calendar settings: the stored
// changes over the defaults.
func calendarUserSettingsJSON(q querier, userID string) (J, error) {
	var raw sql.NullString
	err := q.QueryRow(`SELECT settings FROM calendar_user_settings WHERE user_id=?`, userID).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return mergeCalendarUserSettings(raw), nil
}

// mergeCalendarUserSettings puts the stored changes (a settings column,
// NULL for none) over the defaults.
func mergeCalendarUserSettings(raw sql.NullString) J {
	out := calendarUserSettingsDefaults()
	var saved J
	if raw.Valid && json.Unmarshal([]byte(raw.String), &saved) == nil {
		for k, v := range saved {
			out[k] = v
		}
	}
	return out
}

func (s *Server) getCalendarUserSettings(c *ctx) (J, error) {
	out, err := calendarUserSettingsJSON(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	return J{"CalendarUserSettings": out}, nil
}

// updateCalendarUserSettings changes some of the account's Calendar
// settings. Only the known fields are kept; DefaultCalendarID must name a
// calendar the user has.
func (s *Server) updateCalendarUserSettings(c *ctx) (J, error) {
	var req J
	if err := c.body(&req); err != nil {
		return nil, err
	}
	known := calendarUserSettingsDefaults()
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		cur, err := calendarUserSettingsJSON(tx, c.userID)
		if err != nil {
			return err
		}
		for k, v := range req {
			if _, ok := known[k]; !ok {
				continue
			}
			if k == "DefaultCalendarID" && v != nil {
				id, _ := v.(string)
				if _, err := c.calendarMember(tx, id, 0); err != nil {
					return errf(422, codeInvalidValue, "Calendar not found")
				}
			}
			if k == "DisplayHijri" && v != 0.0 && v != 1.0 {
				return errf(422, codeInvalidValue, "DisplayHijri must be 0 or 1")
			}
			if k == "AutoAddConferenceLink" {
				// The client sends the provider alone and reads an object.
				if _, isObj := v.(map[string]any); !isObj {
					v = J{"Provider": v, "DisplayNotification": 0}
				}
			}
			cur[k] = v
		}
		b, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM calendar_user_settings WHERE user_id=?`, c.userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO calendar_user_settings(user_id,settings) VALUES(?,?)`, c.userID, string(b)); err != nil {
			return err
		}
		out = cur
		return addCalendarUserEvent(tx, c.userID, userEventCalendarUserSettings, calActionUpdate, c.userID)
	})
	if err != nil {
		return nil, err
	}
	return J{"CalendarUserSettings": out}, nil
}

// deleteUserCalendars removes, for an account being deleted, the calendars
// it owns and its members of other people's calendars.
func deleteUserCalendars(q querier, userID string) error {
	rows, err := q.Query(`SELECT id FROM calendars WHERE owner_user_id=?`, userID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := notifyCalendarUsers(q, id, userEventCalendar, calActionDelete, id); err != nil {
			return err
		}
		if err := deleteCalendarRows(q, id); err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		`DELETE FROM calendar_member_passphrases WHERE member_id IN (SELECT id FROM calendar_members WHERE user_id=?)`,
		`DELETE FROM calendar_settings WHERE member_id IN (SELECT id FROM calendar_members WHERE user_id=?)`,
	} {
		if _, err := q.Exec(stmt, userID); err != nil {
			return err
		}
	}
	return nil
}

// ownCalendarMembers are the caller's members of a calendar, the one with
// the most rights first: the client reads the flags of the first.
func ownCalendarMembers(q querier, userID, calendarID string) ([]*calMember, error) {
	all, err := calendarMembers(q, calendarID)
	if err != nil {
		return nil, err
	}
	var own []*calMember
	for _, m := range all {
		if m.UserID == userID {
			own = append(own, m)
		}
	}
	sort.SliceStable(own, func(i, j int) bool { return own[i].Permissions > own[j].Permissions })
	return own, nil
}

// calendarKeyJSON is a calendar key (CalendarKey).
func calendarKeyJSON(id, calendarID, passphraseID, privateKey string, flags int) J {
	return J{"ID": id, "CalendarID": calendarID, "PassphraseID": passphraseID, "PrivateKey": privateKey, "Flags": flags}
}

// calendarKeys lists a calendar's keys, the primary first, then the newest.
func calendarKeys(q querier, calendarID string) ([]J, error) {
	rows, err := q.Query(`SELECT id, passphrase_id, private_key, flags FROM calendar_keys
		WHERE calendar_id=? ORDER BY flags DESC, created DESC, id`, calendarID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, passID, key string
		var flags int
		if err := rows.Scan(&id, &passID, &key, &flags); err != nil {
			return nil, err
		}
		out = append(out, calendarKeyJSON(id, calendarID, passID, key, flags))
	}
	return out, rows.Err()
}

// calendarPassphrases lists a calendar's passphrases, the active one
// first, then the newest, each with the copies of the given members
// (Passphrase). activeOnly keeps the active one.
func calendarPassphrases(q querier, calendarID string, memberIDs []string, activeOnly bool) ([]J, error) {
	rows, err := q.Query(`SELECT id, flags FROM calendar_passphrases WHERE calendar_id=? ORDER BY flags DESC, created DESC, id`, calendarID)
	if err != nil {
		return nil, err
	}
	type pass struct {
		id    string
		flags int
	}
	var list []pass
	for rows.Next() {
		var p pass
		if err := rows.Scan(&p.id, &p.flags); err != nil {
			rows.Close()
			return nil, err
		}
		if !activeOnly || p.flags&calFlagActive != 0 {
			list = append(list, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, p := range list {
		mps := []J{}
		for _, memberID := range memberIDs {
			var armored, sig string
			err := q.QueryRow(`SELECT passphrase, signature FROM calendar_member_passphrases WHERE passphrase_id=? AND member_id=?`,
				p.id, memberID).Scan(&armored, &sig)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			mps = append(mps, J{"MemberID": memberID, "Passphrase": armored, "Signature": sig})
		}
		invs, err := calendarPassphraseInvitationsJSON(q, p.id)
		if err != nil {
			return nil, err
		}
		out = append(out, J{"ID": p.id, "CalendarID": calendarID, "Flags": p.flags, "MemberPassphrases": mps, "Invitations": invs})
	}
	return out, nil
}

// activeCalendarPassphraseID is the passphrase that locks a calendar's
// active keys.
func activeCalendarPassphraseID(q querier, calendarID string) (string, error) {
	var id string
	err := q.QueryRow(`SELECT id FROM calendar_passphrases WHERE calendar_id=? AND flags=? ORDER BY created DESC, id LIMIT 1`,
		calendarID, calFlagActive).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errf(422, codeNotAllowed, "The calendar is not set up")
	}
	return id, err
}

func memberIDs(ms []*calMember) []string {
	ids := make([]string, len(ms))
	for i, m := range ms {
		ids[i] = m.ID
	}
	return ids
}

// calendarBootstrap is everything the client needs to open a calendar
// (CalendarBootstrap): its keys, its active passphrase with the caller's
// copies, the caller's own members (the first one's Flags tell the client
// whether the calendar needs setup, a reset or a reactivation) and the
// caller's settings for it. A calendar not set up yet has a passphrase
// with no ID.
func (s *Server) calendarBootstrap(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	var out J
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		m, err := c.calendarMember(tx, calID, 0)
		if err != nil {
			return err
		}
		own, err := ownCalendarMembers(tx, c.userID, calID)
		if err != nil {
			return err
		}
		keys, err := calendarKeys(tx, calID)
		if err != nil {
			return err
		}
		passes, err := calendarPassphrases(tx, calID, memberIDs(own), true)
		if err != nil {
			return err
		}
		pass := J{"ID": "", "CalendarID": calID, "Flags": 0, "MemberPassphrases": []J{}, "Invitations": []J{}}
		if len(passes) > 0 {
			pass = passes[0]
		}
		settings, err := calendarSettingsJSON(tx, m)
		if err != nil {
			return err
		}
		members := make([]J, len(own))
		for i, o := range own {
			members[i] = calendarMemberJSON(o)
		}
		out = J{"Keys": keys, "Passphrase": pass, "Members": members, "CalendarSettings": settings}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// getCalendarKeys lists every key of a calendar, active or not.
func (s *Server) getCalendarKeys(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, 0); err != nil {
		return nil, err
	}
	keys, err := calendarKeys(c.db(), calID)
	if err != nil {
		return nil, err
	}
	return J{"Keys": keys}, nil
}

// getCalendarPassphrases lists every passphrase of a calendar, old ones
// too, with the caller's copies: the client decrypts the old ones to
// reactivate the keys they lock.
func (s *Server) getCalendarPassphrases(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, 0); err != nil {
		return nil, err
	}
	own, err := ownCalendarMembers(c.db(), c.userID, calID)
	if err != nil {
		return nil, err
	}
	passes, err := calendarPassphrases(c.db(), calID, memberIDs(own), false)
	if err != nil {
		return nil, err
	}
	return J{"Passphrases": passes}, nil
}

// reactivateCalendarKey makes an inactive key active again
// (reactivateCalendarKeys): the client has unlocked it with its old
// passphrase and sends it locked with the active one. It must be the same
// key. When no inactive key is left, the members' UPDATE_PASSPHRASE flag
// is cleared.
func (s *Server) reactivateCalendarKey(c *ctx) (J, error) {
	calID, keyID := c.r.PathValue("calendarID"), c.r.PathValue("keyID")
	var req struct{ PrivateKey string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	newKey, err := crypto.NewKeyFromArmored(req.PrivateKey)
	if err != nil {
		return nil, errBadInput
	}
	if locked, err := newKey.IsLocked(); err != nil || !locked {
		return nil, errf(422, codeInvalidValue, "The key must be locked with the calendar passphrase")
	}
	var out J
	err = s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
			return err
		}
		var oldArmored string
		var flags int
		err := tx.QueryRow(`SELECT private_key, flags FROM calendar_keys WHERE id=? AND calendar_id=?`, keyID, calID).Scan(&oldArmored, &flags)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if flags != calKeyInactive {
			return errf(422, codeNotAllowed, "The key is already active")
		}
		oldKey, err := crypto.NewKeyFromArmored(oldArmored)
		if err != nil {
			return err
		}
		if oldKey.GetFingerprint() != newKey.GetFingerprint() {
			return errf(422, codeInvalidValue, "This is not the same key")
		}
		passID, err := activeCalendarPassphraseID(tx, calID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE calendar_keys SET private_key=?, passphrase_id=?, flags=? WHERE id=?`,
			req.PrivateKey, passID, calKeyActive, keyID); err != nil {
			return err
		}
		if err := addCalendarModelEvent(tx, calID, calModelKey, keyID, calActionUpdate, ""); err != nil {
			return err
		}
		var inactive int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_keys WHERE calendar_id=? AND flags=?`, calID, calKeyInactive).Scan(&inactive); err != nil {
			return err
		}
		if inactive == 0 {
			members, err := calendarMembers(tx, calID)
			if err != nil {
				return err
			}
			for _, m := range members {
				if m.Flags&calFlagUpdatePassphrase == 0 {
					continue
				}
				if err := setCalendarMemberFlags(tx, m, m.Flags&^calFlagUpdatePassphrase); err != nil {
					return err
				}
			}
		}
		out = J{"Key": calendarKeyJSON(keyID, calID, passID, req.PrivateKey, calKeyActive)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// setCalendarMemberFlags changes a member's flags and tells its user.
func setCalendarMemberFlags(q querier, m *calMember, flags int) error {
	if _, err := q.Exec(`UPDATE calendar_members SET flags=? WHERE id=?`, flags, m.ID); err != nil {
		return err
	}
	return addCalendarUserEvent(q, m.UserID, userEventCalendarMember, calActionUpdate, m.ID)
}

// calendarSetupInput is a checked CalendarSetupData.
type calendarSetupInput struct {
	AddressID, Signature, PrivateKey string
	Passphrase                       struct{ DataPacket, KeyPacket string }
	armored                          string
}

func (in *calendarSetupInput) check() error {
	if in.PrivateKey == "" || in.Signature == "" {
		return errBadInput
	}
	if _, err := crypto.NewKeyFromArmored(in.PrivateKey); err != nil {
		return errBadInput
	}
	armored, err := armoredSplit(in.Passphrase.KeyPacket, in.Passphrase.DataPacket)
	if err != nil {
		return err
	}
	in.armored = armored
	return nil
}

// resetCalendarKeys gives each calendar named in CalendarKeys a new
// passphrase and primary key (resetCalendarKeys, after a password reset
// lost the old address keys). Only the owner resets a calendar. The old
// passphrases and keys stay, inactive, for a later reactivation; the owner's
// member is active again, and every other member, who has no copy of the
// new passphrase, gets LOST_ACCESS ("Calendar sharing was disabled"), until
// the owner shares the calendar again.
//
// The client also calls this to clean up (calendarsToClean): the caller's
// members of other people's calendars that have LOST_ACCESS are removed,
// and those calendars leave the caller's list.
func (s *Server) resetCalendarKeys(c *ctx) (J, error) {
	var req struct {
		CalendarKeys map[string]*calendarSetupInput
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.CalendarKeys) > maxCalendarsPerUser {
		return nil, errBadInput
	}
	ids := make([]string, 0, len(req.CalendarKeys))
	for id, in := range req.CalendarKeys {
		if in == nil {
			return nil, errBadInput
		}
		if err := in.check(); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := J{}
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		for _, calID := range ids {
			res, err := resetCalendar(tx, c, calID, req.CalendarKeys[calID])
			if err != nil {
				return err
			}
			out[calID] = res
		}
		return cleanLostCalendars(tx, c.userID)
	})
	if err != nil {
		return nil, err
	}
	return J{"CalendarKeys": out}, nil
}

func resetCalendar(tx *sql.Tx, c *ctx, calID string, in *calendarSetupInput) (J, error) {
	owner, err := c.calendarMember(tx, calID, calPermSuperOwner)
	if err != nil {
		return nil, err
	}
	if in.AddressID != "" && in.AddressID != owner.AddressID {
		return nil, errf(422, codeInvalidValue, "Address is not the owner's")
	}
	rows, err := tx.Query(`SELECT id FROM calendar_keys WHERE calendar_id=? AND flags<>?`, calID, calKeyInactive)
	if err != nil {
		return nil, err
	}
	var oldKeys []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		oldKeys = append(oldKeys, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, stmt := range []string{
		`UPDATE calendar_passphrases SET flags=0 WHERE calendar_id=?`,
		`UPDATE calendar_keys SET flags=0 WHERE calendar_id=?`,
	} {
		if _, err := tx.Exec(stmt, calID); err != nil {
			return nil, err
		}
	}
	passID, keyID, now := store.NewID(), store.NewID(), store.Now()
	if _, err := tx.Exec(`INSERT INTO calendar_passphrases(id,calendar_id,flags,created) VALUES(?,?,?,?)`, passID, calID, calFlagActive, now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO calendar_member_passphrases(passphrase_id,member_id,passphrase,signature) VALUES(?,?,?,?)`,
		passID, owner.ID, in.armored, in.Signature); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO calendar_keys(id,calendar_id,passphrase_id,private_key,flags,created) VALUES(?,?,?,?,?,?)`,
		keyID, calID, passID, in.PrivateKey, calKeyActive|calKeyPrimary, now); err != nil {
		return nil, err
	}
	for _, id := range oldKeys {
		if err := addCalendarModelEvent(tx, calID, calModelKey, id, calActionUpdate, ""); err != nil {
			return nil, err
		}
	}
	if err := addCalendarModelEvent(tx, calID, calModelKey, keyID, calActionCreate, ""); err != nil {
		return nil, err
	}
	members, err := calendarMembers(tx, calID)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		flags := calFlagLostAccess
		if m.ID == owner.ID {
			flags = calFlagActive
		}
		if err := setCalendarMemberFlags(tx, m, flags); err != nil {
			return nil, err
		}
	}
	return J{
		"Key": calendarKeyJSON(keyID, calID, passID, in.PrivateKey, calKeyActive|calKeyPrimary),
		"Passphrase": J{"ID": passID, "CalendarID": calID, "Flags": calFlagActive, "MemberPassphrases": []J{
			{"MemberID": owner.ID, "Passphrase": in.armored, "Signature": in.Signature},
		}, "Invitations": []J{}},
	}, nil
}

// cleanLostCalendars removes the user's members of calendars they do not
// own that have LOST_ACCESS.
func cleanLostCalendars(q querier, userID string) error {
	rows, err := q.Query(`SELECT `+calMemberCols+` FROM calendar_members WHERE user_id=? AND permissions & ? = 0 AND flags & ? <> 0`,
		userID, calPermSuperOwner, calFlagLostAccess)
	if err != nil {
		return err
	}
	var lost []*calMember
	for rows.Next() {
		m, err := scanCalMember(rows)
		if err != nil {
			rows.Close()
			return err
		}
		lost = append(lost, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range lost {
		if err := notifyCalendarUsers(q, m.CalendarID, userEventCalendarMember, calActionDelete, m.ID); err != nil {
			return err
		}
		if err := deleteCalendarMemberRows(q, m.ID); err != nil {
			return err
		}
		var left int
		if err := q.QueryRow(`SELECT COUNT(*) FROM calendar_members WHERE calendar_id=? AND user_id=?`, m.CalendarID, userID).Scan(&left); err != nil {
			return err
		}
		if left == 0 {
			if err := addCalendarUserEvent(q, userID, userEventCalendar, calActionDelete, m.CalendarID); err != nil {
				return err
			}
		}
	}
	return nil
}

// calendarMemberDeleteHooks run first when a member is removed from a
// calendar, to delete rows of tables this file does not know.
var calendarMemberDeleteHooks []func(q querier, memberID string) error

// deleteCalendarMemberRows deletes a member and the rows that name it.
func deleteCalendarMemberRows(q querier, memberID string) error {
	for _, h := range calendarMemberDeleteHooks {
		if err := h(q, memberID); err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		`DELETE FROM calendar_member_passphrases WHERE member_id=?`,
		`DELETE FROM calendar_settings WHERE member_id=?`,
		`DELETE FROM calendar_members WHERE id=?`,
	} {
		if _, err := q.Exec(stmt, memberID); err != nil {
			return err
		}
	}
	return nil
}

// Default settings of a member for a calendar (calendar_settings).
const calDefaultEventDuration = 60

// The default reminders of a new calendar member, as the web client's
// DEFAULT_PART_DAY_NOTIFICATIONS and DEFAULT_FULL_DAY_NOTIFICATIONS
// (packages/calendar/alarms/notificationDefaults.ts): a device and an email
// reminder 15 minutes before a timed event, and 15 hours before (09:00 the
// day before) a full-day one. The client applies them only when the field
// is missing, so the server must send them. The column defaults are the
// same (store migration 20261225113933_calendar_default_notifications).
const (
	calDefaultPartDayNotifications = `[{"Type":1,"Trigger":"-PT15M"},{"Type":0,"Trigger":"-PT15M"}]`
	calDefaultFullDayNotifications = `[{"Type":1,"Trigger":"-PT15H"},{"Type":0,"Trigger":"-PT15H"}]`
)

// insertCalendarSettings gives a member a settings row with the defaults.
func insertCalendarSettings(q querier, id, memberID, calendarID string) error {
	_, err := q.Exec(`INSERT INTO calendar_settings(id,member_id,calendar_id,default_part_day_notifications,default_full_day_notifications)
		VALUES(?,?,?,?,?)`, id, memberID, calendarID, calDefaultPartDayNotifications, calDefaultFullDayNotifications)
	return err
}

// calendarSettingsJSON is a member's settings for a calendar
// (CalendarSettings). A member without a row has the defaults.
func calendarSettingsJSON(q querier, m *calMember) (J, error) {
	var id, part, full string
	var duration, busy int
	err := q.QueryRow(`SELECT id, default_event_duration, default_part_day_notifications, default_full_day_notifications, makes_user_busy
		FROM calendar_settings WHERE member_id=?`, m.ID).Scan(&id, &duration, &part, &full, &busy)
	if errors.Is(err, sql.ErrNoRows) {
		id, duration, part, full, busy = "", calDefaultEventDuration, calDefaultPartDayNotifications, calDefaultFullDayNotifications, 1
	} else if err != nil {
		return nil, err
	}
	return J{"ID": id, "CalendarID": m.CalendarID, "DefaultEventDuration": duration,
		"DefaultPartDayNotifications": json.RawMessage(part), "DefaultFullDayNotifications": json.RawMessage(full),
		"MakesUserBusy": busy}, nil
}

// ensureCalendarSettings gives a member a settings row with the defaults
// when it has none, and returns its ID.
func ensureCalendarSettings(q querier, m *calMember) (string, error) {
	var id string
	err := q.QueryRow(`SELECT id FROM calendar_settings WHERE member_id=?`, m.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		id = store.NewID()
		err = insertCalendarSettings(q, id, m.ID, m.CalendarID)
	}
	return id, err
}

// calendarNotification is one default notification (CalendarNotificationSettings).
type calendarNotification struct {
	Type    *int
	Trigger *string
}

// calendarTrigger is an iCalendar duration, as VALARM TRIGGER: "-PT15M",
// "PT0S", "-P1DT15H", "-P1W".
var calendarTrigger = regexp.MustCompile(`^[+-]?P(\d+W|(\d+D)?(T(\d+H)?(\d+M)?(\d+S)?)?)$`)

// maxDefaultNotifications is MAX_DEFAULT_NOTIFICATIONS.
const maxDefaultNotifications = 5

// checkNotifications validates a list of default notifications and returns
// it as stored.
func checkNotifications(list []calendarNotification) (string, error) {
	if len(list) > maxDefaultNotifications {
		return "", errf(422, codeInvalidValue, "Too many notifications")
	}
	out := make([]J, 0, len(list))
	for _, n := range list {
		if n.Type == nil || (*n.Type != 0 && *n.Type != 1) || n.Trigger == nil {
			return "", errf(422, codeInvalidValue, "Invalid notification")
		}
		t := *n.Trigger
		if !calendarTrigger.MatchString(t) || strings.HasSuffix(t, "P") || strings.HasSuffix(t, "T") {
			return "", errf(422, codeInvalidValue, "Invalid notification trigger")
		}
		out = append(out, J{"Type": *n.Type, "Trigger": t})
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// updateCalendarSettings changes some of the caller's settings for a
// calendar (DefaultEventDuration in minutes, the default notifications,
// MakesUserBusy). Only the caller's apps hear of it: the calendar's event
// loop limits the entry to their member.
func (s *Server) updateCalendarSettings(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	var req struct {
		DefaultEventDuration        *int
		DefaultPartDayNotifications *[]calendarNotification
		DefaultFullDayNotifications *[]calendarNotification
		MakesUserBusy               *int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	sets, args := []string{}, []any{}
	if d := req.DefaultEventDuration; d != nil {
		if *d <= 0 || *d > 24*60 {
			return nil, errf(422, codeInvalidValue, "Invalid event duration")
		}
		sets, args = append(sets, "default_event_duration=?"), append(args, *d)
	}
	for _, f := range []struct {
		col  string
		list *[]calendarNotification
	}{{"default_part_day_notifications", req.DefaultPartDayNotifications}, {"default_full_day_notifications", req.DefaultFullDayNotifications}} {
		if f.list == nil {
			continue
		}
		stored, err := checkNotifications(*f.list)
		if err != nil {
			return nil, err
		}
		sets, args = append(sets, f.col+"=?"), append(args, stored)
	}
	if b := req.MakesUserBusy; b != nil {
		if *b != 0 && *b != 1 {
			return nil, errf(422, codeInvalidValue, "Invalid MakesUserBusy")
		}
		sets, args = append(sets, "makes_user_busy=?"), append(args, *b)
	}
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		m, err := c.calendarMember(tx, calID, 0)
		if err != nil {
			return err
		}
		id, err := ensureCalendarSettings(tx, m)
		if err != nil {
			return err
		}
		// New default reminders change the alarms of the member's events
		// that have none of their own.
		var alarms *alarmTracker
		if req.DefaultPartDayNotifications != nil || req.DefaultFullDayNotifications != nil {
			if alarms, err = trackCalendarAlarms(tx, calID, m.ID); err != nil {
				return err
			}
		}
		if len(sets) > 0 {
			if _, err := tx.Exec(`UPDATE calendar_settings SET `+strings.Join(sets, ", ")+` WHERE id=?`, append(args, id)...); err != nil {
				return err
			}
			if err := addCalendarModelEvent(tx, calID, calModelSettings, id, calActionUpdate, m.ID); err != nil {
				return err
			}
		}
		if err := alarms.flush(tx); err != nil {
			return err
		}
		out, err = calendarSettingsJSON(tx, m)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"CalendarSettings": out}, nil
}

// calendarUpdateOtherMember, set by calendar_collab.go, changes another
// member of a calendar (Permissions, PassphraseKeyPacket) for PUT
// calendar/v1/{calendarID}/members/{memberID}. caller is the signed-in
// user's member of the calendar; body is the request as sent. When nil,
// only the caller's own members can be changed.
var calendarUpdateOtherMember func(c *ctx, q querier, caller, target *calMember, body map[string]json.RawMessage) (J, error)

// updateCalendarMember changes a member of a calendar. The caller's own
// member is served here (updateOwnCalendarMember); another member goes to
// calendarUpdateOtherMember.
func (s *Server) updateCalendarMember(c *ctx) (J, error) {
	calID, memberID := c.r.PathValue("calendarID"), c.r.PathValue("memberID")
	var body map[string]json.RawMessage
	if err := c.body(&body); err != nil {
		return nil, err
	}
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		caller, err := c.calendarMember(tx, calID, 0)
		if err != nil {
			return err
		}
		target, err := scanCalMember(tx.QueryRow(`SELECT `+calMemberCols+` FROM calendar_members WHERE id=? AND calendar_id=?`, memberID, calID))
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if target.UserID == c.userID {
			out, err = updateOwnCalendarMember(tx, target, body)
			return err
		}
		if calendarUpdateOtherMember == nil {
			return errCalendarPermission
		}
		out, err = calendarUpdateOtherMember(c, tx, caller, target, body)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// calendarColor is a colour as the client's picker gives it.
var calendarColor = regexp.MustCompile(`^#([0-9A-Fa-f]{3}|[0-9A-Fa-f]{6})$`)

// updateOwnCalendarMember changes the user's own view of a calendar: Name,
// Description, Color, Display and Priority. Every member may change these,
// whatever their permissions (the client's calendar modal offers them for
// shared calendars too); a member's own Permissions are the owner's to set.
func updateOwnCalendarMember(q querier, m *calMember, body map[string]json.RawMessage) (J, error) {
	var req struct {
		Name, Description, Color *string
		Display, Priority        *int
		Permissions              *int
		PassphraseKeyPacket      *string
	}
	b, _ := json.Marshal(body)
	if err := json.Unmarshal(b, &req); err != nil {
		return nil, errBadInput
	}
	if req.Permissions != nil && *req.Permissions != m.Permissions || req.PassphraseKeyPacket != nil {
		return nil, errf(422, codeNotAllowed, "You cannot change your own access to a calendar")
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		// MAX_CHARS_API counts characters, as in createCalendar.
		if name == "" || utf8.RuneCountInString(name) > 100 {
			return nil, errf(422, codeInvalidValue, "Invalid calendar name")
		}
		m.Name = name
	}
	if req.Description != nil {
		if utf8.RuneCountInString(*req.Description) > 255 {
			return nil, errf(422, codeInvalidValue, "Description is too long")
		}
		m.Description = *req.Description
	}
	if req.Color != nil {
		if !calendarColor.MatchString(*req.Color) {
			return nil, errf(422, codeInvalidValue, "Invalid color")
		}
		m.Color = *req.Color
	}
	if req.Display != nil {
		if *req.Display != 0 && *req.Display != 1 {
			return nil, errf(422, codeInvalidValue, "Invalid display")
		}
		m.Display = *req.Display
	}
	if req.Priority != nil {
		if *req.Priority < 0 {
			return nil, errf(422, codeInvalidValue, "Invalid priority")
		}
		m.Priority = *req.Priority
	}
	if _, err := q.Exec(`UPDATE calendar_members SET name=?, description=?, color=?, display=?, priority=? WHERE id=?`,
		m.Name, m.Description, m.Color, m.Display, m.Priority, m.ID); err != nil {
		return nil, err
	}
	if err := addCalendarUserEvent(q, m.UserID, userEventCalendarMember, calActionUpdate, m.ID); err != nil {
		return nil, err
	}
	return J{"Member": calendarMemberJSON(m)}, nil
}

// Booking pages (packages/calendar/bookings) are not offered: the user has
// none, creating one is refused, and the public pages of a booking link do
// not exist. The Unleash toggle CalendarBookingsDisabled
// (account_settings.go) hides them in the apps, so these answers only reach
// a client that ignores it.
var (
	errNoBookingPages = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Booking pages are not available on this server")
	errNoBookingPage  = errf(http.StatusUnprocessableEntity, codeNotExists, "This booking page does not exist")
)

func (s *Server) calendarBookingRoutes() {
	s.handle("GET /calendar/v1/booking", true, func(c *ctx) (J, error) {
		return J{"BookingPages": []J{}}, nil
	})
	s.handle("POST /calendar/v1/booking", true, func(c *ctx) (J, error) { return nil, errNoBookingPages })
	notFound := func(c *ctx) (J, error) { return nil, errNoBookingPage }
	// booking/{bookingUID} has the shape of {calendarID}/settings and the
	// other per-calendar routes, which Go's router cannot tell apart from
	// it: one {a}/{b} pattern per method takes "booking", and the
	// per-calendar routes, more specific, still win.
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		s.dispatch(m+" /calendar/v1/{a}/{b}", []alt{
			{first: "booking", param: "bookingUID", h: s.wrap(m+" /calendar/v1/booking/{bookingUID}", true, notFound)},
		})
	}
	// The public side of a booking link, for visitors.
	for _, p := range []string{
		"GET /calendar/v1/booking/external/{bookingUID}",
		"GET /calendar/v1/booking/external/{bookingUID}/next-slot",
		"POST /calendar/v1/booking/external/{bookingUID}/slots/{slotID}/confirm",
	} {
		s.handle(p, false, notFound)
	}
}

// ensureDefaultCalendar keeps the account's DefaultCalendarID pointing at a
// personal calendar it owns: when it is unset or names a calendar that is
// gone, it becomes the oldest one, as on Proton. A new calendar therefore
// becomes the default only when it is the first, and deleting the default
// hands it to the next oldest. Changes are announced on the account loop.
func ensureDefaultCalendar(q querier, userID string) error {
	set, err := calendarUserSettingsJSON(q, userID)
	if err != nil {
		return err
	}
	cur, _ := set["DefaultCalendarID"].(string)
	if cur != "" {
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM calendars WHERE id=? AND owner_user_id=? AND type=0`, cur, userID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	}
	var next any
	var id string
	err = q.QueryRow(`SELECT id FROM calendars WHERE owner_user_id=? AND type=0 ORDER BY created, id LIMIT 1`, userID).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if cur == "" {
			return nil
		}
	case err != nil:
		return err
	default:
		next = id
	}
	set["DefaultCalendarID"] = next
	b, err := json.Marshal(set)
	if err != nil {
		return err
	}
	if _, err := q.Exec(`DELETE FROM calendar_user_settings WHERE user_id=?`, userID); err != nil {
		return err
	}
	if _, err := q.Exec(`INSERT INTO calendar_user_settings(user_id,settings) VALUES(?,?)`, userID, string(b)); err != nil {
		return err
	}
	return addCalendarUserEvent(q, userID, userEventCalendarUserSettings, calActionUpdate, userID)
}
