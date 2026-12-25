package main

// The org scenario: one organization's working day at its busiest hour
// (docs/performance.md, "A first customer's organization"). Every member has
// the web apps open; some of them are working; a few are writing in Docs.
//
//   - Everyone: a Drive tab and a Calendar tab, each polling its event loops
//     every -poll (30 s, as the web clients do): the Drive tab the core and
//     volume event loops, the Calendar tab the core and calendar ones.
//     Everyone signs in once during the morning rush (-rush, 15 minutes) the
//     way the web apps do: a guest session, SRP, the user, then a session
//     fork to Drive and one to Calendar.
//   - -active of the members (30%) also work at a human pace (orgPerHour).
//   - -editors of the members (10%) edit a document in Docs together, in
//     rooms of -room-size, each typing an update every -docs-every.
//
// -speed makes everything that many times more frequent, so N clients stand
// for N*speed people. The users are members of one organization (-org).

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/coder/websocket"

	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/store"
)

var orgOpts struct {
	active, editors      float64
	poll, rush, docsTick time.Duration
	minMiB, maxMiB       float64
	folders, files       int
	events               int
	nat                  bool
	speed                float64
}

// orgState is what prepareOrg made for one client.
type orgState struct {
	folders            []string // the client's folders, the root first
	calendar, member   string
	calEvent           string // calendar model event cursor
	doc, commit        string // the room's document and its first commit (room owners)
	active, editor     bool
	room               *client // owner of the client's Docs room
	signer             *crypto.KeyRing
	eventSeq           atomic.Int64
	pollMu             sync.Mutex   // one poll round at a time
	coreEvent2         string       // the Calendar tab's core event cursor
	calendarEventsSeen atomic.Int64 // events the week views listed
}

// orgPerHour is what an active member does in an hour besides polling.
// Opening a folder is the commonest action; the Calendar week view, a few
// uploads and downloads of documents and scans (1 to 50 MiB), a share now
// and then; the search index is built once (the web client walks the whole
// tree, then follows the event loop).
var orgPerHour = []op{
	{"list folder", 60, (*client).orgListFolder},
	{"get user", 6, func(c *client) error { return c.ok("GET", "/core/v4/users", nil, nil) }},
	{"create folder", 2, func(c *client) error { return webMix[4].do(c) }},
	{"upload small file", 10, (*client).smallFile},
	{"upload 1-50 MiB file", 3, func(c *client) error {
		f, err := c.uploadBytes(fileSize())
		if err == nil {
			c.mu.Lock()
			c.files = append(c.files, f)
			c.mu.Unlock()
		}
		return err
	}},
	{"download 1-50 MiB file", 6, func(c *client) error {
		c.mu.Lock()
		var f *file
		if len(c.files) > 0 {
			f = c.files[mrand.IntN(len(c.files))]
		}
		c.mu.Unlock()
		if f == nil {
			return nil
		}
		return c.downloadFile(f)
	}},
	{"share cycle", 1, (*client).shareCycle},
	{"calendar week view", 10, (*client).calendarWeek},
	{"calendar create event", 2, (*client).calendarCreate},
	{"docs recent", 2, func(c *client) error { return c.ok("GET", "/docs/recent", nil, nil) }},
	{"search index walk", 1, (*client).searchWalk},
}

// fileSize is log-uniform between -min-mib and -max-mib: many small
// documents, few large scans.
func fileSize() int64 {
	lo, hi := math.Log(orgOpts.minMiB), math.Log(orgOpts.maxMiB)
	return int64(math.Exp(lo+mrand.Float64()*(hi-lo)) * (1 << 20))
}

// clientAddr is the address client i comes from in the org scenario: its
// own, as people on the office network or at home. Other scenarios send none.
// With -nat, every member comes from natAddr once set up, as from behind an
// office's NAT (the set-up itself is not part of the measured morning).
func clientAddr(i int) string {
	if opts.scenario != "org" {
		return ""
	}
	return fmt.Sprintf("10.%d.%d.%d", 1+i/65536, i/256%256, i%256)
}

const natAddr = "203.0.113.7"

func orgScenario() scenario {
	return scenario{name: "org", prepare: prepareOrg, run: runOrg}
}

// calendarKeyBody is the calendar key set-up the web client sends, made once
// and used for every calendar: the server stores it and does not unlock it.
var calendarKeyBody = sync.OnceValues(func() (J, error) {
	pass := random(32)
	k, err := crypto.GenerateKey("calendar", "calendar@load.test", "x25519", 0)
	if err != nil {
		return nil, err
	}
	locked, err := k.Lock(pass)
	if err != nil {
		return nil, err
	}
	armored, err := locked.Armor()
	if err != nil {
		return nil, err
	}
	enc, err := crypto.GenerateKey("address", "address@load.test", "x25519", 0)
	if err != nil {
		return nil, err
	}
	kr, _ := crypto.NewKeyRing(enc)
	msg, err := kr.Encrypt(crypto.NewPlainMessage(pass), nil)
	if err != nil {
		return nil, err
	}
	split, err := msg.SplitMessage()
	if err != nil {
		return nil, err
	}
	sig, err := kr.SignDetached(crypto.NewPlainMessage(pass))
	if err != nil {
		return nil, err
	}
	armSig, _ := sig.GetArmored()
	return J{"Signature": armSig, "PrivateKey": armored, "Passphrase": J{
		"KeyPacket":  base64.StdEncoding.EncodeToString(split.GetBinaryKeyPacket()),
		"DataPacket": base64.StdEncoding.EncodeToString(split.GetBinaryDataPacket()),
	}}, nil
})

// eventSigner signs event cards; the server checks their form, not the key.
var eventSigner = sync.OnceValues(func() (*crypto.KeyRing, error) {
	k, err := crypto.GenerateKey("load", "load@load.test", "x25519", 0)
	if err != nil {
		return nil, err
	}
	return crypto.NewKeyRing(k)
})

// prepareOrg gives every client what a member of a working organization
// has: folders with files, a calendar with this week's meetings, a file of
// 1 to 50 MiB to open for the active ones, and a document per Docs room.
func prepareOrg(all []*client) error {
	n := len(all)
	nEditors := int(math.Round(orgOpts.editors * float64(n)))
	for i, c := range all {
		c.org = &orgState{}
		// Spread the active members and the editors over the clients, so that a
		// run with fewer clients (-levels) keeps the proportions.
		c.org.active = int(float64(i)*orgOpts.active) != int(float64(i+1)*orgOpts.active)
		c.org.editor = i < nEditors
		if orgOpts.nat {
			defer func() { c.addr = natAddr }()
		}
	}
	for i := 0; i < nEditors; i++ {
		all[i].org.room = all[i-i%opts.roomSize]
	}
	return parallel(n, 16, func(i int) error {
		c := all[i]
		if err := c.prepareOrgClient(); err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		return nil
	})
}

func (c *client) prepareOrgClient() error {
	o := c.org
	o.folders = []string{c.root}
	files := 0
	for f := range orgOpts.folders {
		var out struct{ Folder struct{ ID string } }
		n := c.next()
		if err := c.ok("POST", "/drive/v2/volumes/"+c.volume+"/folders", J{
			"ParentLinkID": c.root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": c.email, "Name": "enc:f" + n, "Hash": "hash:f" + n}, &out); err != nil {
			return err
		}
		o.folders = append(o.folders, out.Folder.ID)
		for ; files < orgOpts.files*(f+1)/orgOpts.folders; files++ {
			if err := c.smallFileIn(out.Folder.ID); err != nil {
				return err
			}
		}
	}
	if o.active {
		f, err := c.uploadBytes(fileSize())
		if err != nil {
			return err
		}
		c.files = append(c.files, f)
	}
	if err := c.setupCalendar(); err != nil {
		return fmt.Errorf("calendar: %w", err)
	}
	if o.editor && o.room == c {
		if err := c.setupDocument(); err != nil {
			return fmt.Errorf("docs: %w", err)
		}
	}
	var ev struct{ EventID string }
	if err := c.ok("GET", "/core/v4/events/latest", nil, &ev); err != nil {
		return err
	}
	c.coreEvent, o.coreEvent2 = ev.EventID, ev.EventID
	if err := c.ok("GET", "/drive/volumes/"+c.volume+"/events/latest", nil, &ev); err != nil {
		return err
	}
	c.volEvent = ev.EventID
	return nil
}

func (c *client) setupCalendar() error {
	body, err := calendarKeyBody()
	if err != nil {
		return err
	}
	var cal struct {
		Calendar struct {
			ID      string
			Members []struct{ ID string }
		}
	}
	if err := c.ok("POST", "/calendar/v1", J{"Name": "Work", "Description": "", "Color": "#8080FF", "Display": 1, "AddressID": c.addressID}, &cal); err != nil {
		return err
	}
	o := c.org
	o.calendar, o.member = cal.Calendar.ID, cal.Calendar.Members[0].ID
	keys := J{"AddressID": c.addressID}
	for k, v := range body {
		keys[k] = v
	}
	if err := c.ok("POST", "/calendar/v1/"+o.calendar+"/keys", keys, nil); err != nil {
		return err
	}
	if o.signer, err = eventSigner(); err != nil {
		return err
	}
	var ops []J
	for range orgOpts.events {
		ev, err := c.eventData()
		if err != nil {
			return err
		}
		ops = append(ops, J{"Overwrite": 0, "Event": ev})
		if len(ops) == 25 {
			if err := c.ok("PUT", "/calendar/v1/"+o.calendar+"/events/sync", J{"MemberID": o.member, "Events": ops}, nil); err != nil {
				return err
			}
			ops = nil
		}
	}
	if len(ops) > 0 {
		if err := c.ok("PUT", "/calendar/v1/"+o.calendar+"/events/sync", J{"MemberID": o.member, "Events": ops}, nil); err != nil {
			return err
		}
	}
	var latest struct{ CalendarModelEventID string }
	if err := c.ok("GET", "/calendar/v1/"+o.calendar+"/modelevents/latest", nil, &latest); err != nil {
		return err
	}
	o.calEvent = latest.CalendarModelEventID
	return nil
}

// eventData is a meeting this week during working hours, as the web client
// sends it: the shared part signed in clear and encrypted, the key packet.
func (c *client) eventData() (J, error) {
	o := c.org
	monday := weekStart(time.Now().UTC())
	start := monday.Add(time.Duration(mrand.IntN(5))*24*time.Hour + time.Duration(8+mrand.IntN(9))*time.Hour)
	uid := fmt.Sprintf("%s-%d@load.test", c.next(), o.eventSeq.Add(1))
	stamp := time.Now().UTC().Format("20060102T150405Z")
	card := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Proton AG//web-calendar 5.0.101.3//EN\r\nBEGIN:VEVENT\r\n" +
		"UID:" + uid + "\r\nDTSTAMP:" + stamp + "\r\nDTSTART:" + start.Format("20060102T150405Z") +
		"\r\nDTEND:" + start.Add(time.Hour).Format("20060102T150405Z") + "\r\nORGANIZER;CN=load:mailto:" + c.email +
		"\r\nSEQUENCE:0\r\nEND:VEVENT\r\nEND:VCALENDAR"
	sign := func(s string) (string, error) {
		sig, err := o.signer.SignDetached(crypto.NewPlainMessageFromString(s))
		if err != nil {
			return "", err
		}
		return sig.GetArmored()
	}
	s1, err := sign(card)
	if err != nil {
		return nil, err
	}
	s2, err := sign("encrypted")
	if err != nil {
		return nil, err
	}
	return J{
		"Permissions": 1, "IsPersonalSingleEdit": false, "Notifications": nil, "Color": nil,
		"SharedKeyPacket": base64.StdEncoding.EncodeToString(random(32)),
		"SharedEventContent": []J{
			{"Type": 2, "Data": card, "Signature": s1},
			{"Type": 3, "Data": base64.StdEncoding.EncodeToString(random(120)), "Signature": s2},
		},
		"VideoConferencingData": nil,
	}, nil
}

func weekStart(t time.Time) time.Time {
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

// setupDocument makes the room's document and its first commit.
func (c *client) setupDocument() error {
	var d struct{ Document struct{ LinkID string } }
	n := c.next()
	if err := c.ok("POST", "/drive/v2/volumes/"+c.volume+"/documents", J{"ParentLinkID": c.root, "Name": "enc:doc" + n, "Hash": "hash:doc" + n,
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "SignatureAddress": c.email,
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(random(64)), "ContentKeyPacketSignature": "cks",
		"ManifestSignature": "m", "DocumentType": 1}, &d); err != nil {
		return err
	}
	c.org.doc = d.Document.LinkID
	du := rts.MarshalDocumentUpdate(random(200), uint64(time.Now().UnixMilli()), c.email, base64.RawURLEncoding.EncodeToString(random(9)))
	var seeded struct{ CommitID string }
	if err := c.do("POST", "/docs/volumes/"+c.volume+"/documents/"+c.org.doc+"/seed-initial-commit",
		bytes.NewReader((&rts.Commit{Updates: [][]byte{du}, Version: 1}).Marshal()), "application/x-protobuf", &seeded); err != nil {
		return err
	}
	c.org.commit = seeded.CommitID
	return nil
}

// smallFileIn uploads a small file into a folder.
func (c *client) smallFileIn(parent string) error {
	root := c.root
	c.root = parent
	defer func() { c.root = root }()
	return c.smallFile()
}

// orgListFolder opens one of the client's folders: its children, then their
// links in batches of 50, as the web client does.
func (c *client) orgListFolder() error {
	f := c.org.folders[mrand.IntN(len(c.org.folders))]
	return c.listFolder(f)
}

func (c *client) listFolder(f string) error {
	var out struct{ LinkIDs []string }
	if err := c.ok("GET", "/drive/v2/volumes/"+c.volume+"/folders/"+f+"/children", nil, &out); err != nil {
		return err
	}
	for i := 0; i < len(out.LinkIDs); i += 50 {
		if err := c.ok("POST", "/drive/v2/volumes/"+c.volume+"/links", J{"LinkIDs": out.LinkIDs[i:min(i+50, len(out.LinkIDs))]}, nil); err != nil {
			return err
		}
	}
	return nil
}

// searchWalk is what Drive's search does when it is turned on: it lists
// every folder and indexes the names in the browser.
func (c *client) searchWalk() error {
	for _, f := range c.org.folders {
		if err := c.timed("search: list folder", func() error { return c.listFolder(f) }); err != nil {
			return err
		}
	}
	return nil
}

// calendarWeek is the Calendar week view: the four event windows the web
// client asks for (part-day and full-day, inside and before the week).
func (c *client) calendarWeek() error {
	o := c.org
	start := weekStart(time.Now().UTC())
	for typ := range 4 {
		q := url.Values{"Start": {fmt.Sprint(start.Unix())}, "End": {fmt.Sprint(start.AddDate(0, 0, 7).Unix())}, "Timezone": {"Europe/Berlin"},
			"Type": {fmt.Sprint(typ)}, "PageSize": {"100"}, "Page": {"0"}}
		var res struct{ Events []json.RawMessage }
		if err := c.ok("GET", "/calendar/v1/"+o.calendar+"/events?"+q.Encode(), nil, &res); err != nil {
			return err
		}
		o.calendarEventsSeen.Add(int64(len(res.Events)))
	}
	return nil
}

func (c *client) calendarCreate() error {
	o := c.org
	ev, err := c.eventData()
	if err != nil {
		return err
	}
	return c.ok("PUT", "/calendar/v1/"+o.calendar+"/events/sync", J{"MemberID": o.member, "Events": []J{{"Overwrite": 0, "Event": ev}}}, nil)
}

// webSignIn is a sign-in through the web apps: the Account app's guest
// session and SRP, its first reads, then a session fork to Drive and one to
// Calendar, each pulled by the app it is for. Five of its requests carry no
// session and count against the address's limit (docs/configuration.md).
func (c *client) webSignIn() error {
	s := &client{hc: c.hc, base: c.base, addr: c.addr}
	if err := s.ok("POST", "/auth/v4/sessions", J{}, nil); err != nil {
		return err
	}
	if err := s.login(c.name, c.password); err != nil {
		return err
	}
	for _, p := range []string{"/core/v4/users", "/core/v4/addresses", "/core/v4/keys/salts"} {
		if err := s.ok("GET", p, nil, nil); err != nil {
			return err
		}
	}
	for _, app := range []string{"web-drive", "web-calendar"} {
		var f struct{ Selector string }
		if err := s.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": app, "Independent": 0}, &f); err != nil {
			return err
		}
		child := &client{hc: c.hc, base: c.base, addr: c.addr}
		var res struct{ UID, AccessToken string }
		if err := child.ok("GET", "/auth/v4/sessions/forks/"+f.Selector, nil, &res); err != nil {
			return err
		}
		child.uid, child.tok = res.UID, res.AccessToken
		if err := child.ok("DELETE", "/core/v4/auth", nil, nil); err != nil {
			return err
		}
	}
	return s.ok("DELETE", "/core/v4/auth", nil, nil)
}

// pollRound is one tick of a member's open tabs.
func (c *client) pollRound() {
	o := c.org
	if !o.pollMu.TryLock() {
		return // the last round is still going: a browser waits too
	}
	defer o.pollMu.Unlock()
	var core struct {
		EventID string
		More    int
	}
	c.timed("poll core events", func() error {
		return c.ok("GET", "/core/v4/events/"+c.coreEvent, nil, &core)
	})
	if core.EventID != "" {
		c.coreEvent = core.EventID
	}
	var vol struct{ EventID string }
	c.timed("poll volume events", func() error {
		return c.ok("GET", "/drive/v2/volumes/"+c.volume+"/events/"+c.volEvent, nil, &vol)
	})
	if vol.EventID != "" {
		c.volEvent = vol.EventID
	}
	var core2 struct{ EventID string }
	c.timed("poll core events", func() error {
		return c.ok("GET", "/core/v4/events/"+o.coreEvent2, nil, &core2)
	})
	if core2.EventID != "" {
		o.coreEvent2 = core2.EventID
	}
	var cal struct{ CalendarModelEventID string }
	c.timed("poll calendar events", func() error {
		return c.ok("GET", "/calendar/v1/"+o.calendar+"/modelevents/"+o.calEvent, nil, &cal)
	})
	if cal.CalendarModelEventID != "" {
		o.calEvent = cal.CalendarModelEventID
	}
}

// sleepUntil sleeps d, in steps, and reports false when the run ended.
func sleepUntil(d time.Duration, stop *atomic.Bool) bool {
	for d > 0 && !stop.Load() {
		step := min(d, 500*time.Millisecond)
		time.Sleep(step)
		d -= step
	}
	return !stop.Load()
}

func runOrg(clients []*client, rep *report, stop *atomic.Bool) {
	speed := max(orgOpts.speed, 0.001)
	poll := time.Duration(float64(orgOpts.poll) / speed)
	rush := time.Duration(float64(orgOpts.rush) / speed)
	sum := 0
	for _, o := range orgPerHour {
		sum += o.weight
	}
	pace := time.Duration(float64(time.Hour) / float64(sum) / speed)
	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Go(func() { // the open tabs
			if !sleepUntil(time.Duration(mrand.Int64N(int64(poll))), stop) {
				return
			}
			for {
				c.pollRound()
				if !sleepUntil(poll, stop) {
					return
				}
			}
		})
		wg.Go(func() { // the morning sign-ins: one per member per rush
			for sleepUntil(time.Duration(mrand.ExpFloat64()*float64(rush)), stop) {
				c.timed("sign in (web apps)", c.webSignIn)
			}
		})
		if c.org.active {
			wg.Go(func() {
				for sleepUntil(time.Duration(mrand.ExpFloat64()*float64(pace)), stop) {
					o := pick(orgPerHour, sum)
					c.timed(o.name, func() error { return o.do(c) })
				}
			})
		}
		if c.org.editor {
			wg.Go(func() {
				if err := c.docsEditor(rep, stop); err != nil && !stop.Load() {
					rep.add("docs connect", 0, err)
				}
			})
		}
	}
	wg.Wait()
}

func pick(mix []op, sum int) op {
	n := mrand.IntN(sum)
	for _, o := range mix {
		if n < o.weight {
			return o
		}
		n -= o.weight
	}
	return mix[0]
}

// docsEditor is one editor in a Docs room: it connects to the real-time
// relay, sends an update every -docs-every, and times the relay's
// acknowledgement of its own updates and the delivery of the others'.
func (c *client) docsEditor(rep *report, stop *atomic.Bool) error {
	owner := c.org.room
	dp := "/docs/volumes/" + owner.volume + "/documents/" + owner.org.doc
	t0 := time.Now()
	var meta struct{ Document struct{ CommitIDs []string } }
	if err := owner.ok("GET", dp+"/meta", nil, &meta); err != nil {
		return err
	}
	ids := meta.Document.CommitIDs
	if len(ids) == 0 {
		return errors.New("document has no commit")
	}
	var vt struct{ ValetToken struct{ Token string } }
	if err := owner.ok("POST", dp+"/tokens", J{"LastCommitID": ids[len(ids)-1]}, &vt); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(c.base, "http") + "/websockets/?token=" + url.QueryEscape(vt.ValetToken.Token) + "&appversion=web-docs@5.0.0"
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: c.hc, Subprotocols: []string{"5.0.0"}})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(16 << 20)
	ready := make(chan struct{})
	var once sync.Once
	var sentMu sync.Mutex
	sent := map[string]time.Time{}
	go func() {
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				if !stop.Load() {
					rep.add("docs deliver", 0, err)
				}
				cancel()
				return
			}
			m, err := rts.UnmarshalServerMessage(data)
			if err != nil {
				continue
			}
			switch m.Type {
			case rts.ServerRelayClientEvents:
				for _, ev := range m.Events {
					if ev.Type == rts.EventServerSentEverything {
						once.Do(func() { close(ready) })
					}
				}
			case rts.ServerMessageAck:
				sentMu.Lock()
				for _, id := range m.Acks {
					if t, ok := sent[id]; ok {
						rep.add("docs ack", time.Since(t), nil)
						delete(sent, id)
					}
				}
				sentMu.Unlock()
			case rts.ServerRelayDocumentUpdates:
				for _, u := range m.Updates {
					if at, ok := updateTime(u); ok {
						rep.add("docs deliver", time.Since(at), nil)
					}
				}
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		return errors.New("relay: no ready event")
	case <-ctx.Done():
		return errors.New("relay closed before ready")
	}
	rep.add("docs connect", time.Since(t0), nil)
	every := time.Duration(float64(orgOpts.docsTick) / max(orgOpts.speed, 0.001))
	if !sleepUntil(time.Duration(mrand.Int64N(int64(every))), stop) {
		return nil
	}
	for ctx.Err() == nil && !stop.Load() {
		content := random(300)
		binary.BigEndian.PutUint64(content, uint64(time.Now().UnixNano()))
		id := base64.RawURLEncoding.EncodeToString(random(9))
		du := rts.MarshalDocumentUpdate(content, uint64(time.Now().UnixMilli()), c.email, id)
		sentMu.Lock()
		sent[id] = time.Now()
		sentMu.Unlock()
		if err := ws.Write(ctx, websocket.MessageBinary, rts.MarshalClientUpdates([][]byte{du})); err != nil {
			if !stop.Load() {
				rep.add("docs send", 0, err)
			}
			return nil
		}
		if !sleepUntil(every, stop) {
			break
		}
	}
	ws.Close(websocket.StatusNormalClosure, "")
	return nil
}

// updateTime reads the send time this load test put at the start of an
// update's content (the server copies the content untouched).
func updateTime(du []byte) (time.Time, bool) {
	// The content is field 1, written first (rts.MarshalDocumentUpdate).
	if len(du) < 2 || du[0] != 1<<3|2 {
		return time.Time{}, false
	}
	l, n := binary.Uvarint(du[1:])
	if n <= 0 || l < 8 || uint64(len(du)-1-n) < l {
		return time.Time{}, false
	}
	return time.Unix(0, int64(binary.BigEndian.Uint64(du[1+n:]))), true
}

// joinOneOrg makes the first user the owner of an organization and every
// other user a member of it, as an organization's import would: users of a
// first customer share one tenant, which is what its hot paths see.
func joinOneOrg(st *store.Store, prefix string, n int) error {
	var owner string
	if err := st.DB.QueryRow(`SELECT id FROM users WHERE name=?`, prefix+"0").Scan(&owner); err != nil {
		return err
	}
	orgID, now := store.NewID(), store.Now()
	if _, err := st.DB.Exec(`INSERT INTO organizations(id,name,created) VALUES(?,?,?)`, orgID, "Load test organization", now); err != nil {
		return err
	}
	for i := range n {
		var uid string
		if err := st.DB.QueryRow(`SELECT id FROM users WHERE name=?`, fmt.Sprintf("%s%d", prefix, i)).Scan(&uid); err != nil {
			return err
		}
		role, owns := 1, 0
		if i == 0 {
			role, owns = 2, 1
		}
		if _, err := st.DB.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,?,1,1,?,0,?)`,
			store.NewID(), orgID, uid, role, owns, now); err != nil {
			return err
		}
	}
	_, err := st.DB.Exec(`UPDATE users SET tenant_id=? WHERE name LIKE ?`, orgID, prefix+"%")
	return err
}
