package server

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Commit is the git commit the server was built from, set at build time with
// -ldflags "-X github.com/naifqarni/vaultdrive/internal/server.Commit=<sha>".
// GET /source prefers it to Version.
var Commit = ""

var (
	hexCommit   = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	trailingSHA = regexp.MustCompile(`(?:^|[-+_.])([0-9a-f]{7,40})$`)
)

// DefaultSourceURL is where the source of this server and its web apps is
// published. {version} is replaced by the running release (Version), or by
// "main" in a development build.
const DefaultSourceURL = "https://github.com/naifqarni/vaultdrive/tree/{version}"

// sourceRoutes serves GET /source, the offer of the Corresponding Source that
// section 13 of the GNU AGPL asks a network service to make to its users. It
// redirects to Config.SourceURL for the running version. An operator who runs
// a modified build must point SourceURL at their own source.
func (s *Server) sourceRoutes() {
	s.routes = append(s.routes, "GET /source")
	s.mux.HandleFunc("GET /source", func(w http.ResponseWriter, r *http.Request) {
		target := sourceURL(s.cfg.SourceURL, sourceRef(Commit, Version))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, target, http.StatusFound)
		if s.OnSuccess != nil {
			s.OnSuccess("GET /source")
		}
	})
}

// sourceRef is the git ref that holds the source of this build: the commit when
// the build recorded one, else a commit at the end of the version name (a
// deployment's image tag such as "main-94fb87a"), else the version itself (a
// release tag such as "v1.2.3"). "dev" and "" mean an unknown build: "main".
func sourceRef(commit, version string) string {
	if hexCommit.MatchString(commit) {
		return commit
	}
	if m := trailingSHA.FindStringSubmatch(version); m != nil {
		return m[1]
	}
	return version
}

// sourceURL fills {version} in tmpl (DefaultSourceURL when empty).
func sourceURL(tmpl, version string) string {
	if tmpl == "" {
		tmpl = DefaultSourceURL
	}
	if version == "" || version == "dev" {
		version = "main"
	}
	return strings.ReplaceAll(tmpl, "{version}", url.PathEscape(version))
}

// validSourceURL reports whether tmpl can be used as Config.SourceURL: an
// absolute https URL (http only for localhost tests is not offered).
func validSourceURL(tmpl string) bool {
	if tmpl == "" {
		return true
	}
	u, err := url.Parse(strings.ReplaceAll(tmpl, "{version}", "v"))
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}
