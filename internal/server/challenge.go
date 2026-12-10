package server

import "net/http"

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
// embedded the frame: its origin is taken from document.referrer and
// confirmed by the parent's env.loaded message.
const challengeFrameHTML = `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Challenge</title><style id="s"></style></head>
<body><div id="root"></div>
<script>
(function () {
  var params = new URLSearchParams(location.search);
  var name = params.get('Name') || 'challenge';
  if (params.get('Dir')) document.documentElement.dir = params.get('Dir');
  var parentOrigin = '';
  try { parentOrigin = new URL(document.referrer).origin; } catch (e) {}
  if (!parentOrigin || window.parent === window) return;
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

func (s *Server) challengeRoutes() {
	for _, pattern := range []string{"GET /challenge/v4/html", "GET /challenge/v5/html"} {
		s.routes = append(s.routes, pattern)
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Write([]byte(challengeFrameHTML))
			if s.OnSuccess != nil {
				s.OnSuccess(pattern)
			}
		})
	}
}
