package server

import "strings"

// maxAppVersion bounds the stored x-pm-appversion header.
const maxAppVersion = 100

// recordSessionClient remembers which app received tokens for a session: a
// response that hands out an access token (sign-in, fork pull, refresh,
// recovery) names the session in UID. The session list shows it as the app.
func (s *Server) recordSessionClient(c *ctx, res J) {
	uid, _ := res["UID"].(string)
	access, _ := res["AccessToken"].(string)
	ver := c.r.Header.Get("x-pm-appversion")
	if uid == "" || access == "" || ver == "" || s.st == nil {
		return
	}
	if len(ver) > maxAppVersion {
		ver = ver[:maxAppVersion]
	}
	// Best effort: a failure only leaves the App column empty.
	_, _ = s.st.DB.ExecContext(c.Context(), `UPDATE session_info SET app_version=? WHERE uid=? AND app_version<>?`, ver, uid, ver)
}

var clientProducts = map[string]string{
	"account": "Account", "drive": "Drive", "docs": "Docs", "sheets": "Sheets", "mail": "Mail",
	"calendar": "Calendar", "pass": "Pass", "vpn": "VPN", "wallet": "Wallet", "lumo": "Lumo",
	"meet": "Meet", "authenticator": "Authenticator",
}

var clientPlatforms = map[string]string{
	"web": "web", "windows": "Windows", "macos": "macOS", "linux": "Linux",
	"ios": "iOS", "android": "Android", "browser": "browser",
}

// clientName turns an app version such as "web-drive@5.0.12" into the
// ClientID and display name the Account app shows ("WebDrive",
// "vaultdrive Drive for web", with the server's brand name). Unknown apps
// show the raw name.
func clientName(brand, appVersion string) (id, name string) {
	app, _, _ := strings.Cut(appVersion, "@")
	platform, product, ok := strings.Cut(strings.ToLower(app), "-")
	if !ok {
		return "", app
	}
	prod, okProd := clientProducts[product]
	plat, okPlat := clientPlatforms[platform]
	if !okProd || !okPlat {
		return "", app
	}
	idPlat := plat
	switch platform {
	case "web":
		idPlat = "Web"
	case "browser":
		idPlat = "Browser"
	}
	return idPlat + prod, brand + " " + prod + " for " + plat
}
