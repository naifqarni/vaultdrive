package server

import (
	"encoding/json"
	"strings"
)

// The language of the server's emails (docs/configuration.md, "Email").
//
// Every email the server writes itself is in English or Arabic. It is in
// the language the recipient chose in their account (the Account app's
// language setting, UserSettings.Locale), when the address belongs to an
// account that chose one; else in the language of the person whose action
// sent it (the one who shared, invited or asked), when they chose one; else
// in the server's own, Config.MailLanguage. That is how Google Drive and
// Microsoft 365 pick the language of a sharing email.
const (
	langEnglish = "en"
	langArabic  = "ar"
)

// MailLanguages are the values Config.MailLanguage takes.
var MailLanguages = []string{langEnglish, langArabic}

// localeLang maps a Proton locale (en_US, ar_SA) to an email language, ""
// for none.
func localeLang(locale string) string {
	switch {
	case locale == "":
		return ""
	case strings.HasPrefix(strings.ToLower(locale), "ar"):
		return langArabic
	}
	return langEnglish
}

// serverMailLang is the server's own email language.
func (s *Server) serverMailLang() string {
	if s.cfg.MailLanguage == langArabic {
		return langArabic
	}
	return langEnglish
}

// chosenLang is the language userID chose in their account, "" when they
// never changed it (the stored settings hold only changed values).
func (s *Server) chosenLang(q querier, userID string) string {
	if userID == "" {
		return ""
	}
	var raw string
	if err := q.QueryRow(`SELECT data FROM user_settings WHERE user_id=?`, userID).Scan(&raw); err != nil {
		return ""
	}
	var st struct{ Locale string }
	if json.Unmarshal([]byte(raw), &st) != nil {
		return ""
	}
	return localeLang(st.Locale)
}

// mailLang picks the language of an email to addr that senderID's action
// sent ("" for none): the recipient's choice, else the sender's, else the
// server's.
func (s *Server) mailLang(q querier, addr, senderID string) string {
	var uid string
	if q.QueryRow(`SELECT user_id FROM addresses WHERE email=? COLLATE NOCASE ORDER BY ord LIMIT 1`, strings.TrimSpace(addr)).Scan(&uid) == nil {
		if l := s.chosenLang(q, uid); l != "" {
			return l
		}
	}
	if l := s.chosenLang(q, senderID); l != "" {
		return l
	}
	return s.serverMailLang()
}

// userMailLang is the language of an email to userID's own addresses.
func (s *Server) userMailLang(q querier, userID string) string {
	if l := s.chosenLang(q, userID); l != "" {
		return l
	}
	return s.serverMailLang()
}
