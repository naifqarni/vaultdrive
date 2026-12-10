package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Moving from Nextcloud (docs/nextcloud-migration.md), a vaultdrive extension
// no Proton client calls. When a user first opens Drive, the web app asks
// whether they want to bring their files over from the organization's
// Nextcloud server (Config.NextcloudURL). If they do, the browser signs in to
// Nextcloud (Nextcloud's Login Flow v2, so single sign-on works, or an app
// password), lists the user's files, downloads each one, encrypts it and its
// name with the user's keys and uploads it into Drive, as any upload is.
//
// The routes below only relay between the browser and Nextcloud, because
// Nextcloud answers no cross-origin requests by default. The relay reaches
// the one Nextcloud server the operator named, and nothing else. It keeps
// nothing: no credentials (the browser sends the app password with each
// request), no names and no file contents, which pass through as a stream.
// What the server stores is the state of the move and the counts the
// browser reports (nextcloud_migrations).

// Migration states, as served in State.
const (
	ncNotAsked   = ""
	ncLater      = "later"
	ncDeclined   = "declined"
	ncInProgress = "in_progress"
	ncDone       = "done"
)

// ncAskAgainAfter is how long "Not now" holds before the web app asks again.
const ncAskAgainAfter = 7 * 24 * time.Hour

// ncHeader carries the Nextcloud login name and app password, as
// base64("login:password"), on every relayed request. The server sends it on
// to Nextcloud as HTTP basic authentication and forgets it.
const ncHeader = "X-Nextcloud-Auth"

// ncMaxListing bounds a folder listing the relay reads from Nextcloud.
const ncMaxListing = 64 << 20

var ncHTTP = &http.Client{
	Timeout: 0, // file downloads can be long; each request carries the caller's context
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // never follow Nextcloud elsewhere
	},
}

var errNCOff = errf(http.StatusNotFound, codeNotExists, "Moving from Nextcloud is not set up on this server")

func (s *Server) nextcloudRoutes() {
	s.handle("GET /drive/v2/migration/nextcloud", true, s.ncGetState)
	s.handle("PUT /drive/v2/migration/nextcloud", true, s.ncPutState)
	s.handle("POST /drive/v2/migration/nextcloud/login", true, s.ncLoginStart)
	s.handle("POST /drive/v2/migration/nextcloud/login/poll", true, s.ncLoginPoll)
	s.handle("POST /drive/v2/migration/nextcloud/connect", true, s.ncConnect)
	s.handle("POST /drive/v2/migration/nextcloud/list", true, s.ncList)
	s.handle("POST /drive/v2/migration/nextcloud/shares", true, s.ncShares)
	s.handle("POST /drive/v2/migration/nextcloud/disconnect", true, s.ncDisconnect)
	s.rawAuthRoute("GET /drive/v2/migration/nextcloud/file", s.ncFile)
}

// rawAuthRoute registers a signed-in route that writes its own answer, such
// as a stream.
func (s *Server) rawAuthRoute(pattern string, h func(c *ctx) error) {
	s.routes = append(s.routes, pattern)
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		c := &ctx{s: s, w: w, r: r}
		defer func() { infoOf(r).userID = c.userID }()
		for _, check := range []func(*ctx) error{s.authenticate, s.allowSession, s.allowTenant} {
			if err := check(c); err != nil {
				s.writeErr(w, r, err)
				return
			}
		}
		if err := h(c); err != nil {
			s.writeErr(w, r, err)
			return
		}
		if s.OnSuccess != nil {
			s.OnSuccess(pattern)
		}
	})
}

// nextcloudBase is the configured Nextcloud URL without a trailing slash, or
// "" when moving from Nextcloud is off.
func (s *Server) nextcloudBase() string {
	return strings.TrimRight(s.cfg.NextcloudURL, "/")
}

type ncState struct {
	State                             string
	Folders, Files, Bytes             int64
	DoneFiles, DoneBytes, FailedFiles int64
	SharesDone, SharesSkipped         int64
	Started, Updated, Finished        int64
}

func loadNCState(q querier, userID string) (ncState, error) {
	var st ncState
	err := q.QueryRow(`SELECT state, folders, files, bytes, done_files, done_bytes, failed_files, shares_done, shares_skipped, started, updated, finished
		FROM nextcloud_migrations WHERE user_id=?`, userID).Scan(&st.State, &st.Folders, &st.Files, &st.Bytes, &st.DoneFiles, &st.DoneBytes,
		&st.FailedFiles, &st.SharesDone, &st.SharesSkipped, &st.Started, &st.Updated, &st.Finished)
	if errors.Is(err, sql.ErrNoRows) {
		return ncState{}, nil
	}
	return st, err
}

func (s *Server) ncStateJSON(st ncState) J {
	available := s.nextcloudBase() != ""
	// Ask when the user has not answered yet, again a while after "Not now",
	// and offer to go on with a move that did not finish.
	prompt := available && (st.State == ncNotAsked || st.State == ncInProgress ||
		(st.State == ncLater && s.now().Sub(time.Unix(st.Updated, 0)) >= ncAskAgainAfter))
	return J{"Migration": J{
		"Available": available, "ServerURL": s.nextcloudBase(), "Prompt": prompt,
		"State": st.State, "Folders": st.Folders, "Files": st.Files, "Bytes": st.Bytes,
		"DoneFiles": st.DoneFiles, "DoneBytes": st.DoneBytes, "FailedFiles": st.FailedFiles,
		"SharesDone": st.SharesDone, "SharesSkipped": st.SharesSkipped,
		"Started": st.Started, "Updated": st.Updated, "Finished": st.Finished,
	}}
}

func (s *Server) ncGetState(c *ctx) (J, error) {
	st, err := loadNCState(s.st.DB, c.userID)
	if err != nil {
		return nil, err
	}
	return s.ncStateJSON(st), nil
}

// ncPutState records the user's answer and the progress the browser reports.
// Fields left out keep their value; counts may only be zero or more.
func (s *Server) ncPutState(c *ctx) (J, error) {
	var req struct {
		State                             *string
		Folders, Files, Bytes             *int64
		DoneFiles, DoneBytes, FailedFiles *int64
		SharesDone, SharesSkipped         *int64
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.State != nil && !slices.Contains([]string{ncLater, ncDeclined, ncInProgress, ncDone}, *req.State) {
		return nil, errBadInput
	}
	counts := []*int64{req.Folders, req.Files, req.Bytes, req.DoneFiles, req.DoneBytes, req.FailedFiles, req.SharesDone, req.SharesSkipped}
	for _, n := range counts {
		if n != nil && *n < 0 {
			return nil, errBadInput
		}
	}
	var st ncState
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var err error
		if st, err = loadNCState(tx, c.userID); err != nil {
			return err
		}
		now := s.now().Unix()
		if req.State != nil && *req.State != st.State {
			switch *req.State {
			case ncInProgress:
				if st.State != ncInProgress {
					st.Started, st.Finished = now, 0
				}
			case ncDone:
				st.Finished = now
			}
			st.State = *req.State
		}
		set := func(dst *int64, v *int64) {
			if v != nil {
				*dst = *v
			}
		}
		set(&st.Folders, req.Folders)
		set(&st.Files, req.Files)
		set(&st.Bytes, req.Bytes)
		set(&st.DoneFiles, req.DoneFiles)
		set(&st.DoneBytes, req.DoneBytes)
		set(&st.FailedFiles, req.FailedFiles)
		set(&st.SharesDone, req.SharesDone)
		set(&st.SharesSkipped, req.SharesSkipped)
		st.Updated = now
		_, err = tx.Exec(`INSERT INTO nextcloud_migrations(user_id,state,folders,files,bytes,done_files,done_bytes,failed_files,shares_done,shares_skipped,started,updated,finished)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(user_id) DO UPDATE SET state=excluded.state, folders=excluded.folders, files=excluded.files, bytes=excluded.bytes,
			done_files=excluded.done_files, done_bytes=excluded.done_bytes, failed_files=excluded.failed_files, shares_done=excluded.shares_done,
			shares_skipped=excluded.shares_skipped, started=excluded.started, updated=excluded.updated, finished=excluded.finished`,
			c.userID, st.State, st.Folders, st.Files, st.Bytes, st.DoneFiles, st.DoneBytes, st.FailedFiles, st.SharesDone, st.SharesSkipped,
			st.Started, st.Updated, st.Finished)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.ncStateJSON(st), nil
}

// ---- Relay ----

type ncCreds struct{ login, password string }

// ncCredentials reads the X-Nextcloud-Auth header.
func ncCredentials(c *ctx) (ncCreds, error) {
	raw, err := base64.StdEncoding.DecodeString(c.r.Header.Get(ncHeader))
	if err != nil {
		return ncCreds{}, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Sign in to Nextcloud first")
	}
	login, pw, ok := strings.Cut(string(raw), ":")
	if !ok || login == "" || pw == "" {
		return ncCreds{}, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Sign in to Nextcloud first")
	}
	return ncCreds{login, pw}, nil
}

// ncRequest sends one request to the configured Nextcloud server. ref is
// relative to its base URL and must already be escaped.
func (s *Server) ncRequest(c *ctx, method, ref string, body io.Reader, creds *ncCreds, hdr map[string]string) (*http.Response, error) {
	base := s.nextcloudBase()
	if base == "" {
		return nil, errNCOff
	}
	req, err := http.NewRequestWithContext(c.Context(), method, base+ref, body)
	if err != nil {
		return nil, err
	}
	if creds != nil {
		req.SetBasicAuth(creds.login, creds.password)
	}
	req.Header.Set("OCS-APIRequest", "true")
	req.Header.Set("User-Agent", "vaultdrive-migration")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := ncHTTP.Do(req)
	if err != nil {
		if c.Context().Err() != nil {
			return nil, c.Context().Err()
		}
		s.log.Warn("nextcloud unreachable", "err", err)
		return nil, errf(http.StatusBadGateway, codeInvalidRequirements, "The Nextcloud server can't be reached")
	}
	return resp, nil
}

// ncFail turns a Nextcloud error status into an answer for the browser.
func ncFail(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errf(http.StatusUnprocessableEntity, codeWrongCredentials, "Nextcloud did not accept the sign-in; sign in again")
	case http.StatusNotFound:
		return errf(http.StatusUnprocessableEntity, codeNotExists, "Not found in Nextcloud")
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return errf(http.StatusTooManyRequests, codeTooManyAttempts, "Nextcloud is busy; try again in a moment")
	}
	return errf(http.StatusBadGateway, codeInvalidRequirements, fmt.Sprintf("Nextcloud answered %d", resp.StatusCode))
}

// ncLoginStart starts Nextcloud's Login Flow v2: the browser opens LoginURL,
// the person signs in to Nextcloud (through single sign-on if it has it) and
// grants access, and ncLoginPoll then collects an app password.
func (s *Server) ncLoginStart(c *ctx) (J, error) {
	resp, err := s.ncRequest(c, "POST", "/index.php/login/v2", nil, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ncFail(resp)
	}
	var out struct {
		Poll  struct{ Token string }
		Login string
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.Poll.Token == "" || out.Login == "" {
		return nil, errf(http.StatusBadGateway, codeInvalidRequirements, "Nextcloud did not start a sign-in")
	}
	return J{"LoginURL": out.Login, "Token": out.Poll.Token}, nil
}

// ncLoginPoll asks Nextcloud whether the sign-in started by ncLoginStart is
// done. Done is false until it is; the app password is answered once.
func (s *Server) ncLoginPoll(c *ctx) (J, error) {
	var req struct{ Token string }
	if err := c.body(&req); err != nil || req.Token == "" {
		return nil, errBadInput
	}
	form := url.Values{"token": {req.Token}}
	resp, err := s.ncRequest(c, "POST", "/index.php/login/v2/poll", strings.NewReader(form.Encode()), nil,
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return J{"Done": false}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, ncFail(resp)
	}
	var out struct{ LoginName, AppPassword string }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.LoginName == "" || out.AppPassword == "" {
		return nil, errf(http.StatusBadGateway, codeInvalidRequirements, "Nextcloud did not finish the sign-in")
	}
	return J{"Done": true, "LoginName": out.LoginName, "AppPassword": out.AppPassword}, nil
}

// ocsData decodes the data of an OCS answer.
func ocsData(r io.Reader, v any) error {
	var env struct {
		OCS struct {
			Data json.RawMessage `json:"data"`
		} `json:"ocs"`
	}
	if err := json.NewDecoder(io.LimitReader(r, ncMaxListing)).Decode(&env); err != nil {
		return err
	}
	return json.Unmarshal(env.OCS.Data, v)
}

// ncConnect checks the credentials and answers who they belong to: the
// Nextcloud user ID names the user's WebDAV folder, and the used space says
// how much there is to move.
func (s *Server) ncConnect(c *ctx) (J, error) {
	creds, err := ncCredentials(c)
	if err != nil {
		return nil, err
	}
	resp, err := s.ncRequest(c, "GET", "/ocs/v2.php/cloud/user?format=json", nil, &creds, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ncFail(resp)
	}
	var u struct {
		ID          string `json:"id"`
		DisplayName string `json:"display-name"`
		Email       string `json:"email"`
		Quota       struct {
			Used json.Number `json:"used"`
		} `json:"quota"`
	}
	if err := ocsData(resp.Body, &u); err != nil || u.ID == "" {
		return nil, errf(http.StatusBadGateway, codeInvalidRequirements, "Nextcloud did not say who is signed in")
	}
	used, _ := u.Quota.Used.Int64()
	return J{"User": J{"ID": u.ID, "DisplayName": u.DisplayName, "Email": u.Email, "UsedSpace": used}}, nil
}

// ncDavPath is the escaped WebDAV path of p in the files of Nextcloud user
// uid. p is a path inside those files, "/" being their top.
func ncDavPath(uid, p string) (string, error) {
	if uid == "" || strings.ContainsAny(uid, "/\\") || uid == "." || uid == ".." {
		return "", errBadInput
	}
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) {
		return "", errBadInput
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return "", errBadInput
		}
	}
	segs := strings.Split(strings.Trim(path.Clean(p), "/"), "/")
	out := "/remote.php/dav/files/" + url.PathEscape(uid)
	for _, seg := range segs {
		if seg != "" {
			out += "/" + url.PathEscape(seg)
		}
	}
	return out, nil
}

const ncPropfind = `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="http://nextcloud.org/ns">
 <d:prop>
  <d:resourcetype/><d:getcontentlength/><d:getlastmodified/><d:getcontenttype/><d:getetag/>
  <oc:fileid/><oc:size/><oc:permissions/>
 </d:prop>
</d:propfind>`

type ncMultistatus struct {
	Responses []struct {
		Href     string `xml:"href"`
		Propstat []struct {
			Status string `xml:"status"`
			Prop   struct {
				ResourceType struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
				ContentLength string `xml:"getcontentlength"`
				LastModified  string `xml:"getlastmodified"`
				ContentType   string `xml:"getcontenttype"`
				ETag          string `xml:"getetag"`
				FileID        string `xml:"fileid"`
				Size          string `xml:"size"`
				Permissions   string `xml:"permissions"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

// ncList lists one Nextcloud folder: its files and folders, one level down.
// The browser walks the tree itself, a folder at a time, so a large tree
// needs no single huge answer and the walk can show its progress.
func (s *Server) ncList(c *ctx) (J, error) {
	creds, err := ncCredentials(c)
	if err != nil {
		return nil, err
	}
	var req struct{ User, Path string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	dav, err := ncDavPath(req.User, req.Path)
	if err != nil {
		return nil, err
	}
	resp, err := s.ncRequest(c, "PROPFIND", dav+"/", strings.NewReader(ncPropfind), &creds,
		map[string]string{"Depth": "1", "Content-Type": "application/xml; charset=utf-8"})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, ncFail(resp)
	}
	var ms ncMultistatus
	if err := xml.NewDecoder(io.LimitReader(resp.Body, ncMaxListing)).Decode(&ms); err != nil {
		return nil, errf(http.StatusBadGateway, codeInvalidRequirements, "Nextcloud sent a listing that can't be read")
	}
	prefix := "/remote.php/dav/files/" + req.User
	self := strings.TrimRight(path.Clean("/"+strings.Trim(req.Path, "/")), "/")
	items := []J{}
	for _, r := range ms.Responses {
		href, err := url.PathUnescape(r.Href)
		if err != nil {
			continue
		}
		// The href may carry the web root Nextcloud is served under.
		i := strings.Index(href, prefix)
		if i < 0 {
			continue
		}
		p := strings.TrimRight(href[i+len(prefix):], "/")
		if p == self || p == "" {
			continue // the folder itself
		}
		for _, ps := range r.Propstat {
			if !strings.Contains(ps.Status, " 200 ") {
				continue
			}
			pr := ps.Prop
			isDir := pr.ResourceType.Collection != nil
			size, _ := strconv.ParseInt(pr.ContentLength, 10, 64)
			if isDir {
				size, _ = strconv.ParseInt(pr.Size, 10, 64)
			}
			var mod int64
			if t, err := http.ParseTime(pr.LastModified); err == nil {
				mod = t.Unix()
			}
			items = append(items, J{
				"Path": p, "Name": path.Base(p), "IsFolder": isDir, "Size": size, "ModifyTime": mod,
				"MIMEType": pr.ContentType, "ETag": strings.Trim(pr.ETag, `"`), "FileID": pr.FileID,
			})
			break
		}
	}
	return J{"Items": items}, nil
}

// ncFile streams one file from Nextcloud to the browser, untouched. The
// browser encrypts it before it uploads it to Drive.
func (s *Server) ncFile(c *ctx) error {
	creds, err := ncCredentials(c)
	if err != nil {
		return err
	}
	q := c.r.URL.Query()
	dav, err := ncDavPath(q.Get("User"), q.Get("Path"))
	if err != nil {
		return err
	}
	if dav == "/remote.php/dav/files/"+url.PathEscape(q.Get("User")) {
		return errBadInput // the top folder, not a file
	}
	hdr := map[string]string{}
	// Picking up an interrupted download where it stopped.
	if rg := c.r.Header.Get("Range"); strings.HasPrefix(rg, "bytes=") {
		hdr["Range"] = rg
	}
	resp, err := s.ncRequest(c, "GET", dav, nil, &creds, hdr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return ncFail(resp)
	}
	h := c.w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	for _, k := range []string{"Content-Length", "Content-Range", "Last-Modified", "ETag", "Accept-Ranges"} {
		if v := resp.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	c.w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(c.w, resp.Body)
	return nil
}

// ncShares lists what the user shared in Nextcloud, so the browser can share
// the moved files the same way. Email is the address to invite: Nextcloud's
// own when it has one, else that of the vaultdrive account of the same name.
func (s *Server) ncShares(c *ctx) (J, error) {
	creds, err := ncCredentials(c)
	if err != nil {
		return nil, err
	}
	resp, err := s.ncRequest(c, "GET", "/ocs/v2.php/apps/files_sharing/api/v1/shares?format=json&reshares=false", nil, &creds, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ncFail(resp)
	}
	var shares []struct {
		ShareType            int             `json:"share_type"`
		Path                 string          `json:"path"`
		ItemType             string          `json:"item_type"`
		ShareWith            json.RawMessage `json:"share_with"`
		ShareWithDisplayName string          `json:"share_with_displayname"`
		ShareWithUnique      string          `json:"share_with_displayname_unique"`
		Permissions          int             `json:"permissions"`
		Expiration           *string         `json:"expiration"`
		Password             json.RawMessage `json:"password"`
		Label                string          `json:"label"`
	}
	if err := ocsData(resp.Body, &shares); err != nil {
		return nil, errf(http.StatusBadGateway, codeInvalidRequirements, "Nextcloud sent a share list that can't be read")
	}
	out := []J{}
	for _, sh := range shares {
		var with string
		_ = json.Unmarshal(sh.ShareWith, &with)
		email := ""
		switch {
		case strings.Contains(sh.ShareWithUnique, "@"):
			email = sh.ShareWithUnique
		case strings.Contains(with, "@"):
			email = with
		case sh.ShareType == 0 && with != "":
			if email, err = s.ncLocalEmail(c, with); err != nil {
				return nil, err
			}
		}
		var exp int64
		if sh.Expiration != nil {
			if t, err := time.Parse("2006-01-02 15:04:05", *sh.Expiration); err == nil {
				exp = t.Unix()
			}
		}
		hasPassword := len(sh.Password) > 0 && string(sh.Password) != "null" && string(sh.Password) != `""`
		out = append(out, J{
			"Path": sh.Path, "IsFolder": sh.ItemType == "folder", "ShareType": sh.ShareType,
			"ShareWith": with, "DisplayName": sh.ShareWithDisplayName, "Email": strings.ToLower(email),
			"Permissions": sh.Permissions, "ExpireTime": exp, "HasPassword": hasPassword, "Label": sh.Label,
		})
	}
	return J{"Shares": out}, nil
}

// ncLocalEmail is the first address of the vaultdrive account called name,
// or "" when there is none.
func (s *Server) ncLocalEmail(c *ctx, name string) (string, error) {
	var email string
	err := s.st.DB.QueryRowContext(c.Context(), `SELECT a.email FROM addresses a JOIN users u ON u.id=a.user_id
		WHERE u.name=? ORDER BY a.ord LIMIT 1`, name).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return email, err
}

// ncDisconnect deletes the app password in Nextcloud once the move is over,
// so no access to the user's Nextcloud is left behind.
func (s *Server) ncDisconnect(c *ctx) (J, error) {
	creds, err := ncCredentials(c)
	if err != nil {
		return nil, err
	}
	resp, err := s.ncRequest(c, "DELETE", "/ocs/v2.php/core/apppassword?format=json", nil, &creds, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// A password the person typed in (not an app password) can't be deleted
	// this way; Nextcloud answers 403, and there is nothing to clean up.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		return nil, ncFail(resp)
	}
	return J{"Deleted": resp.StatusCode == http.StatusOK}, nil
}
