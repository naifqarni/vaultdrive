package server

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/hablullah/go-hijri"
	"github.com/rickar/cal/v2"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Holidays calendars ("Add public holidays"; docs/calendar.md, "Holidays").
//
// Proton publishes one holidays calendar per country and language and lets
// accounts join it. Here each account that joins gets a calendar of its own
// (type 2, CALENDAR_TYPE.HOLIDAYS), which the server keeps filled the way it
// keeps a calendar from a URL (calendar_subscriptions.go), from holidays it
// computes: the previous year, this one and the next two.
//
// The directory (GET /calendar/v1/directory?Type=2) is the caller's own. A
// country the caller has joined is listed with their calendar's ID, so the
// app knows it is there; any other carries an offer: the ID the calendar
// will have, its passphrase, and the session key of the passphrase's data
// packet. Joining (POST .../invitations/{addressID}/join) brings the key
// packet of that session key, encrypted to the caller's address key, and
// the caller's signature of the passphrase; the server makes the calendar,
// its key locked with the passphrase, and the member's copy of the
// passphrase, exactly as a calendar the app sets up itself.

const (
	calTypeHolidays = 2 // CALENDAR_TYPE.HOLIDAYS

	holidayURLPrefix = "holidays:"
	// holidayStamp is the DTSTAMP of every holiday, so that a sync finds an
	// unchanged holiday unchanged.
	holidayStamp = "20260101T000000Z"
)

type holiday struct {
	Date time.Time // a day, at 00:00 UTC
	Name string
	Days int // how many days it lasts
}

// holidayCountry is one entry of the directory: a country, in one language.
type holidayCountry struct {
	Code, Country, Language, LanguageCode string
	Timezones                             []string
	Holidays                              func(year int) []holiday
}

func (h holidayCountry) entry() string { return h.Code + ":" + h.LanguageCode }

// listHolidays turns a holiday list of github.com/rickar/cal into a
// holidayCountry's Holidays.
func listHolidays(list []*cal.Holiday) func(int) []holiday {
	return func(year int) []holiday {
		var out []holiday
		for _, h := range list {
			actual, _ := h.Calc(year)
			if actual.IsZero() || actual.Year() != year {
				continue
			}
			out = append(out, holiday{Date: time.Date(actual.Year(), actual.Month(), actual.Day(), 0, 0, 0, 0, time.UTC), Name: h.Name, Days: 1})
		}
		return out
	}
}

// ---- Saudi Arabia ----

type saudiDay struct {
	en, ar     string
	month, day int64 // Umm al-Qura month and day; 0 for a Gregorian date
	gMonth     time.Month
	gDay       int
	from       int // first Gregorian year
	days       int
}

var saudiDays = []saudiDay{
	{en: "Founding Day", ar: "يوم التأسيس", gMonth: time.February, gDay: 22, from: 2022, days: 1},
	{en: "Saudi National Day", ar: "اليوم الوطني", gMonth: time.September, gDay: 23, days: 1},
	{en: "First day of Ramadan", ar: "بداية شهر رمضان", month: 9, day: 1, days: 1},
	{en: "Eid al-Fitr", ar: "عيد الفطر", month: 10, day: 1, days: 3},
	{en: "Day of Arafah", ar: "يوم عرفة", month: 12, day: 9, days: 1},
	{en: "Eid al-Adha", ar: "عيد الأضحى", month: 12, day: 10, days: 3},
	{en: "Islamic New Year", ar: "رأس السنة الهجرية", month: 1, day: 1, days: 1},
}

func saudiHolidaysIn(year int, arabic bool) []holiday {
	var out []holiday
	name := func(d saudiDay) string {
		if arabic {
			return d.ar
		}
		return d.en
	}
	first, err1 := hijri.CreateUmmAlQuraDate(time.Date(year, 1, 1, 12, 0, 0, 0, time.UTC))
	last, err2 := hijri.CreateUmmAlQuraDate(time.Date(year, 12, 31, 12, 0, 0, 0, time.UTC))
	for _, d := range saudiDays {
		if d.month == 0 {
			if year >= d.from {
				out = append(out, holiday{Date: time.Date(year, d.gMonth, d.gDay, 0, 0, 0, 0, time.UTC), Name: name(d), Days: d.days})
			}
			continue
		}
		if err1 != nil || err2 != nil {
			continue
		}
		for hy := first.Year; hy <= last.Year; hy++ {
			g := hijri.UmmAlQuraDate{Year: hy, Month: d.month, Day: d.day}.ToGregorian()
			if g.Year() == year {
				out = append(out, holiday{Date: time.Date(g.Year(), g.Month(), g.Day(), 0, 0, 0, 0, time.UTC), Name: name(d), Days: d.days})
			}
		}
	}
	return out
}

var saudiHolidays = []holidayCountry{
	{Code: "SA", Country: "Saudi Arabia", Language: "العربية", LanguageCode: "ar", Timezones: []string{"Asia/Riyadh"},
		Holidays: func(y int) []holiday { return saudiHolidaysIn(y, true) }},
	{Code: "SA", Country: "Saudi Arabia", Language: "English", LanguageCode: "en", Timezones: []string{"Asia/Riyadh"},
		Holidays: func(y int) []holiday { return saudiHolidaysIn(y, false) }},
}

func holidayCountryByEntry(entry string) (holidayCountry, bool) {
	for _, h := range holidayCountries {
		if h.entry() == entry {
			return h, true
		}
	}
	return holidayCountry{}, false
}

// holidayFeed writes the iCalendar text of a holidays calendar.
func holidayFeed(entry string, now time.Time) ([]byte, bool) {
	h, ok := holidayCountryByEntry(entry)
	if !ok {
		return nil, false
	}
	var b strings.Builder
	for _, l := range []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//vaultdrive//Holidays//EN"} {
		writeFolded(&b, l)
	}
	seen := map[string]int{}
	for y := now.Year() - 1; y <= now.Year()+2; y++ {
		days := h.Holidays(y)
		sort.SliceStable(days, func(i, j int) bool { return days[i].Date.Before(days[j].Date) })
		for _, d := range days {
			day := d.Date.Format("20060102")
			uid := fmt.Sprintf("%s-%s-%s", strings.ToLower(h.Code), h.LanguageCode, day)
			seen[uid]++
			if n := seen[uid]; n > 1 {
				uid += fmt.Sprintf("-%d", n)
			}
			days := max(d.Days, 1)
			for _, l := range []string{"BEGIN:VEVENT", "UID:" + uid + "@holidays", "DTSTAMP:" + holidayStamp,
				"DTSTART;VALUE=DATE:" + day, "DTEND;VALUE=DATE:" + d.Date.AddDate(0, 0, days).Format("20060102"),
				"SUMMARY:" + icsEscape(d.Name), "TRANSP:TRANSPARENT", "END:VEVENT"} {
				writeFolded(&b, l)
			}
		}
	}
	writeFolded(&b, "END:VCALENDAR")
	return []byte(b.String()), true
}

// ---- Directory and joining ----

func (s *Server) calendarHolidayRoutes() {
	s.handle("GET /calendar/v1/directory", true, s.calendarDirectory)
	s.handle("POST /calendar/v1/{calendarID}/invitations/{addressID}/join", true, s.joinHolidaysCalendar)
	s.handle("DELETE /calendar/v1/{calendarID}/managed", true, s.leaveHolidaysCalendar)
}

func randomB64(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// calendarDirectory lists the holidays calendars the caller can add; other
// directory types are empty.
func (s *Server) calendarDirectory(c *ctx) (J, error) {
	if c.r.URL.Query().Get("Type") != "2" {
		return J{"Calendars": []J{}}, nil
	}
	var out []J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		out = nil
		joined := map[string]string{}
		rows, err := tx.Query(`SELECT s.url, s.calendar_id FROM calendar_subscriptions s JOIN calendars c ON c.id=s.calendar_id
			WHERE c.owner_user_id=? AND c.type=?`, c.userID, calTypeHolidays)
		if err != nil {
			return err
		}
		for rows.Next() {
			var u, id string
			if err := rows.Scan(&u, &id); err != nil {
				rows.Close()
				return err
			}
			joined[strings.TrimPrefix(u, holidayURLPrefix)] = id
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		offers := map[string][3]string{}
		rows, err = tx.Query(`SELECT entry, calendar_id, passphrase, session_key FROM calendar_holiday_offers WHERE user_id=?`, c.userID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e, id, p, k string
			if err := rows.Scan(&e, &id, &p, &k); err != nil {
				rows.Close()
				return err
			}
			offers[e] = [3]string{id, p, k}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, h := range holidayCountries {
			o, ok := offers[h.entry()]
			if !ok {
				pass, err := randomB64(32)
				if err != nil {
					return err
				}
				key, err := randomB64(32)
				if err != nil {
					return err
				}
				o = [3]string{store.NewID(), pass, key}
				if _, err := tx.Exec(`INSERT INTO calendar_holiday_offers(user_id,entry,calendar_id,passphrase,session_key,created) VALUES(?,?,?,?,?,?)`,
					c.userID, h.entry(), o[0], o[1], o[2], store.Now()); err != nil {
					return err
				}
			}
			id := o[0]
			if j, ok := joined[h.entry()]; ok {
				id = j
			}
			out = append(out, J{"CalendarID": id, "Country": h.Country, "CountryCode": h.Code, "Hidden": false,
				"Language": h.Language, "LanguageCode": h.LanguageCode, "Passphrase": o[1],
				"SessionKey": J{"Key": o[2], "Algorithm": "aes256"}, "Timezones": h.Timezones})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return J{"Calendars": out}, nil
}

type joinHolidaysRequest struct {
	PassphraseKeyPacket         string
	Signature                   string
	Color                       string
	DefaultFullDayNotifications *[]calendarNotification
	Priority                    *int
}

var errNoHolidayOffer = errf(http.StatusUnprocessableEntity, codeNotExists, "This holidays calendar does not exist")

func (s *Server) joinHolidaysCalendar(c *ctx) (J, error) {
	calID, addressID := c.r.PathValue("calendarID"), c.r.PathValue("addressID")
	var req joinHolidaysRequest
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.PassphraseKeyPacket == "" || req.Signature == "" {
		return nil, errBadInput
	}
	notif := "[]"
	if req.DefaultFullDayNotifications != nil {
		n, err := checkNotifications(*req.DefaultFullDayNotifications)
		if err != nil {
			return nil, err
		}
		notif = n
	}
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		var entry, pass, sessionKey string
		err := tx.QueryRow(`SELECT entry, passphrase, session_key FROM calendar_holiday_offers WHERE user_id=? AND calendar_id=?`,
			c.userID, calID).Scan(&entry, &pass, &sessionKey)
		if errors.Is(err, sql.ErrNoRows) {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_members WHERE calendar_id=? AND user_id=?`, calID, c.userID).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "You already added this holidays calendar")
			}
			return errNoHolidayOffer
		}
		if err != nil {
			return err
		}
		h, ok := holidayCountryByEntry(entry)
		if !ok {
			return errNoHolidayOffer
		}
		var already int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_subscriptions s JOIN calendars c ON c.id=s.calendar_id
			WHERE c.owner_user_id=? AND s.url=?`, c.userID, holidayURLPrefix+entry).Scan(&already); err != nil {
			return err
		}
		if already > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "You already added this holidays calendar")
		}
		email, err := userAddressEmail(c.Context(), tx, c.userID, addressID)
		if err != nil {
			return err
		}
		var owned int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM calendars WHERE owner_user_id=?`, c.userID).Scan(&owned); err != nil {
			return err
		}
		if owned >= maxCalendarsPerUser {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You have reached the maximum number of calendars")
		}
		// The member's copy of the passphrase: the caller's key packet
		// joined to the passphrase encrypted with the offered session key.
		skBytes, err := base64.StdEncoding.DecodeString(sessionKey)
		if err != nil {
			return err
		}
		sk := crypto.NewSessionKeyFromToken(skBytes, "aes256")
		data, err := sk.Encrypt(crypto.NewPlainMessageFromString(pass))
		if err != nil {
			return err
		}
		armored, err := armoredSplit(req.PassphraseKeyPacket, base64.StdEncoding.EncodeToString(data))
		if err != nil {
			return err
		}
		// The calendar key, locked with the passphrase, as the app makes one.
		key, err := crypto.GenerateKey("Calendar key", "", "x25519", 0)
		if err != nil {
			return err
		}
		locked, err := key.Lock([]byte(pass))
		if err != nil {
			return err
		}
		lockedArmored, err := locked.Armor()
		if err != nil {
			return err
		}
		key.ClearPrivateParams()

		memberID, passID, keyID, now := store.NewID(), store.NewID(), store.NewID(), store.Now()
		priority := 0
		if req.Priority != nil {
			priority = *req.Priority
		} else if err := tx.QueryRow(`SELECT COALESCE(MAX(priority),0)+1 FROM calendar_members WHERE user_id=?`, c.userID).Scan(&priority); err != nil {
			return err
		}
		color := req.Color
		if color == "" {
			color = "#8080FF"
		}
		name := "Holidays in " + h.Country
		if h.LanguageCode == "ar" {
			name = "العطل الرسمية في " + "السعودية"
		}
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT INTO calendars(id,owner_user_id,type,created) VALUES(?,?,?,?)`, []any{calID, c.userID, calTypeHolidays, now}},
			{`INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,name,description,color,display,priority,flags,created)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, []any{memberID, calID, c.userID, addressID, email, calPermOwns, name, "", color, 1, priority, calFlagActive, now}},
			// Holidays are full-day events: no part-day reminders, and only
			// the full-day ones the client asked for (not the column defaults).
			{`INSERT INTO calendar_settings(id,member_id,calendar_id,default_part_day_notifications,default_full_day_notifications,makes_user_busy) VALUES(?,?,?,'[]',?,0)`,
				[]any{store.NewID(), memberID, calID, notif}},
			{`INSERT INTO calendar_passphrases(id,calendar_id,flags,created) VALUES(?,?,?,?)`, []any{passID, calID, calFlagActive, now}},
			{`INSERT INTO calendar_member_passphrases(passphrase_id,member_id,passphrase,signature) VALUES(?,?,?,?)`,
				[]any{passID, memberID, armored, req.Signature}},
			{`INSERT INTO calendar_keys(id,calendar_id,passphrase_id,private_key,flags,created) VALUES(?,?,?,?,?,?)`,
				[]any{keyID, calID, passID, lockedArmored, calKeyActive | calKeyPrimary, now}},
			{`INSERT INTO calendar_subscriptions(calendar_id,url,status,create_time) VALUES(?,?,?,?)`,
				[]any{calID, holidayURLPrefix + entry, subSyncing, now}},
			{`DELETE FROM calendar_holiday_offers WHERE user_id=? AND calendar_id=?`, []any{c.userID, calID}},
		}
		for _, st := range stmts {
			if _, err := tx.Exec(st.q, st.args...); err != nil {
				return err
			}
		}
		if err := addCalendarUserEvent(tx, c.userID, userEventCalendar, calActionCreate, calID); err != nil {
			return err
		}
		set, err := calendarSettingsJSON(c.Context(), tx, &calMember{ID: memberID, CalendarID: calID})
		if err != nil {
			return err
		}
		out = J{"Calendar": J{"ID": calID, "Type": calTypeHolidays}, "CalendarSettings": set}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.kickCalendarSubscription(calID)
	return out, nil
}

// leaveHolidaysCalendar removes a holidays calendar of the caller's, without
// the password the deletion of other calendars asks for.
func (s *Server) leaveHolidaysCalendar(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermSuperOwner); err != nil {
			return err
		}
		var typ int
		if err := tx.QueryRow(`SELECT type FROM calendars WHERE id=?`, calID).Scan(&typ); err != nil {
			return err
		}
		if typ != calTypeHolidays {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only holidays calendars can be removed this way")
		}
		if err := notifyCalendarUsers(c.Context(), tx, calID, userEventCalendar, calActionDelete, calID); err != nil {
			return err
		}
		return deleteCalendarRows(c.Context(), tx, calID)
	})
	return nil, err
}
