// Command upgradetest checks that an upgrade keeps users' data: it fills a
// server running the previous release with accounts, folders and files
// ("seed"), and after the upgrade checks every one of them through the API
// on the new server ("check"). tools/upgradetest/run.sh drives both
// releases; see docs/releasing.md ("Upgrade test").
//
//	upgradetest seed  -url http://127.0.0.1:8080 -users u1,u2 -password P -state state.json
//	upgradetest check -url http://127.0.0.1:8080 -state state.json
//
// The accounts must exist already (vaultdrive user add, run by the old
// release). The tool speaks only the public API that Proton's clients use, so
// it works against any release. Keys and names are opaque strings to the
// server, so the tool stores placeholders instead of real OpenPGP data; the
// block bytes it uploads are random and compared by SHA-256.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ProtonMail/go-srp"
)

type J = map[string]any

// State is what seed wrote and check expects to find.
type State struct {
	Password string
	Users    []User
}

type User struct {
	Name, Email, Volume, Root string
	Items                     []Item
}

// Item is one folder or file. For a file, SHA256 is the digest of its
// content blocks concatenated in order.
type Item struct {
	LinkID, Parent, Name, Hash string
	Folder                     bool
	Trashed                    bool
	RevisionID, SHA256         string
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: upgradetest seed|check [flags]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	url := fs.String("url", "http://127.0.0.1:8080", "server")
	statePath := fs.String("state", "upgrade-state.json", "file the seeded data is described in")
	users := fs.String("users", "", "seed: comma-separated existing user names")
	password := fs.String("password", "", "seed: the users' password")
	fs.Parse(os.Args[2:])
	var err error
	switch os.Args[1] {
	case "seed":
		err = seed(*url, strings.Split(*users, ","), *password, *statePath)
	case "check":
		err = check(*url, *statePath)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "upgradetest:", err)
		os.Exit(1)
	}
}

func seed(base string, names []string, password, statePath string) error {
	if password == "" || len(names) == 0 || names[0] == "" {
		return errors.New("seed needs -users and -password")
	}
	st := State{Password: password}
	for _, name := range names {
		c := newClient(base)
		u, err := c.seedUser(name, password)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		st.Users = append(st.Users, *u)
		fmt.Printf("seeded %s: %d items\n", name, len(u.Items))
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	return os.WriteFile(statePath, b, 0o600)
}

func check(base, statePath string) error {
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}
	if len(st.Users) == 0 {
		return errors.New("the state file lists no users")
	}
	for _, u := range st.Users {
		c := newClient(base)
		if err := c.checkUser(u, st.Password); err != nil {
			return fmt.Errorf("%s: %w", u.Name, err)
		}
		fmt.Printf("checked %s: %d items intact, new upload works\n", u.Name, len(u.Items))
	}
	return nil
}

func (c *client) seedUser(name, password string) (*User, error) {
	if err := c.login(name, password); err != nil {
		return nil, err
	}
	var addrs struct {
		Addresses []struct {
			ID, Email string
			Keys      []struct{ ID string }
		}
	}
	if err := c.ok("GET", "/core/v4/addresses", nil, &addrs); err != nil {
		return nil, err
	}
	if len(addrs.Addresses) == 0 || len(addrs.Addresses[0].Keys) == 0 {
		return nil, errors.New("user has no address key")
	}
	a := addrs.Addresses[0]
	var vol struct{ Volume struct{ ID string } }
	if err := c.ok("POST", "/drive/volumes", J{"AddressID": a.ID, "AddressKeyID": a.Keys[0].ID,
		"ShareKey": "sk", "SharePassphrase": "sp", "SharePassphraseSignature": "sps",
		"FolderName": "root", "FolderKey": "rk", "FolderPassphrase": "rp", "FolderPassphraseSignature": "rps", "FolderHashKey": "rhk"}, &vol); err != nil {
		return nil, err
	}
	root, err := c.myFilesRoot()
	if err != nil {
		return nil, err
	}
	u := &User{Name: name, Email: a.Email, Volume: vol.Volume.ID, Root: root}
	c.email, c.volume = u.Email, u.Volume

	// root/ projects/ projects/2026/ with a file at each level, a renamed
	// file and a trashed one.
	projects, err := c.folder(root, "projects")
	if err != nil {
		return nil, err
	}
	year, err := c.folder(projects.LinkID, "2026")
	if err != nil {
		return nil, err
	}
	u.Items = append(u.Items, *projects, *year)
	for _, f := range []struct{ parent, name string }{
		{root, "readme.txt"}, {projects.LinkID, "plan.docx"}, {year.LinkID, "budget.xlsx"},
		{root, "draft.txt"}, {root, "old.bin"},
	} {
		it, err := c.file(f.parent, f.name)
		if err != nil {
			return nil, err
		}
		u.Items = append(u.Items, *it)
	}
	// Rename draft.txt, then trash old.bin.
	draft := &u.Items[len(u.Items)-2]
	newName, newHash := "enc:final.txt", "hash:final.txt"
	if err := c.ok("PUT", "/drive/v2/volumes/"+c.volume+"/links/"+draft.LinkID+"/rename", J{
		"Name": newName, "Hash": newHash, "OriginalHash": draft.Hash, "NameSignatureEmail": c.email}, nil); err != nil {
		return nil, fmt.Errorf("rename: %w", err)
	}
	draft.Name, draft.Hash = newName, newHash
	old := &u.Items[len(u.Items)-1]
	if err := c.ok("POST", "/drive/v2/volumes/"+c.volume+"/trash_multiple", J{"LinkIDs": []string{old.LinkID}}, nil); err != nil {
		return nil, fmt.Errorf("trash: %w", err)
	}
	old.Trashed = true
	// Read everything back on the old release too, so a failure in check
	// is the upgrade's and not the seed's.
	return u, c.verify(*u)
}

func (c *client) checkUser(u User, password string) error {
	if err := c.login(u.Name, password); err != nil {
		return fmt.Errorf("sign in after the upgrade: %w", err)
	}
	c.email, c.volume = u.Email, u.Volume
	if err := c.ok("GET", "/core/v4/users", nil, nil); err != nil {
		return err
	}
	root, err := c.myFilesRoot()
	if err != nil {
		return err
	}
	if root != u.Root {
		return fmt.Errorf("my files root is %s, was %s", root, u.Root)
	}
	if err := c.verify(u); err != nil {
		return err
	}
	// The upgraded schema takes new writes.
	var parent string
	for _, it := range u.Items {
		if it.Folder {
			parent = it.LinkID
		}
	}
	it, err := c.file(parent, fmt.Sprintf("after-upgrade-%d.bin", time.Now().UnixNano()))
	if err != nil {
		return fmt.Errorf("upload after the upgrade: %w", err)
	}
	return c.verifyFile(*it)
}

// verify checks every item: listed under its parent (or in the trash),
// with its name, and for files, with the same bytes.
func (c *client) verify(u User) error {
	children := map[string][]string{}
	for _, it := range u.Items {
		if _, ok := children[it.Parent]; !ok {
			ids, err := c.children(it.Parent)
			if err != nil {
				return err
			}
			children[it.Parent] = ids
		}
	}
	trash, err := c.trash()
	if err != nil {
		return err
	}
	ids := []string{}
	for _, it := range u.Items {
		ids = append(ids, it.LinkID)
		listed := slices.Contains(children[it.Parent], it.LinkID)
		trashed := slices.Contains(trash, it.LinkID)
		switch {
		case it.Trashed && !trashed:
			return fmt.Errorf("%s: no longer in the trash", it.LinkID)
		case !it.Trashed && !listed:
			return fmt.Errorf("%s: no longer listed in folder %s", it.LinkID, it.Parent)
		}
	}
	var links struct {
		Links []struct {
			Link struct {
				LinkID, ParentLinkID, Name string
				NameHash                   *string
				State                      int
			}
		}
	}
	if err := c.ok("POST", "/drive/v2/volumes/"+c.volume+"/links", J{"LinkIDs": ids}, &links); err != nil {
		return err
	}
	got := map[string]int{}
	for i, l := range links.Links {
		got[l.Link.LinkID] = i
	}
	for _, it := range u.Items {
		i, ok := got[it.LinkID]
		if !ok {
			return fmt.Errorf("%s: missing from the links batch", it.LinkID)
		}
		l := links.Links[i].Link
		wantState := 1
		if it.Trashed {
			wantState = 2
		}
		if l.ParentLinkID != it.Parent || l.Name != it.Name || l.NameHash == nil || *l.NameHash != it.Hash || l.State != wantState {
			return fmt.Errorf("%s: link is parent=%s name=%q hash=%v state=%d, want parent=%s name=%q hash=%q state=%d",
				it.LinkID, l.ParentLinkID, l.Name, l.NameHash, l.State, it.Parent, it.Name, it.Hash, wantState)
		}
		if !it.Folder {
			if err := c.verifyFile(it); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *client) verifyFile(it Item) error {
	var rev struct {
		Revision struct {
			Blocks []struct {
				Index          int
				BareURL, Token string
			}
		}
	}
	if err := c.ok("GET", "/drive/v2/volumes/"+c.volume+"/files/"+it.LinkID+"/revisions/"+it.RevisionID, nil, &rev); err != nil {
		return err
	}
	if len(rev.Revision.Blocks) == 0 {
		return fmt.Errorf("%s: revision %s has no blocks", it.LinkID, it.RevisionID)
	}
	h := sha256.New()
	for _, b := range rev.Revision.Blocks {
		req, err := http.NewRequest("GET", c.blockURL(b.BareURL), nil)
		if err != nil {
			return err
		}
		req.Header.Set("pm-storage-token", b.Token)
		resp, err := c.hc.Do(req)
		if err != nil {
			return err
		}
		_, err = io.Copy(h, resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("%s: block %d: HTTP %d", it.LinkID, b.Index, resp.StatusCode)
		}
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != it.SHA256 {
		return fmt.Errorf("%s: content is %s, was %s", it.LinkID, sum, it.SHA256)
	}
	return nil
}

// blockURL points a block URL at the server under test: the server builds
// it from its public URL, which in a test is not where it listens.
func (c *client) blockURL(bare string) string {
	if i := strings.Index(bare, "/storage/blocks/"); i >= 0 {
		return c.base + bare[i:]
	}
	return bare
}

type client struct {
	hc             *http.Client
	base, uid, tok string
	email, volume  string
}

func newClient(base string) *client {
	return &client{hc: &http.Client{Timeout: 60 * time.Second}, base: strings.TrimRight(base, "/")}
}

func (c *client) do(method, path string, body io.Reader, ctype string, out any) error {
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("x-pm-appversion", "web-drive@5.0.0")
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var env struct{ Code int }
	json.Unmarshal(raw, &env)
	if resp.StatusCode != 200 || (env.Code != 1000 && env.Code != 1001) {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(raw[:min(len(raw), 300)]))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (c *client) ok(method, path string, body J, out any) error {
	var rd io.Reader
	ctype := ""
	if body != nil {
		b, _ := json.Marshal(body)
		rd, ctype = bytes.NewReader(b), "application/json"
	}
	return c.do(method, path, rd, ctype, out)
}

func (c *client) login(name, password string) error {
	var info struct {
		Version                                    int
		Salt, Modulus, ServerEphemeral, SRPSession string
	}
	if err := c.ok("POST", "/core/v4/auth/info", J{"Username": name}, &info); err != nil {
		return err
	}
	auth, err := srp.NewAuth(info.Version, name, []byte(password), info.Salt, info.Modulus, info.ServerEphemeral)
	if err != nil {
		return err
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		return err
	}
	var res struct{ UID, AccessToken string }
	if err := c.ok("POST", "/core/v4/auth", J{"Username": name, "SRPSession": info.SRPSession,
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof)}, &res); err != nil {
		return err
	}
	c.uid, c.tok = res.UID, res.AccessToken
	return nil
}

func (c *client) myFilesRoot() (string, error) {
	var my struct {
		Link struct{ Link struct{ LinkID string } }
	}
	if err := c.ok("GET", "/drive/v2/shares/my-files", nil, &my); err != nil {
		return "", err
	}
	return my.Link.Link.LinkID, nil
}

func (c *client) children(folder string) ([]string, error) {
	var ids []string
	anchor := ""
	for {
		var out struct {
			LinkIDs  []string
			AnchorID *string
			More     bool
		}
		path := "/drive/v2/volumes/" + c.volume + "/folders/" + folder + "/children"
		if anchor != "" {
			path += "?AnchorID=" + anchor
		}
		if err := c.ok("GET", path, nil, &out); err != nil {
			return nil, err
		}
		ids = append(ids, out.LinkIDs...)
		if !out.More || out.AnchorID == nil {
			return ids, nil
		}
		anchor = *out.AnchorID
	}
}

func (c *client) trash() ([]string, error) {
	var out struct{ TrashedLinkIDs []string }
	err := c.ok("GET", "/drive/v2/volumes/"+c.volume+"/trash?PageSize=500", nil, &out)
	return out.TrashedLinkIDs, err
}

func (c *client) folder(parent, name string) (*Item, error) {
	it := &Item{Parent: parent, Name: "enc:" + name, Hash: "hash:" + name, Folder: true}
	var out struct{ Folder struct{ ID string } }
	if err := c.ok("POST", "/drive/v2/volumes/"+c.volume+"/folders", J{
		"ParentLinkID": parent, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": c.email, "Name": it.Name, "Hash": it.Hash}, &out); err != nil {
		return nil, fmt.Errorf("create folder %s: %w", name, err)
	}
	it.LinkID = out.Folder.ID
	return it, nil
}

// file uploads a small file of random bytes, as the web client does for
// files of one block.
func (c *client) file(parent, name string) (*Item, error) {
	it := &Item{Parent: parent, Name: "enc:" + name, Hash: "hash:" + name}
	ckp := random(64)
	block := random(4096 + int(random(1)[0])*200)
	tok := make([]byte, 32)
	for i := range tok {
		tok[i] = ckp[32+i] ^ block[i]
	}
	meta := J{"ParentLinkID": parent, "Name": it.Name, "NameHash": it.Hash, "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": c.email, "NodeKey": "k", "MIMEType": "application/octet-stream", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": base64.StdEncoding.EncodeToString(tok), "XAttr": "x", "ChecksumVerified": true}
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, _ := mw.CreateFormFile("Metadata", "Metadata")
	json.NewEncoder(fw).Encode(meta)
	fw, _ = mw.CreateFormFile("ContentBlock", "ContentBlock")
	fw.Write(block)
	mw.Close()
	var out struct{ LinkID, RevisionID string }
	if err := c.do("POST", "/drive/v2/volumes/"+c.volume+"/files/small", buf, mw.FormDataContentType(), &out); err != nil {
		return nil, fmt.Errorf("upload %s: %w", name, err)
	}
	sum := sha256.Sum256(block)
	it.LinkID, it.RevisionID, it.SHA256 = out.LinkID, out.RevisionID, hex.EncodeToString(sum[:])
	return it, nil
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}
