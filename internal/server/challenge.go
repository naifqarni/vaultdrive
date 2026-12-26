package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// The anti-abuse challenge frame (GET /challenge/v4/html and /challenge/v5/html).
//
// Proton's sign-up form renders its username field inside an iframe served by
// the API ("challenge v4"). The parent page sends the form's HTML and styles
// into the frame; the frame shows them, reports what the user types and
// clicks back to the parent, and on request answers with a fingerprint that
// Proton's API scores for abuse. Without the frame the sign-up page shows
// "We couldn't load this page". The sign-in page uses version 5, a hidden
// frame with the same handshake (init, load, onload) and the same answer to
// submit.broadcast; it sends typing as "events" messages, which are ignored.
//
// This server scores nothing, so the frame only implements the messaging
// (see packages/challenge/src/v4/ChallengeFrame.tsx in WebClients) and
// answers with an empty fingerprint. Messages go only to the page that
// embedded the frame: its origin is taken from document.referrer.
//
// The parent's "html" message is rendered as HTML in the API's origin, which
// on the apps' own hosts (drive.<domain>/api/...) is the app's origin. So
// only the web apps may embed the frame: the response's frame-ancestors
// names them (challengeFrameApps), and the frame talks only to a parent it
// recognises as one of them (its own origin, or one of the same hosts, same
// scheme). Any other site could otherwise frame it, send it <img
// onerror=...> and run script as Drive.
//
// The script is the same for every host (the app hosts are in the JSON block
// before it), so the web apps' Content-Security-Policy can allow it by its
// hash (app_headers in web/Caddyfile; TestChallengeScriptHashInAppPolicy):
// the policy reaches this page too, and no other inline script runs, which
// also keeps an "html" message's <img onerror=...> from running.
const challengeFrameHTML = `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Challenge</title><style id="s"></style></head>
<body><div id="root"></div>
<script type="application/json" id="apps">__APPS__</script>
<script>
(function () {
  var params = new URLSearchParams(location.search);
  var name = params.get('Name') || 'challenge';
  if (params.get('Dir')) document.documentElement.dir = params.get('Dir');
  var parentOrigin = '';
  try { parentOrigin = new URL(document.referrer).origin; } catch (e) {}
  if (!parentOrigin || window.parent === window) return;
  var apps = JSON.parse(document.getElementById('apps').textContent) || [];
  var ours = function (origin) {
    if (origin === location.origin) return true;
    var u = new URL(origin);
    return u.protocol === location.protocol && apps.indexOf(u.host) >= 0;
  };
  if (!ours(parentOrigin)) return;
  var send = function (msg) { window.parent.postMessage(msg, parentOrigin); };
  var root = document.getElementById('root');
  var observer;
  var sendRect = function () { send({ type: 'rect', payload: { height: document.body.scrollHeight } }); };
  var targetId = function (el) {
    while (el && el !== document.body) { if (el.id) return el.id; el = el.parentElement; }
    return '';
  };
  document.addEventListener('input', function (e) {
    if (e.target && e.target.id) send({ type: 'event', payload: { type: 'input', id: e.target.id, value: e.target.value } });
  }, true);
  document.addEventListener('keydown', function (e) {
    if (e.target && e.target.id) send({ type: 'event', payload: { type: 'keydown', id: e.target.id, key: e.key } });
  }, true);
  document.addEventListener('click', function (e) {
    var id = targetId(e.target);
    if (id) send({ type: 'event', payload: { type: 'click', id: id } });
  }, true);
  window.addEventListener('message', function (event) {
    if (event.source !== window.parent || event.origin !== parentOrigin) return;
    var data = event.data || {};
    if (data.type === 'load') {
      var p = data.payload || {};
      document.getElementById('s').textContent = p.stylesRoot || '';
      if (p.bodyClassName) document.body.className = p.bodyClassName;
      if (window.ResizeObserver) { observer = new ResizeObserver(sendRect); observer.observe(document.body); }
      send({ type: 'onload' });
    } else if (data.type === 'html') {
      var active = document.activeElement && document.activeElement.id;
      var start = document.activeElement && document.activeElement.selectionStart;
      root.innerHTML = data.payload || '';
      if (active) {
        var el = document.getElementById(active);
        if (el) { el.focus(); try { el.setSelectionRange(start, start); } catch (e) {} }
      }
      sendRect();
    } else if (data.type === 'focus') {
      var target = document.querySelector((data.payload || {}).selector || '');
      if (target) target.focus();
    } else if (data.type === 'submit.broadcast') {
      send({ type: 'child.message.data', data: { id: name, fingerprint: '' } });
    }
  });
  send({ type: 'init' });
})();
</script></body></html>`

// challengeScriptHash is the CSP source of the frame's one script ("sha256-..."): the
// frame's own policy allows it alone, and so does the apps' (TestChallengeScriptHashInAppPolicy).
var challengeScriptHash = func() string {
	body := challengeFrameHTML[strings.Index(challengeFrameHTML, "<script>\n")+len("<script>") : strings.LastIndex(challengeFrameHTML, "</script>")]
	sum := sha256.Sum256([]byte(body))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}()

func (s *Server) challengeRoutes() {
	for _, pattern := range []string{"GET /challenge/v4/html", "GET /challenge/v5/html"} {
		s.routes = append(s.routes, pattern)
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			apps := s.challengeFrameApps(r.Host)
			// Its own script alone runs, whatever HTML the parent sends.
			w.Header().Set("Content-Security-Policy", "frame-ancestors "+strings.Join(append([]string{"'self'"}, apps...), " ")+
				"; script-src '"+challengeScriptHash+"'; object-src 'none'; base-uri 'none'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			list, _ := json.Marshal(apps) // escapes <, > and &
			w.Write([]byte(strings.Replace(challengeFrameHTML, "__APPS__", string(list), 1)))
			if s.OnSuccess != nil {
				s.OnSuccess(pattern)
			}
		})
	}
}

var reHostPort = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+(:[0-9]{1,5})?$`)

// challengeFrameApps are the hosts (with the request's port) whose web
// apps may embed the challenge frame served on host, besides the host
// itself: drive., account. and calendar. of the domain the apps are under.
// That domain is host's parent when host is itself an app or API host
// (drive-api.x is embedded by drive.x, and drive.x/api by drive.x itself),
// or host when it is the configured address domain or an organization's
// verified base domain. Any other host (vault.duckdns.org, example.com)
// gets none: its first label is not ours, so its "siblings" (drive.duckdns.org,
// drive.com) may well be someone else's; nor does an app host under a public
// suffix (drive.duckdns.org, drive.co.uk), unless that suffix is the
// configured domain or a verified organization's.
func (s *Server) challengeFrameApps(host string) []string {
	if !reHostPort.MatchString(host) {
		return nil
	}
	name := hostName(host)
	port := ""
	if _, p, err := net.SplitHostPort(host); err == nil {
		port = ":" + p
	}
	base := ""
	ours := func(b string) bool { // the configured domain, or a verified organization's
		if d := hostName(s.cfg.Domain); d != "" && b == d {
			return true
		}
		_, ob, ok := s.hostOrgBase(&http.Request{Host: b})
		return ok && ob == b
	}
	if label, parent, _ := strings.Cut(name, "."); orgHostLabels[label] && (parent == "localhost" ||
		strings.Contains(parent, ".") && (!isPublicSuffix(parent) || ours(parent))) {
		// drive.duckdns.org or drive.co.uk: the parent is a public suffix,
		// whose account. and calendar. anyone may register.
		base = parent
	} else if ours(name) {
		base = name
	}
	if base == "" {
		return nil
	}
	var out []string
	for _, app := range []string{"drive.", "account.", "calendar."} {
		out = append(out, app+base+port)
	}
	return out
}

// isPublicSuffix reports whether name is a public suffix (com, co.uk,
// duckdns.org): its subdomains belong to whoever registers them.
func isPublicSuffix(name string) bool {
	ps, _ := publicsuffix.PublicSuffix(strings.ToLower(strings.TrimSuffix(name, ".")))
	return ps == strings.ToLower(strings.TrimSuffix(name, "."))
}
