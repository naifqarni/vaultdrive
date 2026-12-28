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
		subs, err := store.OwnedSubscriptionURLs(c.Context(), tx, c.userID, calTypeHolidays)
		if err != nil {
			return err
		}
		for id, u := range subs {
			joined[strings.TrimPrefix(u, holidayURLPrefix)] = id
		}
		offers, err := store.HolidayOffers(c.Context(), tx, c.userID)
		if err != nil {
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
				o = store.HolidayOffer{Entry: h.entry(), CalendarID: store.NewID(), Passphrase: pass, SessionKey: key}
				if err := store.AddHolidayOffer(c.Context(), tx, c.userID, o, store.Now()); err != nil {
					return err
				}
			}
			id := o.CalendarID
			if j, ok := joined[h.entry()]; ok {
				id = j
			}
			out = append(out, J{"CalendarID": id, "Country": h.Country, "CountryCode": h.Code, "Hidden": false,
				"Language": h.Language, "LanguageCode": h.LanguageCode, "Passphrase": o.Passphrase,
				"SessionKey": J{"Key": o.SessionKey, "Algorithm": "aes256"}, "Timezones": h.Timezones})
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
		offer, err := store.HolidayOfferFor(c.Context(), tx, c.userID, calID)
		if errors.Is(err, store.ErrNotFound) {
			n, err := store.CountUserCalendarMembers(c.Context(), tx, calID, c.userID)
			if err != nil {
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
		entry, pass, sessionKey := offer.Entry, offer.Passphrase, offer.SessionKey
		h, ok := holidayCountryByEntry(entry)
		if !ok {
			return errNoHolidayOffer
		}
		already, err := store.OwnsSubscriptionTo(c.Context(), tx, c.userID, holidayURLPrefix+entry)
		if err != nil {
			return err
		}
		if already {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "You already added this holidays calendar")
		}
		email, err := userAddressEmail(c.Context(), tx, c.userID, addressID)
		if err != nil {
			return err
		}
		owned, err := store.CountOwnedCalendars(c.Context(), tx, c.userID)
		if err != nil {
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
		var priority int
		if req.Priority != nil {
			priority = *req.Priority
		} else if priority, err = store.NextCalendarPriority(c.Context(), tx, c.userID); err != nil {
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
		cx := c.Context()
		if err := store.AddCalendar(cx, tx, calID, c.userID, calTypeHolidays, now); err != nil {
			return err
		}
		if err := store.AddCalendarMember(cx, tx, store.CalendarMember{ID: memberID, CalendarID: calID, UserID: c.userID, AddressID: addressID,
			Email: email, Permissions: calPermOwns, Name: name, Color: color, Display: 1, Priority: priority, Flags: calFlagActive}, now); err != nil {
			return err
		}
		// Holidays are full-day events: no part-day reminders, and only
		// the full-day ones the client asked for (not the column defaults).
		if err := store.AddQuietCalendarSettings(cx, tx, store.NewID(), memberID, calID, "[]", notif); err != nil {
			return err
		}
		if err := store.AddCalendarPassphrase(cx, tx, passID, calID, calFlagActive, now); err != nil {
			return err
		}
		if err := store.AddMemberPassphrase(cx, tx, passID, memberID, armored, req.Signature); err != nil {
			return err
		}
		if err := store.AddCalendarKey(cx, tx, store.CalendarKey{ID: keyID, CalendarID: calID, PassphraseID: passID,
			PrivateKey: lockedArmored, Flags: calKeyActive | calKeyPrimary}, now); err != nil {
			return err
		}
		if err := store.AddCalendarSubscription(cx, tx, calID, holidayURLPrefix+entry, subSyncing, now); err != nil {
			return err
		}
		if err := store.DeleteHolidayOffer(cx, tx, c.userID, calID); err != nil {
			return err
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
		typ, err := store.CalendarType(c.Context(), tx, calID)
		if err != nil {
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
