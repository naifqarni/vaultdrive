package server_test

import (
	"net/http"
	"net/url"
	"sync"
)

// The tests' browser for single sign-on: the server ties each sign-in to
// the browser that started it with a cookie (ssoBrowserCookie), and only
// that browser's callback and response token count. The test helpers that
// walk a sign-in call ssoBrowserSend before each request and ssoBrowserSaw
// after it, which carry the cookie from the start to the callback (by the
// state the provider is sent) and on to POST /core/v4/auth (by the
// response token).
var ssoBrowser sync.Map // "state:"+state or "token:"+token -> cookie value

const ssoBrowserCookieName = "sso-browser"

func ssoBrowserSend(req *http.Request, responseToken string) {
	key := ""
	if responseToken != "" {
		key = "token:" + responseToken
	} else if st := req.URL.Query().Get("state"); st != "" {
		key = "state:" + st
	}
	if key == "" {
		return
	}
	if v, ok := ssoBrowser.Load(key); ok {
		req.AddCookie(&http.Cookie{Name: ssoBrowserCookieName, Value: v.(string)})
	}
}

func ssoBrowserSaw(req *http.Request, res *http.Response) {
	cookie := ""
	for _, ck := range res.Cookies() {
		if ck.Name == ssoBrowserCookieName {
			cookie = ck.Value
		}
	}
	if cookie == "" {
		if ck, err := req.Cookie(ssoBrowserCookieName); err == nil {
			cookie = ck.Value
		}
	}
	if cookie == "" {
		return
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		return
	}
	if st := loc.Query().Get("state"); st != "" {
		ssoBrowser.Store("state:"+st, cookie)
	}
	if frag, err := url.ParseQuery(loc.Fragment); err == nil && frag.Get("token") != "" {
		ssoBrowser.Store("token:"+frag.Get("token"), cookie)
	}
}
