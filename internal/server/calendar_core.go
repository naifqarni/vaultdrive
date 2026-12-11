package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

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
// (OrderBy 0, the only order the client asks for).
func (s *Server) listCalendars(c *ctx) (J, error) {
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT DISTINCT m.calendar_id, c.created FROM calendar_members m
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
		cal, err := s.calendarJSON(s.st.DB, c.userID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, cal)
	}
	return J{"Calendars": out}, nil
}

func (s *Server) getCalendar(c *ctx) (J, error) {
	cal, err := s.calendarJSON(s.st.DB, c.userID, c.r.PathValue("calendarID"))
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
	if req.Name == "" || len(req.Name) > 100 || len(req.Description) > 255 || req.AddressID == "" {
		return nil, errBadInput
	}
	if req.URL != "" {
		// Subscribed calendars (by URL) are not offered yet.
		return nil, errf(422, codeInvalidValue, "Subscribing to calendars by URL is not supported")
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
		if _, err := tx.Exec(`INSERT INTO calendars(id,owner_user_id,type,created) VALUES(?,?,0,?)`, calID, c.userID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,name,description,color,display,priority,flags,created)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, memberID, calID, c.userID, req.AddressID, email, calPermOwns,
			req.Name, req.Description, req.Color, display, priority, calFlagIncompleteSetup, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO calendar_settings(id,member_id,calendar_id) VALUES(?,?,?)`, store.NewID(), memberID, calID); err != nil {
			return err
		}
		if err := addCalendarUserEvent(tx, c.userID, userEventCalendar, calActionCreate, calID); err != nil {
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
		return deleteCalendarRows(tx, calID)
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
	var req struct {
		AddressID, Signature, PrivateKey string
		Passphrase                       struct{ DataPacket, KeyPacket string }
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.PrivateKey == "" || req.Signature == "" {
		return nil, errBadInput
	}
	if _, err := crypto.NewKeyFromArmored(req.PrivateKey); err != nil {
		return nil, errBadInput
	}
	armored, err := armoredSplit(req.Passphrase.KeyPacket, req.Passphrase.DataPacket)
	if err != nil {
		return nil, err
	}
	var out J
	err = s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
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
	return out, nil
}

// calendarUserSettingsDefaults are the Calendar settings of an account that
// never changed them (CalendarUserSettings).
func calendarUserSettingsDefaults() J {
	return J{
		"DefaultCalendarID": nil, "WeekLength": 0, "DisplayWeekNumber": 1, "AutoDetectPrimaryTimezone": 1,
		"PrimaryTimezone": "UTC", "DisplaySecondaryTimezone": 0, "SecondaryTimezone": nil, "ViewPreference": 1,
		"InviteLocale": nil, "AutoImportInvite": 0,
		"AutoAddConferenceLink": J{"Provider": nil, "DisplayNotification": 0},
	}
}

// calendarUserSettingsJSON is the account's Calendar settings: the stored
// changes over the defaults.
func calendarUserSettingsJSON(q querier, userID string) (J, error) {
	out := calendarUserSettingsDefaults()
	var raw string
	err := q.QueryRow(`SELECT settings FROM calendar_user_settings WHERE user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var saved J
	if json.Unmarshal([]byte(raw), &saved) == nil {
		for k, v := range saved {
			out[k] = v
		}
	}
	return out, nil
}

func (s *Server) getCalendarUserSettings(c *ctx) (J, error) {
	out, err := calendarUserSettingsJSON(s.st.DB, c.userID)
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
