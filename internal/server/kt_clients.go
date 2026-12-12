package server

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
)

// What the web clients do with key transparency (docs/key-transparency.md,
// phase 4).
//
// Proton's web clients verify keys only on Proton's own domains, against a
// VRF key and a KT domain compiled in. The build patch
// (web/scripts/key-transparency.mjs) makes them take both from
// /kt/config.js, which each app's page loads before its code, and the
// server turns the clients' key transparency on with the Unleash toggles
// they read (KeyTransparencyLogOnly, KeyTransparencyShowUI) and, for
// warnings, the KT mail setting.

const (
	ktClientsOff  = "off"
	ktClientsLog  = "log"
	ktClientsWarn = "warn"
)

// ktClientMode checks the KTClients setting. Clients can verify epochs only
// when they have certificates, so log and warn need a KT domain. The default
// with one is log, not warn: epochs made before the domain was set have no
// certificate, and warnings users cannot act on teach them to ignore warnings,
// so warn is for after a clean run in log mode.
func ktClientMode(mode string, certs bool) (string, error) {
	switch mode {
	case "":
		if certs {
			return ktClientsLog, nil
		}
		return ktClientsOff, nil
	case ktClientsOff:
		return mode, nil
	case ktClientsLog, ktClientsWarn:
		if !certs {
			return "", fmt.Errorf("key transparency: clients %q needs a KT domain, whose epoch certificates they verify", mode)
		}
		return mode, nil
	}
	return "", fmt.Errorf("key transparency: clients must be off, log or warn, not %q", mode)
}

// ktToggles are the Unleash toggles that turn the clients' key transparency
// on.
func (s *Server) ktToggles() []string {
	switch s.ktClients {
	case ktClientsLog:
		return []string{"KeyTransparencyLogOnly"}
	case ktClientsWarn:
		return []string{"KeyTransparencyLogOnly", "KeyTransparencyShowUI"}
	}
	return nil
}

// ktMailSetting is MailSettings.KT: 1 lets the clients show their key
// transparency warnings.
func (s *Server) ktMailSetting() int {
	if s.ktClients == ktClientsWarn {
		return 1
	}
	return 0
}

func (s *Server) ktClientRoutes() {
	s.mux.HandleFunc("GET /kt/config.js", s.ktConfigJS)
}

// ktConfigJS is the script that gives the patched clients the KT domain and
// the VRF public key; null with key transparency off, which leaves the
// clients' own check (Proton domains only) in place.
func (s *Server) ktConfigJS(w http.ResponseWriter, r *http.Request) {
	var cfg any
	if s.ktClients != ktClientsOff && s.ktCerts != nil {
		k, err := s.ktVRF()
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		cfg = map[string]string{"domain": s.ktCerts.domain, "vrfKey": hex.EncodeToString(k.Public())}
	}
	// json.Marshal escapes <, > and &, so the value cannot end the script.
	b, err := json.Marshal(cfg)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = fmt.Fprintf(w, "window.__vaultdriveKT = %s;\n", b)
}
