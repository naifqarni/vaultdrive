package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
)

// An organization's password rules (the Account app's Security page,
// "Password rules"; docs/org-password-rules.md).
//
// An Owner or a Security Admin saves them as PasswordPolicies in PUT
// /core/v4/organizations/settings, in the form Proton's settings page sends
// (PasswordPolicySetting: PolicyName, State, Parameters). The server keeps
// them in the organization's settings and gives each member the rules as
// the apps check them (GET /auth/v4/password-policies, and the answer of a
// password reset): a JavaScript regular expression per rule, with the text
// to show, in English or Arabic after the app's language (x-pm-locale).
//
// The apps check a new password against them when a member signs up from an
// invitation, changes or resets their password, or an administrator sets
// one. The server cannot check them itself: with SRP the password never
// reaches it, only a verifier derived from it. A modified app can set a
// password that breaks the rules; the pages say so.

// The rules Proton's page offers, in its order.
var passwordPolicyNames = []string{
	"AtLeastXCharacters", "AtLeastOneNumber", "AtLeastOneSpecialCharacter",
	"AtLeastOneUpperCaseAndOneLowercase", "DisallowSequences", "DisallowCommonPasswords",
}

const (
	passwordPolicyEnabled  = 1
	passwordPolicyOptional = 2
	// The bounds of Proton's page (MIN_PASSWORD_LENGTH, MAX_CHARS).
	passwordPolicyMinChars = 8
	passwordPolicyMaxChars = 69
	orgPasswordPoliciesKey = "PasswordPolicies"
)

type passwordPolicySetting struct {
	PolicyName string
	State      int
	Parameters *struct{ MinimumCharacters int } `json:",omitempty"`
}

// parsePasswordPolicies checks the settings an administrator sent and
// returns them in canonical form: every rule once, in order, missing ones
// optional (the minimum length 8).
func parsePasswordPolicies(v any) ([]passwordPolicySetting, error) {
	bad := func(why string) error {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid password rules: "+why)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, bad("not a list")
	}
	var in []passwordPolicySetting
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, bad("not a list of rules")
	}
	if len(in) > len(passwordPolicyNames) {
		return nil, bad("too many rules")
	}
	given := map[string]passwordPolicySetting{}
	for _, p := range in {
		known := false
		for _, n := range passwordPolicyNames {
			known = known || n == p.PolicyName
		}
		if !known {
			return nil, bad("unknown rule " + fmt.Sprintf("%q", p.PolicyName))
		}
		if _, dup := given[p.PolicyName]; dup {
			return nil, bad("rule given twice")
		}
		if p.State != passwordPolicyEnabled && p.State != passwordPolicyOptional {
			return nil, bad("invalid state")
		}
		if p.PolicyName == "AtLeastXCharacters" {
			if p.Parameters == nil || p.Parameters.MinimumCharacters < passwordPolicyMinChars || p.Parameters.MinimumCharacters > passwordPolicyMaxChars {
				return nil, bad(fmt.Sprintf("the minimum length must be from %d to %d", passwordPolicyMinChars, passwordPolicyMaxChars))
			}
			p.State = passwordPolicyEnabled
		} else {
			p.Parameters = nil
		}
		given[p.PolicyName] = p
	}
	out := make([]passwordPolicySetting, 0, len(passwordPolicyNames))
	for _, n := range passwordPolicyNames {
		p, ok := given[n]
		if !ok {
			p = passwordPolicySetting{PolicyName: n, State: passwordPolicyOptional}
			if n == "AtLeastXCharacters" {
				p.State = passwordPolicyEnabled
				p.Parameters = &struct{ MinimumCharacters int }{passwordPolicyMinChars}
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// weakerPasswordPolicies says whether next drops a rule that was required,
// or lowers the minimum length, compared with cur (nil for none). Loosening
// the rules asks for the password again, as turning other protections off
// does.
func weakerPasswordPolicies(cur, next []passwordPolicySetting) bool {
	minChars := func(p passwordPolicySetting) int {
		if p.Parameters != nil {
			return p.Parameters.MinimumCharacters
		}
		return passwordPolicyMinChars
	}
	was := map[string]passwordPolicySetting{}
	for _, p := range cur {
		was[p.PolicyName] = p
	}
	for _, p := range next {
		old, ok := was[p.PolicyName]
		if !ok {
			continue
		}
		if old.State == passwordPolicyEnabled && p.State != passwordPolicyEnabled {
			return true
		}
		if p.PolicyName == "AtLeastXCharacters" && minChars(p) < minChars(old) {
			return true
		}
	}
	return false
}

// storedPasswordPolicies reads the rules kept in an organization's settings
// (nil for none: no rules beyond the apps' own minimum of 8).
func storedPasswordPolicies(stored map[string]any) []passwordPolicySetting {
	v, ok := stored[orgPasswordPoliciesKey]
	if !ok {
		return nil
	}
	p, err := parsePasswordPolicies(v)
	if err != nil {
		return nil
	}
	return p
}

// passwordPoliciesForUser is what the apps check a new password of userID
// against: their organization's rules, or none.
func (s *Server) passwordPoliciesForUser(q querier, userID, locale string) ([]J, error) {
	if userID == "" {
		return []J{}, nil
	}
	var raw string
	err := q.QueryRow(`SELECT o.settings FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []J{}, nil // no organization: no rules
	}
	if err != nil {
		return nil, err
	}
	stored := J{}
	json.Unmarshal([]byte(raw), &stored)
	return passwordPoliciesJSON(storedPasswordPolicies(stored), localeLang(locale)), nil
}

// passwordPoliciesJSON turns the settings into Proton's PasswordPolicy list.
func passwordPoliciesJSON(settings []passwordPolicySetting, lang string) []J {
	out := []J{}
	ar := lang == langArabic
	pick := func(en, arabic string) string {
		if ar {
			return arabic
		}
		return en
	}
	for _, p := range settings {
		var regex, req, msg string
		hide := false
		switch p.PolicyName {
		case "AtLeastXCharacters":
			n := passwordPolicyMinChars
			if p.Parameters != nil {
				n = p.Parameters.MinimumCharacters
			}
			regex = fmt.Sprintf(`^[\s\S]{%d,}$`, n)
			// Arabic counts 3 to 10 with the plural أحرف, 11 and up with حرفًا.
			unit := "حرفًا"
			if n <= 10 {
				unit = "أحرف"
			}
			req = pick(fmt.Sprintf("At least %d characters", n), fmt.Sprintf("%d %s على الأقل", n, unit))
			msg = pick(fmt.Sprintf("Use at least %d characters", n), fmt.Sprintf("استخدم %d %s على الأقل", n, unit))
		case "AtLeastOneNumber":
			regex = `[0-9]`
			req = pick("At least one number", "رقم واحد على الأقل")
			msg = pick("Add a number", "أضف رقمًا")
		case "AtLeastOneSpecialCharacter":
			// ASCII punctuation and symbols. Letters of other scripts, such as
			// Arabic, are letters, not special characters.
			regex = "[!-/:-@\\[-`{-~]"
			req = pick("At least one special character, such as ! or #", "رمز خاص واحد على الأقل، مثل ! أو #")
			msg = pick("Add a special character, such as ! or #", "أضف رمزًا خاصًا، مثل ! أو #")
		case "AtLeastOneUpperCaseAndOneLowercase":
			regex = `^(?=[\s\S]*[a-z])(?=[\s\S]*[A-Z])`
			req = pick("Uppercase and lowercase Latin letters", "حروف لاتينية كبيرة وصغيرة")
			msg = pick("Use both uppercase and lowercase letters", "استخدم حروفًا لاتينية كبيرة وصغيرة معًا")
		case "DisallowSequences":
			regex = sequencesRegex()
			req = pick("No sequences such as 1234, abcd or aaaa", "بلا تسلسلات مثل 1234 أو abcd أو aaaa")
			msg = pick("Avoid sequences such as 1234, abcd or aaaa", "تجنّب التسلسلات مثل 1234 أو abcd أو aaaa")
			hide = true
		case "DisallowCommonPasswords":
			regex = commonPasswordsRegex()
			req = pick("Not a common password", "ليست كلمة مرور شائعة")
			msg = pick("This password is too common", "كلمة المرور هذه شائعة جدًا")
			hide = true
		}
		out = append(out, J{
			"PolicyName": p.PolicyName, "State": p.State, "Regex": regex,
			"RequirementMessage": req, "ErrorMessage": msg, "HideIfValid": hide,
		})
	}
	return out
}

// anyCase writes s so that a regular expression without flags matches it in
// either case: "ab1" becomes "[aA][bB]1". The apps build the expressions with
// no flags (usePasswordPolicyValidation).
func anyCase(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) && r < unicode.MaxASCII:
			fmt.Fprintf(&b, "[%c%c]", unicode.ToLower(r), unicode.ToUpper(r))
		case strings.ContainsRune(`\^$.|?*+()[]{}/-`, r):
			b.WriteRune('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// sequencesRegex matches a password with no run of four: the same character
// four times, four digits or letters in a row up or down, or four keys in a
// row of a QWERTY keyboard.
func sequencesRegex() string {
	var runs []string
	for _, line := range []string{"0123456789", "abcdefghijklmnopqrstuvwxyz", "qwertyuiop", "asdfghjkl", "zxcvbnm"} {
		for i := 0; i+4 <= len(line); i++ {
			up := line[i : i+4]
			down := []byte(up)
			for a, z := 0, 3; a < z; a, z = a+1, z-1 {
				down[a], down[z] = down[z], down[a]
			}
			runs = append(runs, anyCase(up), anyCase(string(down)))
		}
	}
	return `^(?![\s\S]*(?:([\s\S])\1{3}|` + strings.Join(runs, "|") + `))`
}

// commonPasswords are bases of the most common passwords in public breach
// lists (the NCSC's top 100,000, SecLists). A password that is one of them,
// in any case, with only digits or symbols after it ("Password123!") counts
// as common. Words shorter than four characters are left out, so that a
// long password that merely starts with one is not refused.
var commonPasswords = []string{
	"password", "passw0rd", "p@ssw0rd", "p@ssword", "pass", "qwerty", "qwertyuiop", "azerty",
	"123456", "1234567", "12345678", "123456789", "1234567890", "123123", "123321", "654321",
	"111111", "000000", "121212", "112233", "666666", "696969", "987654321",
	"abc123", "abcd", "abcdef", "letmein", "welcome", "admin", "administrator", "root", "login",
	"master", "monkey", "dragon", "shadow", "sunshine", "princess", "iloveyou", "football",
	"baseball", "basketball", "soccer", "superman", "batman", "trustno1", "starwars", "whatever",
	"freedom", "hello", "secret", "michael", "jordan", "charlie", "donald", "computer", "internet",
	"changeme", "default", "guest", "test", "test123", "access", "mustang", "harley", "ranger",
	"buster", "hunter", "killer", "pepper", "jennifer", "thomas", "summer", "winter", "flower",
	"cheese", "cookie", "chocolate", "loveme", "lovely", "zaq12wsx", "1q2w3e4r", "1qaz2wsx",
	"q1w2e3r4", "asdfgh", "asdfghjkl", "zxcvbnm", "google", "facebook", "microsoft", "apple",
	"samsung", "company", "office", "spring", "autumn", "january", "december", "riyadh",
	"saudi", "ksa2030", "bismillah", "allah", "mohammed", "muhammad", "ahmed",
}

// commonPasswordsRegex matches a password that is not a common one.
func commonPasswordsRegex() string {
	alts := make([]string, 0, len(commonPasswords))
	for _, w := range commonPasswords {
		alts = append(alts, anyCase(w))
	}
	return `^(?!(?:` + strings.Join(alts, "|") + `)[0-9!-/:-@\[-` + "`" + `{-~]*$)`
}

func (s *Server) passwordPolicyRoutes() {
	// Signed in or not: a sign-in with a temporary password and the change
	// password dialogs ask with a session; a visitor gets no rules.
	s.handle("GET /auth/v4/password-policies", false, func(c *ctx) (J, error) {
		empty := J{"PasswordPolicies": []J{}}
		if c.r.Header.Get("x-pm-uid") == "" {
			return empty, nil
		}
		// A session that does not check out gets no rules, the same answer
		// as a visitor, so that the route says nothing about the session.
		if err := s.authenticate(c); err != nil {
			return empty, nil //nolint:nilerr // no rules is the answer for a bad session, not a failure
		}
		if err := s.allowSession(c); err != nil {
			return empty, nil //nolint:nilerr // as above: a session that may not be used gets no rules
		}
		p, err := s.passwordPoliciesForUser(s.st.SystemQ("password rules of the signed-in user's organization"), c.userID, c.r.Header.Get("x-pm-locale"))
		if err != nil {
			return nil, err
		}
		return J{"PasswordPolicies": p}, nil
	})
}
