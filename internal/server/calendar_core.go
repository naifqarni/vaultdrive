package server

import (
	"context"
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
func (s *Server) calendarJSON(cx context.Context, q store.Querier, userID, calendarID string) (J, error) {
	typ, ownerEmail, err := store.CalendarHead(cx, q, calendarID, calPermSuperOwner)
	if err != nil {
		return nil, apiNotFound(err)
	}
	members, err := store.CalendarMembers(cx, q, calendarID)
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
	ids, err := store.UserCalendarIDs(c.Context(), c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		cal, err := s.calendarJSON(c.Context(), c.db(), c.userID, id)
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
	cal, err := s.calendarJSON(c.Context(), c.db(), c.userID, c.r.PathValue("calendarID"))
	if err != nil {
		return nil, err
	}
	return J{"Calendar": cal}, nil
}

// userAddressEmail returns the email of one of the user's addresses.
func userAddressEmail(cx context.Context, q store.Querier, userID, addressID string) (string, error) {
	email, err := store.UserAddressEmail(cx, q, userID, addressID)
	if errors.Is(err, store.ErrNotFound) {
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
	cx := c.Context()
	err := s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		email, err := userAddressEmail(cx, tx, c.userID, req.AddressID)
		if err != nil {
			return err
		}
		owned, err := store.CountOwnedCalendars(cx, tx, c.userID)
		if err != nil {
			return err
		}
		if owned >= maxCalendarsPerUser {
			return errf(422, codeNotAllowed, "You have reached the maximum number of calendars")
		}
		priority, err := store.NextCalendarPriority(cx, tx, c.userID)
		if err != nil {
			return err
		}
		if err := store.AddCalendar(cx, tx, calID, c.userID, calType, now); err != nil {
			return err
		}
		if feedURL != "" {
			if err := addCalendarSubscription(cx, tx, calID, feedURL, now); err != nil {
				return err
			}
		}
		if err := store.AddCalendarMember(cx, tx, calMember{ID: memberID, CalendarID: calID, UserID: c.userID, AddressID: req.AddressID,
			Email: email, Permissions: calPermOwns, Name: req.Name, Description: req.Description, Color: req.Color,
			Display: display, Priority: priority, Flags: calFlagIncompleteSetup}, now); err != nil {
			return err
		}
		if err := insertCalendarSettings(cx, tx, store.NewID(), memberID, calID); err != nil {
			return err
		}
		if err := addCalendarUserEvent(tx, c.userID, userEventCalendar, calActionCreate, calID); err != nil {
			return err
		}
		if err := ensureDefaultCalendar(cx, tx, c.userID); err != nil {
			return err
		}
		out, err = s.calendarJSON(cx, tx, c.userID, calID)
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
	cx := c.Context()
	err := s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermSuperOwner); err != nil {
			return err
		}
		// Every member's apps drop the calendar.
		if err := notifyCalendarUsers(cx, tx, calID, userEventCalendar, calActionDelete, calID); err != nil {
			return err
		}
		if err := deleteCalendarRows(cx, tx, calID); err != nil {
			return err
		}
		return ensureDefaultCalendar(cx, tx, c.userID)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// deleteCalendarRows deletes a calendar and the rows that name it. Tables
// that other files add (calendar_collab.go) are emptied there, through
// calendarDeleteHooks.
func deleteCalendarRows(cx context.Context, q dbQuerier, calID string) error {
	for _, h := range calendarDeleteHooks {
		if err := h(cx, q, calID); err != nil {
			return err
		}
	}
	return store.DeleteCalendarRows(cx, q, calID)
}

// maxCalendarsPerUser is how many calendars one account may own, as on
// Proton's paid plans.
const maxCalendarsPerUser = 25

// calendarDeleteHooks run first when a calendar is deleted, to delete rows
// of tables this file does not know.
var calendarDeleteHooks []func(cx context.Context, q dbQuerier, calendarID string) error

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
	cx := c.Context()
	err := s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		m, err := c.calendarMember(tx, calID, calPermSuperOwner)
		if err != nil {
			return err
		}
		if req.AddressID != "" && req.AddressID != m.AddressID {
			return errf(422, codeInvalidValue, "Address is not the owner's")
		}
		if n, err := store.CountCalendarKeys(cx, tx, calID); err != nil {
			return err
		} else if n > 0 {
			return errf(422, codeAlreadyExists, "Calendar is already set up")
		}
		passID, keyID, now := store.NewID(), store.NewID(), store.Now()
		if err := addCalendarPassphrase(cx, tx, passID, calID, m.ID, armored, req.Signature, now); err != nil {
			return err
		}
		if err := store.AddCalendarKey(cx, tx, store.CalendarKey{ID: keyID, CalendarID: calID, PassphraseID: passID,
			PrivateKey: req.PrivateKey, Flags: calKeyActive | calKeyPrimary}, now); err != nil {
			return err
		}
		if err := store.SetAllCalendarMemberFlags(cx, tx, calID, calFlagActive); err != nil {
			return err
		}
		if err := addCalendarModelEvent(cx, tx, calID, calModelKey, keyID, calActionCreate, ""); err != nil {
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
func calendarUserSettingsJSON(cx context.Context, q store.Querier, userID string) (J, error) {
	raw, err := store.CalendarUserSettings(cx, q, userID)
	if err != nil {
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
	out, err := calendarUserSettingsJSON(c.Context(), c.db(), c.userID)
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
	cx := c.Context()
	err := s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		cur, err := calendarUserSettingsJSON(cx, tx, c.userID)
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
		if err := store.PutCalendarUserSettings(cx, tx, c.userID, string(b)); err != nil {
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
func deleteUserCalendars(cx context.Context, q dbQuerier, userID string) error {
	ids, err := store.OwnedCalendarIDs(cx, q, userID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := notifyCalendarUsers(cx, q, id, userEventCalendar, calActionDelete, id); err != nil {
			return err
		}
		if err := deleteCalendarRows(cx, q, id); err != nil {
			return err
		}
	}
	return store.DeleteUserCalendarMemberRows(cx, q, userID)
}

// ownCalendarMembers are the caller's members of a calendar, the one with
// the most rights first: the client reads the flags of the first.
func ownCalendarMembers(cx context.Context, q store.Querier, userID, calendarID string) ([]*calMember, error) {
	all, err := store.CalendarMembers(cx, q, calendarID)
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
func calendarKeys(cx context.Context, q store.Querier, calendarID string) ([]J, error) {
	keys, err := store.CalendarKeys(cx, q, calendarID)
	if err != nil {
		return nil, err
	}
	out := make([]J, 0, len(keys))
	for _, k := range keys {
		out = append(out, calendarKeyJSON(k.ID, calendarID, k.PassphraseID, k.PrivateKey, k.Flags))
	}
	return out, nil
}

// calendarPassphrases lists a calendar's passphrases, the active one
// first, then the newest, each with the copies of the given members
// (Passphrase). activeOnly keeps the active one.
func calendarPassphrases(cx context.Context, q dbQuerier, calendarID string, memberIDs []string, activeOnly bool) ([]J, error) {
	all, err := store.CalendarPassphrases(cx, q, calendarID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, p := range all {
		if activeOnly && p.Flags&calFlagActive == 0 {
			continue
		}
		mps := []J{}
		for _, memberID := range memberIDs {
			armored, sig, err := store.MemberPassphrase(cx, q, p.ID, memberID)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			mps = append(mps, J{"MemberID": memberID, "Passphrase": armored, "Signature": sig})
		}
		invs, err := calendarPassphraseInvitationsJSON(cx, q, p.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, J{"ID": p.ID, "CalendarID": calendarID, "Flags": p.Flags, "MemberPassphrases": mps, "Invitations": invs})
	}
	return out, nil
}

// addCalendarPassphrase stores a new active passphrase of a calendar with
// one member's copy.
func addCalendarPassphrase(cx context.Context, q store.Querier, id, calendarID, memberID, armored, signature string, now int64) error {
	if err := store.AddCalendarPassphrase(cx, q, id, calendarID, calFlagActive, now); err != nil {
		return err
	}
	return store.AddMemberPassphrase(cx, q, id, memberID, armored, signature)
}

// activeCalendarPassphraseID is the passphrase that locks a calendar's
// active keys.
func activeCalendarPassphraseID(cx context.Context, q store.Querier, calendarID string) (string, error) {
	id, err := store.LatestCalendarPassphrase(cx, q, calendarID, calFlagActive)
	if errors.Is(err, store.ErrNotFound) {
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
	cx := c.Context()
	err := s.st.TxContext(cx, func(tx *sql.Tx) error {
		m, err := c.calendarMember(tx, calID, 0)
		if err != nil {
			return err
		}
		own, err := ownCalendarMembers(cx, tx, c.userID, calID)
		if err != nil {
			return err
		}
		keys, err := calendarKeys(cx, tx, calID)
		if err != nil {
			return err
		}
		passes, err := calendarPassphrases(cx, tx, calID, memberIDs(own), true)
		if err != nil {
			return err
		}
		pass := J{"ID": "", "CalendarID": calID, "Flags": 0, "MemberPassphrases": []J{}, "Invitations": []J{}}
		if len(passes) > 0 {
			pass = passes[0]
		}
		settings, err := calendarSettingsJSON(cx, tx, m)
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
	keys, err := calendarKeys(c.Context(), c.db(), calID)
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
	own, err := ownCalendarMembers(c.Context(), c.db(), c.userID, calID)
	if err != nil {
		return nil, err
	}
	passes, err := calendarPassphrases(c.Context(), c.db(), calID, memberIDs(own), false)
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
	cx := c.Context()
	err = s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
			return err
		}
		old, err := store.GetCalendarKey(cx, tx, calID, keyID)
		if err != nil {
			return apiNotFound(err)
		}
		if old.Flags != calKeyInactive {
			return errf(422, codeNotAllowed, "The key is already active")
		}
		oldKey, err := crypto.NewKeyFromArmored(old.PrivateKey)
		if err != nil {
			return err
		}
		if oldKey.GetFingerprint() != newKey.GetFingerprint() {
			return errf(422, codeInvalidValue, "This is not the same key")
		}
		passID, err := activeCalendarPassphraseID(cx, tx, calID)
		if err != nil {
			return err
		}
		if err := store.ReplaceCalendarKey(cx, tx, keyID, req.PrivateKey, passID, calKeyActive); err != nil {
			return err
		}
		if err := addCalendarModelEvent(cx, tx, calID, calModelKey, keyID, calActionUpdate, ""); err != nil {
			return err
		}
		inactive, err := store.CountCalendarKeysFlagged(cx, tx, calID, calKeyInactive)
		if err != nil {
			return err
		}
		if inactive == 0 {
			members, err := store.CalendarMembers(cx, tx, calID)
			if err != nil {
				return err
			}
			for _, m := range members {
				if m.Flags&calFlagUpdatePassphrase == 0 {
					continue
				}
				if err := setCalendarMemberFlags(cx, tx, m, m.Flags&^calFlagUpdatePassphrase); err != nil {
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
func setCalendarMemberFlags(cx context.Context, q dbQuerier, m *calMember, flags int) error {
	if err := store.SetCalendarMemberFlags(cx, q, m.ID, flags); err != nil {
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
	cx := c.Context()
	err := s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		for _, calID := range ids {
			res, err := resetCalendar(tx, c, calID, req.CalendarKeys[calID])
			if err != nil {
				return err
			}
			out[calID] = res
		}
		return cleanLostCalendars(cx, tx, c.userID)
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
	cx := c.Context()
	oldKeys, err := store.CalendarKeyIDsNotFlagged(cx, tx, calID, calKeyInactive)
	if err != nil {
		return nil, err
	}
	if err := store.DeactivateCalendar(cx, tx, calID); err != nil {
		return nil, err
	}
	passID, keyID, now := store.NewID(), store.NewID(), store.Now()
	if err := addCalendarPassphrase(cx, tx, passID, calID, owner.ID, in.armored, in.Signature, now); err != nil {
		return nil, err
	}
	if err := store.AddCalendarKey(cx, tx, store.CalendarKey{ID: keyID, CalendarID: calID, PassphraseID: passID,
		PrivateKey: in.PrivateKey, Flags: calKeyActive | calKeyPrimary}, now); err != nil {
		return nil, err
	}
	for _, id := range oldKeys {
		if err := addCalendarModelEvent(cx, tx, calID, calModelKey, id, calActionUpdate, ""); err != nil {
			return nil, err
		}
	}
	if err := addCalendarModelEvent(cx, tx, calID, calModelKey, keyID, calActionCreate, ""); err != nil {
		return nil, err
	}
	members, err := store.CalendarMembers(cx, tx, calID)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		flags := calFlagLostAccess
		if m.ID == owner.ID {
			flags = calFlagActive
		}
		if err := setCalendarMemberFlags(cx, tx, m, flags); err != nil {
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
func cleanLostCalendars(cx context.Context, q dbQuerier, userID string) error {
	lost, err := store.CalendarMembersFlagged(cx, q, userID, calPermSuperOwner, calFlagLostAccess)
	if err != nil {
		return err
	}
	for _, m := range lost {
		if err := notifyCalendarUsers(cx, q, m.CalendarID, userEventCalendarMember, calActionDelete, m.ID); err != nil {
			return err
		}
		if err := deleteCalendarMemberRows(cx, q, m.ID); err != nil {
			return err
		}
		left, err := store.CountUserCalendarMembers(cx, q, m.CalendarID, userID)
		if err != nil {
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
var calendarMemberDeleteHooks []func(cx context.Context, q dbQuerier, memberID string) error

// deleteCalendarMemberRows deletes a member and the rows that name it.
func deleteCalendarMemberRows(cx context.Context, q dbQuerier, memberID string) error {
	for _, h := range calendarMemberDeleteHooks {
		if err := h(cx, q, memberID); err != nil {
			return err
		}
	}
	return store.DeleteCalendarMemberRows(cx, q, memberID)
}

// Default settings of a member for a calendar (calendar_settings).
const calDefaultEventDuration = 60

// The default reminders of a new calendar member: a device reminder 15
// minutes before a timed event, and 15 hours before (09:00 the day before) a
// full-day one. The web client's DEFAULT_PART_DAY_NOTIFICATIONS and
// DEFAULT_FULL_DAY_NOTIFICATIONS (packages/calendar/alarms/notificationDefaults.ts)
// add an email reminder to each, but this server sends no reminder emails and
// the web apps offer none (web/scripts/minimal.mjs, "email reminders"): with
// one in the defaults, every new event showed a reminder row with a blank type.
// The client applies the defaults only when the field is missing, so the
// server must send them. The column defaults are the same (store migration
// 20261230000000_calendar_device_reminders).
const (
	calDefaultPartDayNotifications = `[{"Type":1,"Trigger":"-PT15M"}]`
	calDefaultFullDayNotifications = `[{"Type":1,"Trigger":"-PT15H"}]`
)

// insertCalendarSettings gives a member a settings row with the defaults.
func insertCalendarSettings(cx context.Context, q store.Querier, id, memberID, calendarID string) error {
	return store.AddCalendarSettings(cx, q, id, memberID, calendarID, calDefaultPartDayNotifications, calDefaultFullDayNotifications)
}

// calendarSettingsJSON is a member's settings for a calendar
// (CalendarSettings). A member without a row has the defaults.
func calendarSettingsJSON(cx context.Context, q store.Querier, m *calMember) (J, error) {
	st, err := store.GetCalendarSettings(cx, q, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		st = store.CalendarSettings{EventDuration: calDefaultEventDuration, PartDay: calDefaultPartDayNotifications,
			FullDay: calDefaultFullDayNotifications, MakesUserBusy: 1}
	} else if err != nil {
		return nil, err
	}
	return J{"ID": st.ID, "CalendarID": m.CalendarID, "DefaultEventDuration": st.EventDuration,
		"DefaultPartDayNotifications": json.RawMessage(st.PartDay), "DefaultFullDayNotifications": json.RawMessage(st.FullDay),
		"MakesUserBusy": st.MakesUserBusy}, nil
}

// ensureCalendarSettings gives a member a settings row with the defaults
// when it has none, and returns its ID.
func ensureCalendarSettings(cx context.Context, q store.Querier, m *calMember) (string, error) {
	st, err := store.GetCalendarSettings(cx, q, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		st.ID = store.NewID()
		err = insertCalendarSettings(cx, q, st.ID, m.ID, m.CalendarID)
	}
	return st.ID, err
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
	var ch store.CalendarSettingsChange
	if d := req.DefaultEventDuration; d != nil {
		if *d <= 0 || *d > 24*60 {
			return nil, errf(422, codeInvalidValue, "Invalid event duration")
		}
		ch.EventDuration = d
	}
	for _, f := range []struct {
		to   **string
		list *[]calendarNotification
	}{{&ch.PartDay, req.DefaultPartDayNotifications}, {&ch.FullDay, req.DefaultFullDayNotifications}} {
		if f.list == nil {
			continue
		}
		stored, err := checkNotifications(*f.list)
		if err != nil {
			return nil, err
		}
		*f.to = &stored
	}
	if b := req.MakesUserBusy; b != nil {
		if *b != 0 && *b != 1 {
			return nil, errf(422, codeInvalidValue, "Invalid MakesUserBusy")
		}
		ch.MakesUserBusy = b
	}
	var out J
	cx := c.Context()
	err := s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		m, err := c.calendarMember(tx, calID, 0)
		if err != nil {
			return err
		}
		id, err := ensureCalendarSettings(cx, tx, m)
		if err != nil {
			return err
		}
		// New default reminders change the alarms of the member's events
		// that have none of their own.
		var alarms *alarmTracker
		if req.DefaultPartDayNotifications != nil || req.DefaultFullDayNotifications != nil {
			if alarms, err = trackCalendarAlarms(c.Context(), tx, calID, m.ID); err != nil {
				return err
			}
		}
		if !ch.Empty() {
			if err := store.UpdateCalendarSettings(cx, tx, id, ch); err != nil {
				return err
			}
			if err := addCalendarModelEvent(cx, tx, calID, calModelSettings, id, calActionUpdate, m.ID); err != nil {
				return err
			}
		}
		if err := alarms.flush(c.Context(), tx); err != nil {
			return err
		}
		out, err = calendarSettingsJSON(cx, tx, m)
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
var calendarUpdateOtherMember func(c *ctx, q dbQuerier, caller, target *calMember, body map[string]json.RawMessage) (J, error)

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
	cx := c.Context()
	err := s.st.TxContext(store.WithLocks(cx, requestLocks(c)...), func(tx *sql.Tx) error {
		caller, err := c.calendarMember(tx, calID, 0)
		if err != nil {
			return err
		}
		target, err := store.CalendarMemberIn(cx, tx, calID, memberID)
		if err != nil {
			return apiNotFound(err)
		}
		if target.UserID == c.userID {
			out, err = updateOwnCalendarMember(cx, tx, target, body)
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
func updateOwnCalendarMember(cx context.Context, q dbQuerier, m *calMember, body map[string]json.RawMessage) (J, error) {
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
	if err := store.UpdateCalendarMemberLook(cx, q, m); err != nil {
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
func ensureDefaultCalendar(cx context.Context, q dbQuerier, userID string) error {
	set, err := calendarUserSettingsJSON(cx, q, userID)
	if err != nil {
		return err
	}
	cur, _ := set["DefaultCalendarID"].(string)
	if cur != "" {
		if ok, err := store.OwnsPersonalCalendar(cx, q, userID, cur); err != nil {
			return err
		} else if ok {
			return nil
		}
	}
	var next any
	id, err := store.OldestPersonalCalendar(cx, q, userID)
	switch {
	case errors.Is(err, store.ErrNotFound):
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
	if err := store.PutCalendarUserSettings(cx, q, userID, string(b)); err != nil {
		return err
	}
	return addCalendarUserEvent(q, userID, userEventCalendarUserSettings, calActionUpdate, userID)
}
