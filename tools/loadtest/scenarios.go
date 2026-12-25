package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// opts holds the scenario settings from the command line.
var opts struct {
	scenario   string
	fileMiB    int
	roomSize   int
	officeRate float64
}

// A scenario is what the clients do: a weighted mix of operations (each
// client loops over it, as fast as the server answers, or with exponential
// pauses of mean pace when pace is set), or a run function of its own.
type scenario struct {
	name    string
	mix     []op
	pace    time.Duration
	prepare func(all []*client) error
	run     func(clients []*client, rep *report, stop *atomic.Bool)
}

var scenarios = map[string]scenario{}

func init() {
	scenarios["web"] = scenario{name: "web", mix: webMix}
	scenarios["signin"] = scenario{name: "signin", mix: []op{{"sign in (SRP)", 1, (*client).signInOut}}}
	scenarios["blocks"] = scenario{name: "blocks", mix: []op{{"file cycle", 1, func(c *client) error {
		f, err := c.uploadFile(opts.fileMiB)
		if err != nil {
			return err
		}
		if err := c.downloadFile(f); err != nil {
			return err
		}
		return c.timed("delete file", func() error { return c.deleteFile(f.link) })
	}}}}
	scenarios["share"] = scenario{name: "share", mix: []op{{"share cycle", 1, (*client).shareCycle}}}
	scenarios["office"] = scenario{name: "office", prepare: prepareOffice, run: runOffice}
	scenarios["active"] = activeScenario()
	scenarios["org"] = orgScenario()
}

// activeScenario is people using the web app at a human pace. Rates are per
// person per hour; a person does one operation, then pauses (exponential,
// mean one hour over the sum of the rates). The web client polls the core
// and volume event loops every 30 s while a tab is open; the rest is a
// guess at a busy office worker: a folder opened every minute, a few
// uploads and downloads an hour and a share now and then.
func activeScenario() scenario {
	perHour := []op{
		{"poll core events", 120, webMix[0].do},
		{"poll volume events", 120, webMix[1].do},
		{"list folder", 60, webMix[2].do},
		{"get user", 12, webMix[3].do},
		{"create folder", 3, webMix[4].do},
		{"upload small file", 12, webMix[5].do},
		{"upload 4 MiB file", 6, func(c *client) error {
			f, err := c.uploadFile(4)
			if err == nil {
				c.mu.Lock()
				c.files = append(c.files, f)
				c.mu.Unlock()
			}
			return err
		}},
		{"download 4 MiB file", 12, func(c *client) error {
			c.mu.Lock()
			var f *file
			if len(c.files) > 0 {
				f = c.files[mrand.IntN(len(c.files))]
			}
			c.mu.Unlock()
			if f == nil {
				return nil // nothing uploaded yet
			}
			return c.downloadFile(f)
		}},
		{"share cycle", 1, (*client).shareCycle},
		{"sign in (SRP)", 1, (*client).signInOut},
	}
	sum := 0
	for _, o := range perHour {
		sum += o.weight
	}
	return scenario{name: "active", mix: perHour, pace: time.Hour / time.Duration(sum)}
}

// timed runs f and records it under name, as a part of a larger operation.
func (c *client) timed(name string, f func() error) error {
	t0 := time.Now()
	err := f()
	if c.rec != nil {
		c.rec(name, time.Since(t0), err)
	}
	return err
}

// signInOut signs in with SRP on a fresh session, then signs that session
// out, so that sessions do not pile up.
func (c *client) signInOut() error {
	s := &client{hc: c.hc, base: c.base, addr: c.addr}
	if err := s.login(c.name, c.password); err != nil {
		return err
	}
	return s.ok("DELETE", "/core/v4/auth", nil, nil)
}

type file struct{ link, rev string }

const blockSize = 4 << 20

// blockData is the content of every 4 MiB block: random once, then reused.
var blockData = random(blockSize)

func xor32(code, block []byte) string {
	t := make([]byte, 32)
	for i := range t {
		t[i] = code[i] ^ block[i]
	}
	return base64.StdEncoding.EncodeToString(t)
}

// uploadFile uploads a file of mib MiB as the web client does: a draft,
// upload links for its 4 MiB blocks, the blocks (five at a time), and the
// commit. Each block is recorded as "upload block".
func (c *client) uploadFile(mib int) (*file, error) {
	return c.uploadBytes(int64(max(1, mib/4)) * blockSize)
}

// uploadBytes uploads a file of size bytes in 4 MiB blocks, the last one
// shorter, as uploadFile does.
func (c *client) uploadBytes(size int64) (*file, error) {
	n := c.next()
	vp := "/drive/v2/volumes/" + c.volume
	ckp := random(96)
	code := ckp[len(ckp)-32:]
	var draft struct {
		File struct{ ID, RevisionID string }
	}
	if err := c.ok("POST", vp+"/files", J{"ParentLinkID": c.root, "Name": "enc:b" + n, "Hash": "hash:b" + n, "MIMEType": "application/octet-stream",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "SignatureAddress": c.email}, &draft); err != nil {
		return nil, err
	}
	f := &file{draft.File.ID, draft.File.RevisionID}
	sizes := []int{}
	for left := max(size, 1); left > 0; left -= blockSize {
		sizes = append(sizes, int(min(left, blockSize)))
	}
	list := []J{}
	tok := xor32(code, blockData)
	for i, sz := range sizes {
		list = append(list, J{"Index": i + 1, "Size": sz, "EncSignature": "sig", "Verifier": J{"Token": tok}})
	}
	var up struct {
		UploadLinks []struct{ BareURL, Token string }
	}
	if err := c.ok("POST", "/drive/blocks", J{"AddressID": c.addressID, "VolumeID": c.volume, "LinkID": f.link, "RevisionID": f.rev,
		"BlockList": list, "ThumbnailList": []J{}}, &up); err != nil {
		return nil, err
	}
	if err := parallel(len(up.UploadLinks), 5, func(i int) error {
		return c.timed("upload block", func() error {
			return c.putBlock(up.UploadLinks[i].BareURL, up.UploadLinks[i].Token, sizes[min(i, len(sizes)-1)])
		})
	}); err != nil {
		return nil, err
	}
	err := c.ok("PUT", vp+"/files/"+f.link+"/revisions/"+f.rev, J{"ManifestSignature": "m", "SignatureAddress": c.email,
		"XAttr": "x", "ChecksumVerified": true}, nil)
	return f, err
}

func (c *client) putBlock(rawURL, token string, size int) error {
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, _ := mw.CreateFormFile("Block", "blob")
	fw.Write(blockData[:size])
	mw.Close()
	req, err := http.NewRequest("POST", c.storageURL(rawURL), buf)
	if err != nil {
		return err
	}
	req.Header.Set("pm-storage-token", token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c.setAddr(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("upload block: %d %s", resp.StatusCode, bytes.TrimSpace(body[:min(len(body), 200)]))
	}
	c.up.Add(int64(size))
	return nil
}

// storageURL points a storage URL the server built at the server this
// client talks to (the server may build them from its public URL).
func (c *client) storageURL(raw string) string {
	if i := strings.Index(raw, "/storage/"); i >= 0 {
		return c.base + raw[i:]
	}
	return raw
}

// downloadFile reads a file's block list and its blocks, five at a time.
// Each block is recorded as "download block".
func (c *client) downloadFile(f *file) error {
	var rev struct {
		Revision struct {
			Blocks []struct{ BareURL, Token string }
		}
	}
	if err := c.ok("GET", "/drive/v2/volumes/"+c.volume+"/files/"+f.link+"/revisions/"+f.rev, nil, &rev); err != nil {
		return err
	}
	bl := rev.Revision.Blocks
	return parallel(len(bl), 5, func(i int) error {
		return c.timed("download block", func() error {
			req, err := http.NewRequest("GET", c.storageURL(bl[i].BareURL), nil)
			if err != nil {
				return err
			}
			req.Header.Set("pm-storage-token", bl[i].Token)
			c.setAddr(req)
			resp, err := c.hc.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			n, err := io.Copy(io.Discard, resp.Body)
			if err != nil {
				return err
			}
			if resp.StatusCode != 200 {
				return fmt.Errorf("download block: %d", resp.StatusCode)
			}
			c.down.Add(n)
			return nil
		})
	})
}

func (c *client) deleteFile(link string) error {
	vp := "/drive/v2/volumes/" + c.volume
	if err := c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{link}}, nil); err != nil {
		return err
	}
	return c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{link}}, nil)
}

// parallel runs f(0..n-1), at most k at a time, and returns the first error.
func parallel(n, k int, f func(i int) error) error {
	sem := make(chan struct{}, k)
	errc := make(chan error, n)
	for i := range n {
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			errc <- f(i)
		}()
	}
	var first error
	for range n {
		if err := <-errc; err != nil && first == nil {
			first = err
		}
	}
	return first
}

// shareCycle shares a new folder with the next client, who lists the
// invitation, accepts it and lists what is shared with them; then the
// owner stops sharing. Each step is recorded on its own.
func (c *client) shareCycle() error {
	p := c.partner
	if p == nil {
		return errors.New("share: no partner (needs at least 2 clients)")
	}
	n := c.next()
	var folder struct{ Folder struct{ ID string } }
	if err := c.timed("share: create folder", func() error {
		return c.ok("POST", "/drive/v2/volumes/"+c.volume+"/folders", J{"ParentLinkID": c.root, "NodeKey": "k", "NodeHashKey": "hk",
			"NodePassphrase": "p", "NodePassphraseSignature": "s", "SignatureEmail": c.email, "Name": "enc:sh" + n, "Hash": "hash:sh" + n}, &folder)
	}); err != nil {
		return err
	}
	var share struct{ Share struct{ ID string } }
	if err := c.timed("share: create share", func() error {
		return c.ok("POST", "/drive/volumes/"+c.volume+"/shares", J{"AddressID": c.addressID, "RootLinkID": folder.Folder.ID, "ShareKey": "sk",
			"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "s"}, &share)
	}); err != nil {
		return err
	}
	sp := "/drive/v2/shares/" + share.Share.ID
	var inv struct{ Invitation struct{ InvitationID string } }
	if err := c.timed("share: invite", func() error {
		return c.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": c.email, "InviteeEmail": p.email, "Permissions": 4,
			"KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}}, &inv)
	}); err != nil {
		return err
	}
	if err := c.timed("share: list invitations", func() error { return p.ok("GET", "/drive/v2/shares/invitations", nil, nil) }); err != nil {
		return err
	}
	if err := c.timed("share: accept", func() error {
		return p.ok("POST", "/drive/v2/shares/invitations/"+inv.Invitation.InvitationID+"/accept", J{"SessionKeySignature": "sks"}, nil)
	}); err != nil {
		return err
	}
	if err := c.timed("share: shared with me", func() error { return p.ok("GET", "/drive/v2/sharedwithme", nil, nil) }); err != nil {
		return err
	}
	return c.timed("share: unshare", func() error { return c.ok("DELETE", "/drive/shares/"+share.Share.ID+"?Force=1", nil, nil) })
}

// Office co-editing: clients in groups of -room-size edit one file each.
// Every editor holds a websocket to the relay and sends -office-rate edits
// a second; each edit carries its send time, so every member that receives
// it records the relay's delivery latency. The first editor of a room saves
// (a checkpoint) every 100 edits, as the web app does on save.

func prepareOffice(all []*client) error {
	for i := 0; i < len(all); i += opts.roomSize {
		id, err := all[i].smallFileID()
		if err != nil {
			return err
		}
		all[i].file = id
	}
	return nil
}

func runOffice(clients []*client, rep *report, stop *atomic.Bool) {
	var wg sync.WaitGroup
	for i := 0; i < len(clients); i += opts.roomSize {
		owner := clients[i]
		for j := i; j < min(i+opts.roomSize, len(clients)); j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := owner.edit(rep, stop, j == i); err != nil {
					rep.add("office connect", 0, err)
				}
			}()
		}
	}
	wg.Wait()
}

// edit is one editor of owner's file, until stop.
func (owner *client) edit(rep *report, stop *atomic.Bool, saver bool) error {
	t0 := time.Now()
	var tok struct{ Token, Path string }
	if err := owner.ok("POST", "/drive/v2/volumes/"+owner.volume+"/links/"+owner.file+"/office/token", nil, &tok); err != nil {
		return err
	}
	wsURL := "ws" + strings.TrimPrefix(owner.base, "http") + tok.Path + "?token=" + url.QueryEscape(tok.Token)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: owner.hc})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 << 20)
	if _, _, err := ws.Read(ctx); err != nil { // the welcome
		return err
	}
	rep.add("office connect", time.Since(t0), nil)

	var lastSeq atomic.Int64
	go func() {
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				if !stop.Load() {
					rep.add("office deliver", 0, err)
				}
				cancel()
				return
			}
			var m struct {
				T   string
				Seq int64
				D   string
			}
			if json.Unmarshal(data, &m) != nil || m.T != "m" {
				if m.T == "error" {
					rep.add("office deliver", 0, fmt.Errorf("relay: %s", data))
				}
				continue
			}
			lastSeq.Store(m.Seq)
			raw, err := base64.StdEncoding.DecodeString(m.D)
			if err != nil || len(raw) < 8 {
				continue
			}
			sent := time.Unix(0, int64(binary.BigEndian.Uint64(raw)))
			rep.add("office deliver", time.Since(sent), nil)
		}
	}()
	every := time.Duration(float64(time.Second) / opts.officeRate)
	time.Sleep(time.Duration(mrand.Int64N(int64(every))))
	tick := time.NewTicker(every)
	defer tick.Stop()
	payload := make([]byte, 256)
	rand.Read(payload)
	sent := 0
	for !stop.Load() && ctx.Err() == nil {
		<-tick.C
		binary.BigEndian.PutUint64(payload, uint64(time.Now().UnixNano()))
		msg, _ := json.Marshal(J{"t": "m", "d": base64.StdEncoding.EncodeToString(payload)})
		t1 := time.Now()
		err := ws.Write(ctx, websocket.MessageText, msg)
		rep.add("office send", time.Since(t1), err)
		if err != nil {
			return nil
		}
		sent++
		if saver && sent%100 == 0 {
			if seq := lastSeq.Load(); seq > 0 {
				cp, _ := json.Marshal(J{"t": "cp", "rev": fmt.Sprintf("r%d", seq), "seq": seq})
				ws.Write(ctx, websocket.MessageText, cp)
			}
		}
	}
	ws.Close(websocket.StatusNormalClosure, "")
	return nil
}
