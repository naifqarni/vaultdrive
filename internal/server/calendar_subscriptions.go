package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Calendars subscribed by URL ("Add calendar from URL"; docs/calendar.md,
// "Subscriptions"; migration 20261211170737_calendar_subscriptions.sql).
//
// The app creates the calendar with its URL (POST /calendar/v1, type 1) and
// sets up its key like any other. The server then fetches the feed, now and
// every few hours, and writes its events into the calendar the way the app
// writes its own, encrypted to the calendar key: each event's times in a
// cleartext card (CALENDAR_CARD_TYPE.CLEAR_TEXT, which the app reads
// without a signature to check), its title, description and place in an
// encrypted card (ENCRYPTED). The server reads the feed in the clear, as
// Proton's does; it keeps only what the calendar key opens.
//
// A feed on this server (a public link, calendar_links.go) is read in
// process, without a request over the network. Others are fetched over
// HTTP(S) from public addresses only, unless Config.CalendarFetchPrivate.

const (
	calTypeSubscription = 1 // CALENDAR_TYPE.SUBSCRIPTION

	// CALENDAR_SUBSCRIPTION_STATUS
	subOK            = 0
	subInvalidICS    = 2
	subTooBig        = 6
	subSyncing       = 7
	subHTTPGeneric   = 20
	subHTTPBad       = 21
	subHTTPAuth      = 22
	subHTTPForbidden = 23
	subHTTPNotFound  = 24
	subHTTPServer    = 25
	subHTTPTimeout   = 26
	subInternalGone  = 27

	maxSubscriptionBytes  = 10 << 20
	maxSubscriptionEvents = 5000
	subscriptionEvery     = 3 * time.Hour
	subscriptionRetry     = time.Hour
	subscriptionClaim     = 10 * time.Minute
)

var errSubscriptionURL = errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid URL")

func (s *Server) calendarSubscriptionRoutes() {
	s.handle("POST /calendar/v1/subscription/validate", true, s.validateCalendarSubscription)
	s.handle("GET /calendar/v1/{calendarID}/subscription", true, s.getCalendarSubscription)
}

func init() {
	calendarModelEventObjects[calModelSubscription] = struct {
		Field string
		JSON  func(cx context.Context, q dbQuerier, m *calMember, objectID string) (J, error)
	}{"CalendarSubscriptions", func(cx context.Context, q dbQuerier, m *calMember, id string) (J, error) {
		sub, err := calendarSubscriptionJSON(q, id)
		if err != nil {
			return nil, err
		}
		return J{"CalendarSubscription": sub}, nil
	}}
	calendarDeleteHooks = append(calendarDeleteHooks, func(cx context.Context, q dbQuerier, calendarID string) error {
		if _, err := q.Exec(`DELETE FROM calendar_subscription_events WHERE calendar_id=?`, calendarID); err != nil {
			return err
		}
		_, err := q.Exec(`DELETE FROM calendar_subscriptions WHERE calendar_id=?`, calendarID)
		return err
	})
}

// normalizeSubscriptionURL checks a feed address: http(s) or webcal(s),
// with a host and no credentials.
func normalizeSubscriptionURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 2048 {
		return "", errSubscriptionURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", errSubscriptionURL
	}
	switch strings.ToLower(u.Scheme) {
	case "webcal":
		u.Scheme = "https"
	case "webcals":
		u.Scheme = "https"
	case "http", "https":
		u.Scheme = strings.ToLower(u.Scheme)
	default:
		return "", errSubscriptionURL
	}
	u.Fragment = ""
	return u.String(), nil
}

func addCalendarSubscription(q dbQuerier, calID, feedURL string, now int64) error {
	if _, err := q.Exec(`INSERT INTO calendar_subscriptions(calendar_id,url,status,create_time) VALUES(?,?,?,?)`,
		calID, feedURL, subSyncing, now); err != nil {
		return err
	}
	return addCalendarModelEvent(context.TODO(), q, calID, calModelSubscription, calID, calActionCreate, "")
}

func calendarSubscriptionJSON(q querier, calID string) (J, error) {
	var feedURL string
	var status int
	var created, updated int64
	err := q.QueryRow(`SELECT url, status, create_time, last_update_time FROM calendar_subscriptions WHERE calendar_id=?`, calID).
		Scan(&feedURL, &status, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	return J{"CalendarID": calID, "CreateTime": created, "LastUpdateTime": updated, "Status": status, "URL": feedURL}, nil
}

func (s *Server) getCalendarSubscription(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, 0); err != nil {
		return nil, err
	}
	sub, err := calendarSubscriptionJSON(c.db(), calID)
	if err != nil {
		return nil, err
	}
	return J{"CalendarSubscription": sub}, nil
}

// validateCalendarSubscription fetches a feed before the app makes a
// calendar of it: Mode 0 only downloads it, 1 (the default) also parses it.
func (s *Server) validateCalendarSubscription(c *ctx) (J, error) {
	var req struct {
		URL  string
		Mode *int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	u, err := normalizeSubscriptionURL(req.URL)
	if err != nil {
		return nil, err
	}
	if !allowValidate(c.userID, time.Now()) {
		return nil, errf(http.StatusTooManyRequests, codeTooManyAttempts, "Too many calendar checks; try again in a few minutes")
	}
	body, status := s.fetchCalendarFeed(c.Context(), u)
	if status == subOK && (req.Mode == nil || *req.Mode != 0) {
		if _, err := parseFeed(body); err != nil {
			status = subInvalidICS
		}
	}
	return J{"ValidationResult": J{"Result": status}}, nil
}

// ---- Fetching ----

// feedFetchSlots caps the feeds fetched at once over the network.
var feedFetchSlots = make(chan struct{}, 8)

// calendarLinkExists reports whether a public link ID is one of this
// server's, whose feed is then read in process. A feed of another server
// with the same shape of URL is fetched.
func (s *Server) calendarLinkExists(ctx context.Context, urlID string) bool {
	var n int
	err := s.st.SystemQ("outbound check: is the address one of our own calendar links").QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_urls WHERE id=?`, urlID).Scan(&n)
	return err == nil && n > 0
}

// validateLimit is how many feeds one account may check in validateWindow.
const (
	validateLimit  = 20
	validateWindow = 10 * time.Minute
)

var validateTries = struct {
	sync.Mutex
	m map[string][]time.Time
}{m: map[string][]time.Time{}}

// allowValidate keeps one account from making the server fetch outside
// addresses in a loop.
func allowValidate(userID string, now time.Time) bool {
	validateTries.Lock()
	defer validateTries.Unlock()
	recent := validateTries.m[userID][:0]
	for _, t := range validateTries.m[userID] {
		if now.Sub(t) < validateWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) >= validateLimit {
		validateTries.m[userID] = recent
		return false
	}
	validateTries.m[userID] = append(recent, now)
	if len(validateTries.m) > 10000 {
		for k, v := range validateTries.m {
			if len(v) == 0 || now.Sub(v[len(v)-1]) >= validateWindow {
				delete(validateTries.m, k)
			}
		}
	}
	return true
}

func (s *Server) calendarFeedClient() *http.Client {
	guard := publicAddr
	if s.cfg.CalendarFetchPrivate {
		guard = nil
	}
	cl := outboundClient(guard)
	cl.Timeout = 30 * time.Second
	cl.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		// A feed fetched over https stays on https.
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("redirect from https to " + req.URL.Scheme)
		}
		return nil
	}
	return cl
}

// fetchCalendarFeed downloads a feed and returns it with
// CALENDAR_SUBSCRIPTION_STATUS OK, or the status that says what failed.
func (s *Server) fetchCalendarFeed(ctx context.Context, feedURL string) ([]byte, int) {
	if entry, ok := strings.CutPrefix(feedURL, holidayURLPrefix); ok {
		body, ok := holidayFeed(entry, time.Now())
		if !ok {
			return nil, subInternalGone
		}
		return body, subOK
	}
	u, err := url.Parse(feedURL)
	if err != nil {
		return nil, subHTTPBad
	}
	path := strings.TrimPrefix(u.Path, "/api")
	if m := reCalendarFeed.FindStringSubmatch(path); m != nil && s.calendarLinkExists(ctx, m[1]) {
		// A public link of this server, read in process.
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
		if err == nil {
			body, err := s.calendarFeedICS(r, m[1])
			switch {
			case err == nil:
				return body, subOK
			case errors.Is(err, errCalendarLink):
				return nil, subInternalGone
			}
		}
	}
	// At most a few fetches at once, server-wide.
	select {
	case feedFetchSlots <- struct{}{}:
		defer func() { <-feedFetchSlots }()
	case <-ctx.Done():
		return nil, subHTTPTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, subHTTPBad
	}
	req.Header.Set("Accept", "text/calendar, */*;q=0.5")
	req.Header.Set("User-Agent", "vaultdrive-calendar/1.0")
	res, err := s.calendarFeedClient().Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() || errors.Is(err, context.DeadlineExceeded) {
			return nil, subHTTPTimeout
		}
		return nil, subHTTPGeneric
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return nil, subHTTPAuth
	case res.StatusCode == http.StatusForbidden:
		return nil, subHTTPForbidden
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return nil, subHTTPNotFound
	case res.StatusCode >= 500:
		return nil, subHTTPServer
	case res.StatusCode >= 400:
		return nil, subHTTPBad
	case res.StatusCode != http.StatusOK:
		return nil, subHTTPGeneric
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxSubscriptionBytes+1))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, subHTTPTimeout
		}
		return nil, subHTTPGeneric
	}
	if len(body) > maxSubscriptionBytes {
		return nil, subTooBig
	}
	return body, subOK
}

// ---- Parsing ----

// feedItem is one VEVENT of a feed, split into the parts the app keeps: the
// shared cleartext card, the shared encrypted card, and the calendar's
// cleartext card (empty when the event has no STATUS or TRANSP).
type feedItem struct {
	Key                               string // UID and RECURRENCE-ID
	SharedClear, Secret, CalendarCard string
}

var (
	sharedClearProps = map[string]bool{"UID": true, "DTSTAMP": true, "DTSTART": true, "DTEND": true, "RECURRENCE-ID": true,
		"RRULE": true, "EXDATE": true, "SEQUENCE": true}
	sharedSecretProps = map[string]bool{"CREATED": true, "DESCRIPTION": true, "SUMMARY": true, "LOCATION": true}
	calendarClear     = map[string]bool{"STATUS": true, "TRANSP": true}
	timeProps         = map[string]bool{"DTSTART": true, "DTEND": true, "RECURRENCE-ID": true, "EXDATE": true}
	// reIANA finds an IANA zone name inside a TZID such as
	// "/mozilla.org/20050126_1/Europe/Paris" or "(UTC+01:00) Europe/Paris".
	reIANA = regexp.MustCompile(`([A-Za-z]+(?:/[A-Za-z0-9_+\-]+){1,2})$`)
)

// feedZone resolves a feed's TZID to an IANA zone, or "" when it cannot.
func feedZone(tzid string) string {
	tzid = strings.Trim(strings.TrimSpace(tzid), `"`)
	if tzid == "" {
		return ""
	}
	if _, err := time.LoadLocation(strings.TrimPrefix(tzid, "/")); err == nil && !strings.EqualFold(tzid, "Local") {
		return strings.TrimPrefix(tzid, "/")
	}
	if z, ok := windowsZones[tzid]; ok {
		return z
	}
	if m := reIANA.FindStringSubmatch(tzid); m != nil {
		if _, err := time.LoadLocation(m[1]); err == nil {
			return m[1]
		}
	}
	return ""
}

// windowsZones are the Windows names Outlook and Exchange feeds use most.
var windowsZones = map[string]string{
	"UTC": "UTC", "GMT Standard Time": "Europe/London", "W. Europe Standard Time": "Europe/Berlin",
	"Romance Standard Time": "Europe/Paris", "Central Europe Standard Time": "Europe/Budapest",
	"E. Europe Standard Time": "Europe/Chisinau", "FLE Standard Time": "Europe/Kiev", "GTB Standard Time": "Europe/Bucharest",
	"Russian Standard Time": "Europe/Moscow", "Arab Standard Time": "Asia/Riyadh", "Arabian Standard Time": "Asia/Dubai",
	"Egypt Standard Time": "Africa/Cairo", "Israel Standard Time": "Asia/Jerusalem", "Turkey Standard Time": "Europe/Istanbul",
	"India Standard Time": "Asia/Kolkata", "China Standard Time": "Asia/Shanghai", "Tokyo Standard Time": "Asia/Tokyo",
	"Singapore Standard Time": "Asia/Singapore", "AUS Eastern Standard Time": "Australia/Sydney",
	"Eastern Standard Time": "America/New_York", "Central Standard Time": "America/Chicago",
	"Mountain Standard Time": "America/Denver", "Pacific Standard Time": "America/Los_Angeles",
	"US Mountain Standard Time": "America/Phoenix", "Alaskan Standard Time": "America/Anchorage",
	"Hawaiian Standard Time": "Pacific/Honolulu", "Atlantic Standard Time": "America/Halifax",
	"E. South America Standard Time": "America/Sao_Paulo", "SA Pacific Standard Time": "America/Bogota",
}

// feedTimeLine rewrites a date or date-time property so that the app and
// the server read it the same way: a known TZID by its IANA name, an
// unknown one as UTC.
func feedTimeLine(name string, params map[string]string, value string) (string, error) {
	vals := strings.Split(value, ",")
	date := strings.EqualFold(params["VALUE"], "DATE") || (len(strings.TrimSpace(vals[0])) == 8)
	if date {
		for _, v := range vals {
			if _, err := time.Parse("20060102", strings.TrimSpace(v)); err != nil {
				return "", errBadCard
			}
		}
		return name + ";VALUE=DATE:" + strings.Join(vals, ","), nil
	}
	tzid := params["TZID"]
	if tzid == "" {
		// UTC or floating: kept as it is.
		for _, v := range vals {
			if _, err := icsParseTime(map[string]string{}, v); err != nil {
				return "", err
			}
		}
		return name + ":" + value, nil
	}
	zone := feedZone(tzid)
	if zone == "" || zone == "UTC" {
		// UTC by name, or a zone nobody knows: read as UTC.
		out := make([]string, 0, len(vals))
		for _, v := range vals {
			t, err := time.Parse("20060102T150405", strings.TrimSuffix(strings.TrimSpace(v), "Z"))
			if err != nil {
				return "", errBadCard
			}
			out = append(out, t.Format("20060102T150405Z"))
		}
		return name + ":" + strings.Join(out, ","), nil
	}
	for _, v := range vals {
		if _, err := icsParseTime(map[string]string{"TZID": zone}, v); err != nil {
			return "", err
		}
	}
	return name + ";TZID=" + zone + ":" + value, nil
}

// reDuration reads an ISO 8601 duration (RFC 5545, 3.3.6).
var reDuration = regexp.MustCompile(`^([+-])?P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

func parseICSDuration(v string) (days int, secs int64, ok bool) {
	m := reDuration.FindStringSubmatch(strings.TrimSpace(strings.ToUpper(v)))
	if m == nil || m[1] == "-" {
		return 0, 0, false
	}
	n := func(i int) int64 { x, _ := strconv.ParseInt(m[i], 10, 64); return x }
	return int(n(2)*7 + n(3)), n(4)*3600 + n(5)*60 + n(6), true
}

// parseFeed reads the events of a feed. Events it cannot read are left
// out; a feed with no VCALENDAR is an error.
func parseFeed(body []byte) ([]feedItem, error) {
	text := string(body)
	if !strings.Contains(strings.ToUpper(text), "BEGIN:VCALENDAR") {
		return nil, errBadCard
	}
	var items []feedItem
	var cur []string
	depth, in := 0, false
	for _, line := range icsLines(text) {
		name, _, value := icsProp(line)
		switch {
		case name == "BEGIN" && strings.EqualFold(value, "VEVENT") && !in:
			in, depth, cur = true, 0, nil
			continue
		case name == "BEGIN" && in:
			depth++
			continue
		case name == "END" && in && depth > 0:
			depth--
			continue
		case name == "END" && in && strings.EqualFold(value, "VEVENT"):
			in = false
			if it, ok := feedItemFrom(cur); ok {
				items = append(items, it)
				if len(items) > maxSubscriptionEvents {
					return nil, errSubscriptionTooBig
				}
			}
			continue
		}
		if in && depth == 0 {
			cur = append(cur, line)
		}
	}
	return items, nil
}

var errSubscriptionTooBig = errors.New("too many events")

// feedItemFrom splits one VEVENT's lines into the app's cards, or reports
// it unreadable.
func feedItemFrom(lines []string) (feedItem, bool) {
	var shared, secret, cal []string
	var uid, dtstamp, recID string
	var start, end string
	var duration string
	for _, l := range lines {
		name, params, value := icsProp(l)
		if timeProps[name] {
			out, err := feedTimeLine(name, params, value)
			if err != nil {
				return feedItem{}, false
			}
			l = out
			switch name {
			case "DTSTART":
				start = out
				continue
			case "DTEND":
				end = out
				continue
			case "RECURRENCE-ID":
				recID = out[strings.IndexByte(out, ':')+1:]
			}
		}
		switch {
		case name == "UID":
			uid = value
			continue
		case name == "DTSTAMP":
			dtstamp = l
			continue
		case name == "DURATION":
			duration = value
			continue
		case sharedClearProps[name]:
			shared = append(shared, l)
		case sharedSecretProps[name]:
			secret = append(secret, l)
		case calendarClear[name]:
			cal = append(cal, l)
		}
	}
	if start == "" {
		return feedItem{}, false
	}
	if end == "" && duration != "" {
		days, secs, ok := parseICSDuration(duration)
		if !ok {
			return feedItem{}, false
		}
		nameEnd := "DTEND" + start[len("DTSTART"):strings.IndexByte(start, ':')]
		v := start[strings.IndexByte(start, ':')+1:]
		if strings.Contains(start, "VALUE=DATE") {
			t, _ := time.Parse("20060102", v)
			end = nameEnd + ":" + t.AddDate(0, 0, days).Format("20060102")
		} else {
			z := strings.HasSuffix(v, "Z")
			t, err := time.Parse("20060102T150405", strings.TrimSuffix(v, "Z"))
			if err != nil {
				return feedItem{}, false
			}
			t = t.AddDate(0, 0, days).Add(time.Duration(secs) * time.Second)
			end = nameEnd + ":" + t.Format("20060102T150405")
			if z {
				end += "Z"
			}
		}
	}
	if uid == "" {
		h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
		uid = hex.EncodeToString(h[:16]) + "@subscription"
	}
	uidLine := "UID:" + uid
	if dtstamp == "" {
		dtstamp = "DTSTAMP:" + time.Now().UTC().Format("20060102T150405Z")
	}
	head := []string{uidLine, dtstamp}
	timesLines := []string{start}
	if end != "" {
		timesLines = append(timesLines, end)
	}
	it := feedItem{
		Key:         uid + "|" + recID,
		SharedClear: feedCard(append(append(append([]string{}, head...), timesLines...), shared...)),
		Secret:      feedCard(append(append([]string{}, head...), secret...)),
	}
	if len(cal) > 0 {
		it.CalendarCard = feedCard(append(append([]string{}, head...), cal...))
	}
	// The server must read its times as it reads the app's.
	if _, err := eventMeta([]syncCard{{Type: calCardClear, Data: it.SharedClear}}, nil); err != nil {
		return feedItem{}, false
	}
	return it, true
}

// feedCard wraps VEVENT properties in a VCALENDAR as the app's cards are.
func feedCard(props []string) string {
	var b strings.Builder
	for _, l := range []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//vaultdrive//Calendar subscription//EN", "BEGIN:VEVENT"} {
		writeFolded(&b, l)
	}
	for _, p := range props {
		writeFolded(&b, p)
	}
	writeFolded(&b, "END:VEVENT")
	b.WriteString("END:VCALENDAR")
	return b.String()
}

// ---- Syncing ----

// subscriptionSync is the reason the subscription sync reads and writes
// calendars of every organization: it runs for no one request.
const subscriptionSync = "calendar subscriptions: background sync"

// kickCalendarSubscription syncs a subscribed calendar now, in the
// background; it does nothing for other calendars.
func (s *Server) kickCalendarSubscription(calID string) {
	var n int
	if err := s.st.SystemQ(subscriptionSync).QueryRow(`SELECT COUNT(*) FROM calendar_subscriptions WHERE calendar_id=?`, calID).Scan(&n); err != nil || n == 0 {
		return
	}
	go func() {
		if err := s.syncCalendarSubscription(context.Background(), calID); err != nil {
			s.log.Error("calendar subscription", "calendar", calID, "err", err)
		}
	}()
}

// RunCalendarSubscriptions syncs subscribed calendars that are due, every
// interval, until ctx ends.
func (s *Server) RunCalendarSubscriptions(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.exclusive(ctx, "calendar-subscriptions", s.syncDueSubscriptions)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) syncDueSubscriptions(ctx context.Context) {
	ctx = store.System(ctx, subscriptionSync)
	now := store.Now()
	rows, err := s.st.DB.QueryContext(ctx, `SELECT s.calendar_id, s.next_sync FROM calendar_subscriptions s
		JOIN calendars c ON c.id=s.calendar_id JOIN users u ON u.id=c.owner_user_id
		WHERE s.next_sync<=? AND u.suspended=0 ORDER BY s.next_sync LIMIT 20`, now)
	if err != nil {
		s.log.Error("calendar subscriptions", "err", err)
		return
	}
	type due struct {
		id   string
		next int64
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.next); err == nil {
			list = append(list, d)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.log.Error("calendar subscriptions", "err", err)
		return
	}
	// A few at a time, so one slow feed does not hold up the others.
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, 4)
	for _, d := range list {
		// Claimed with a compare-and-set, so two nodes never sync one twice.
		res, err := s.st.DB.ExecContext(ctx, `UPDATE calendar_subscriptions SET next_sync=? WHERE calendar_id=? AND next_sync=?`,
			now+int64(subscriptionClaim/time.Second), d.id, d.next)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n != 1 {
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func(id string) {
			defer func() { <-slots; wg.Done() }()
			if err := s.syncCalendarSubscription(ctx, id); err != nil {
				s.log.Error("calendar subscription", "calendar", id, "err", err)
			}
		}(d.id)
	}
}

// subscriptionKey is the calendar's primary key, public part, and its ID.
func subscriptionKey(q querier, calID string) (*crypto.KeyRing, string, error) {
	var id, armored string
	err := q.QueryRow(`SELECT id, private_key FROM calendar_keys WHERE calendar_id=? AND flags & ?=? ORDER BY created DESC LIMIT 1`,
		calID, calKeyPrimary, calKeyPrimary).Scan(&id, &armored)
	if err != nil {
		return nil, "", err
	}
	k, err := crypto.NewKeyFromArmored(armored)
	if err != nil {
		return nil, "", err
	}
	pub, err := k.ToPublic()
	if err != nil {
		return nil, "", err
	}
	kr, err := crypto.NewKeyRing(pub)
	return kr, id, err
}

// syncCalendarSubscription fetches a subscribed calendar's feed and brings
// its events up to date: new items are added, changed ones rewritten, gone
// ones deleted. A feed that cannot be read leaves the events as they are
// and sets the status.
func (s *Server) syncCalendarSubscription(ctx context.Context, calID string) error {
	ctx = store.System(ctx, subscriptionSync)
	var feedURL string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT url FROM calendar_subscriptions WHERE calendar_id=?`, calID).Scan(&feedURL); err != nil {
		return ignoreNoRows(err)
	}
	keys, keyID, err := subscriptionKey(s.st.SystemQ(subscriptionSync), calID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // not set up yet: the key's setup syncs it
	}
	if err != nil {
		return err
	}
	body, status := s.fetchCalendarFeed(ctx, feedURL)
	var items []feedItem
	if status == subOK {
		items, err = parseFeed(body)
		switch {
		case errors.Is(err, errSubscriptionTooBig):
			status = subTooBig
		case err != nil:
			status = subInvalidICS
		}
	}
	var author string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT m.email FROM calendar_members m JOIN calendars c ON c.id=m.calendar_id
		WHERE m.calendar_id=? AND m.user_id=c.owner_user_id LIMIT 1`, calID).Scan(&author); err != nil {
		return ignoreNoRows(err)
	}
	return s.st.TxContext(store.WithLocks(ctx, "calendar:"+calID), func(tx *sql.Tx) error {
		now := store.Now()
		if status != subOK {
			if _, err := tx.Exec(`UPDATE calendar_subscriptions SET status=?, next_sync=? WHERE calendar_id=?`,
				status, now+int64(subscriptionRetry/time.Second), calID); err != nil {
				return err
			}
			return addCalendarModelEvent(ctx, tx, calID, calModelSubscription, calID, calActionUpdate, "")
		}
		var oldKey string
		if err := tx.QueryRow(`SELECT key_id FROM calendar_subscriptions WHERE calendar_id=?`, calID).Scan(&oldKey); err != nil {
			return ignoreNoRows(err)
		}
		if err := applyFeed(tx, calID, author, keyID, keyID != oldKey, keys, items, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE calendar_subscriptions SET status=?, last_update_time=?, next_sync=?, key_id=? WHERE calendar_id=?`,
			subOK, now, now+int64(subscriptionEvery/time.Second), keyID, calID); err != nil {
			return err
		}
		return addCalendarModelEvent(ctx, tx, calID, calModelSubscription, calID, calActionUpdate, "")
	})
}

func applyFeed(tx *sql.Tx, calID, author, keyID string, rekey bool, keys *crypto.KeyRing, items []feedItem, now int64) error {
	have := map[string][2]string{} // item -> event ID, hash
	rows, err := tx.Query(`SELECT item, event_id, hash FROM calendar_subscription_events WHERE calendar_id=?`, calID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var item, ev, h string
		if err := rows.Scan(&item, &ev, &h); err != nil {
			rows.Close()
			return err
		}
		have[item] = [2]string{ev, h}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// The alarms of the calendar before its first change (most syncs
	// change nothing), for the alarm entries of the event loop.
	var alarms *alarmTracker
	track := func() error {
		if alarms != nil {
			return nil
		}
		var err error
		alarms, err = trackCalendarAlarms(context.TODO(), tx, calID, "")
		return err
	}
	seen := map[string]bool{}
	for _, it := range items {
		if seen[it.Key] {
			continue
		}
		seen[it.Key] = true
		sum := sha256.Sum256([]byte(keyID + "\x00" + it.SharedClear + "\x00" + it.Secret + "\x00" + it.CalendarCard))
		h := hex.EncodeToString(sum[:])
		old, exists := have[it.Key]
		if exists && old[1] == h && !rekey {
			continue
		}
		cards, err := encryptFeedItem(keys, it, author)
		if err != nil {
			return err
		}
		meta, err := eventMeta([]syncCard{{Type: calCardClear, Data: it.SharedClear}}, nil)
		if err != nil {
			continue
		}
		if err := track(); err != nil {
			return err
		}
		if exists {
			if _, err := tx.Exec(`UPDATE calendar_events SET uid=?, start_time=?, start_timezone=?, end_time=?, end_timezone=?, full_day=?,
				rrule=?, recurrence_id=?, exdates=?, series_end=?, shared_key_packet=?, calendar_cards=?, shared_cards=?, modify_time=?
				WHERE id=? AND calendar_id=?`, meta.UID, meta.StartTime, meta.StartTimezone, meta.EndTime, meta.EndTimezone, meta.FullDay,
				meta.RRule, meta.RecurrenceID, meta.Exdates, meta.SeriesEnd, cards.packet, cards.calendar, cards.shared, now, old[0], calID); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE calendar_subscription_events SET hash=? WHERE calendar_id=? AND item=?`, h, calID, it.Key); err != nil {
				return err
			}
			if err := addCalendarModelEvent(context.TODO(), tx, calID, calModelEvent, old[0], calActionUpdate, ""); err != nil {
				return err
			}
			continue
		}
		id := store.NewID()
		if _, err := tx.Exec(`INSERT INTO calendar_events(id, calendar_id, shared_event_id, uid, author, permissions, is_organizer,
			is_personal_single_edit, start_time, start_timezone, end_time, end_timezone, full_day, rrule, recurrence_id, exdates,
			series_end, calendar_key_packet, shared_key_packet, color, notifications, calendar_cards, shared_cards, attendees_cards,
			create_time, modify_time) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, calID, store.NewID(), meta.UID, author, 1, 0, 0, meta.StartTime, meta.StartTimezone,
			meta.EndTime, meta.EndTimezone, meta.FullDay, meta.RRule, meta.RecurrenceID, meta.Exdates, meta.SeriesEnd,
			nil, cards.packet, nil, nil, cards.calendar, cards.shared, "[]", now, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO calendar_subscription_events(calendar_id,item,event_id,hash) VALUES(?,?,?,?)`, calID, it.Key, id, h); err != nil {
			return err
		}
		if err := addCalendarModelEvent(context.TODO(), tx, calID, calModelEvent, id, calActionCreate, ""); err != nil {
			return err
		}
	}
	for item, old := range have {
		if seen[item] {
			continue
		}
		if err := track(); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM calendar_events WHERE id=? AND calendar_id=?`, old[0], calID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM calendar_subscription_events WHERE calendar_id=? AND item=?`, calID, item); err != nil {
			return err
		}
		if err := addCalendarModelEvent(context.TODO(), tx, calID, calModelEvent, old[0], calActionDelete, ""); err != nil {
			return err
		}
	}
	return alarms.flush(context.TODO(), tx)
}

type feedCards struct{ packet, shared, calendar string }

// encryptFeedItem writes an item's cards: the shared times in clear, the
// shared details encrypted to the calendar key, the calendar's own part in
// clear.
func encryptFeedItem(keys *crypto.KeyRing, it feedItem, author string) (*feedCards, error) {
	sk, err := crypto.GenerateSessionKey()
	if err != nil {
		return nil, err
	}
	packet, err := keys.EncryptSessionKey(sk)
	if err != nil {
		return nil, err
	}
	data, err := sk.Encrypt(crypto.NewPlainMessage([]byte(it.Secret)))
	if err != nil {
		return nil, err
	}
	shared := []J{
		{"Type": calCardClear, "Data": it.SharedClear, "Signature": nil, "Author": author},
		{"Type": calCardEncrypted, "Data": base64.StdEncoding.EncodeToString(data), "Signature": nil, "Author": author},
	}
	cal := []J{}
	if it.CalendarCard != "" {
		cal = append(cal, J{"Type": calCardClear, "Data": it.CalendarCard, "Signature": nil, "Author": author})
	}
	sb, err := json.Marshal(shared)
	if err != nil {
		return nil, err
	}
	cb, err := json.Marshal(cal)
	if err != nil {
		return nil, err
	}
	return &feedCards{packet: base64.StdEncoding.EncodeToString(packet), shared: string(sb), calendar: string(cb)}, nil
}
