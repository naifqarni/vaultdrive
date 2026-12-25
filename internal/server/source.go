package server

import (
	"net/http"
	"net/url"
	"strings"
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
		target := sourceURL(s.cfg.SourceURL, Version)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, target, http.StatusFound)
		if s.OnSuccess != nil {
			s.OnSuccess("GET /source")
		}
	})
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
