// Package sms sends text messages through a provider the operator
// configures: Twilio, or an HTTPS webhook of the operator's own (for local
// providers). The server uses it for password reset by text message and to
// verify a recovery phone (internal/server/account_reset_sms.go).
//
// Senders never log a message's text, which holds codes, nor a whole phone
// number (Mask).
package sms

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Sender sends one text message to a phone number in E.164 form.
type Sender interface {
	Send(ctx context.Context, to, text string) error
}

// Timeout is how long one send may take.
const Timeout = 10 * time.Second

func defaultClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Twilio sends through Twilio's Messages API, from a number (From) or a
// messaging service (MessagingServiceSID).
type Twilio struct {
	AccountSID, AuthToken     string
	From, MessagingServiceSID string
	// BaseURL is Twilio's API, https://api.twilio.com when empty (tests
	// point it elsewhere).
	BaseURL string
	Client  *http.Client
}

// Check reports a configuration that cannot work.
func (t *Twilio) Check() error {
	if t.AccountSID == "" || t.AuthToken == "" {
		return errors.New("sms: Twilio needs an account SID and an auth token")
	}
	if strings.ContainsAny(t.AccountSID, "/?#") {
		return fmt.Errorf("sms: bad Twilio account SID %q", t.AccountSID)
	}
	if (t.From == "") == (t.MessagingServiceSID == "") {
		return errors.New("sms: Twilio needs a sender number or a messaging service SID, not both")
	}
	if t.From != "" {
		if _, ok := Normalize(t.From); !ok {
			return fmt.Errorf("sms: Twilio sender %q is not a phone number in +E.164 form", t.From)
		}
	}
	if t.BaseURL != "" {
		if err := checkURL(t.BaseURL); err != nil {
			return err
		}
	}
	return nil
}

func (t *Twilio) Send(ctx context.Context, to, text string) error {
	base := t.BaseURL
	if base == "" {
		base = "https://api.twilio.com"
	}
	form := url.Values{"To": {to}, "Body": {text}}
	if t.MessagingServiceSID != "" {
		form.Set("MessagingServiceSid", t.MessagingServiceSID)
	} else {
		form.Set("From", t.From)
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(base, "/")+"/2010-04-01/Accounts/"+url.PathEscape(t.AccountSID)+"/Messages.json", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.SetBasicAuth(t.AccountSID, t.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return do(defaultClient(t.Client), req, "Twilio")
}

// Webhook posts each message as JSON, {"to": "+E.164", "text": "..."}, to
// an operator's HTTPS endpoint. With a Secret, the request carries
// X-Vaultdrive-Timestamp (Unix seconds) and X-Vaultdrive-Signature,
// "sha256=" and the hex HMAC-SHA256 under the secret of the timestamp, a
// dot and the body, so the endpoint can tell the server's requests from
// others' and refuse old ones.
type Webhook struct {
	URL, Secret string
	Client      *http.Client
	// Now is the clock for the timestamp; time.Now when nil.
	Now func() time.Time
}

// Check reports a configuration that cannot work: the URL must be https,
// or http to a loopback address only (a local relay, or tests).
func (w *Webhook) Check() error { return checkURL(w.URL) }

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("sms: the webhook URL can't be read")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); (ip != nil && ip.IsLoopback()) || host == "localhost" {
			return nil
		}
		return fmt.Errorf("sms: the webhook URL (host %q) must be https (http only to a loopback address)", host)
	}
	return fmt.Errorf("sms: the webhook URL (host %q) must be https", u.Hostname())
}

// Signature is the X-Vaultdrive-Signature value of a webhook request.
func Signature(secret, timestamp string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(timestamp + "."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func (w *Webhook) Send(ctx context.Context, to, text string) error {
	body, err := json.Marshal(struct {
		To   string `json:"to"`
		Text string `json:"text"`
	}{to, text})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if w.Secret != "" {
		now := time.Now
		if w.Now != nil {
			now = w.Now
		}
		ts := strconv.FormatInt(now().Unix(), 10)
		req.Header.Set("X-Vaultdrive-Timestamp", ts)
		req.Header.Set("X-Vaultdrive-Signature", Signature(w.Secret, ts, body))
	}
	return do(defaultClient(w.Client), req, "webhook")
}

// do sends req and reports a non-2xx answer without its body, which may
// repeat the message.
func do(c *http.Client, req *http.Request, name string) error {
	resp, err := c.Do(req)
	if err != nil {
		// Not the URL, which may hold a token.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("sms: %s: %w", name, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("sms: %s answered %d", name, resp.StatusCode)
	}
	return nil
}

// Normalize turns a phone number as people type it ("+966 50 123 4567",
// "00966-50-1234567", "(+1) 415.555.0100") into E.164 ("+966501234567"). A
// number must give its country calling code, with + or 00.
func Normalize(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) > 32 {
		return "", false
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && b.Len() == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return "", false
		}
	}
	n := b.String()
	if strings.HasPrefix(n, "00") {
		n = "+" + n[2:]
	}
	digits, ok := strings.CutPrefix(n, "+")
	if !ok || len(digits) < 8 || len(digits) > 15 || digits[0] == '0' {
		return "", false
	}
	return n, true
}

// Mask shows a phone number in logs: its first digits and its last two.
func Mask(phone string) string {
	if len(phone) < 7 {
		return "***"
	}
	return phone[:4] + strings.Repeat("*", len(phone)-6) + phone[len(phone)-2:]
}

// callingCodes are the country calling codes of ISO 3166 country codes, for
// VAULTDRIVE_SMS_ALLOWED_COUNTRIES. Countries that share a code (+1, +7)
// cannot be told apart by it: allowing one allows all of them.
var callingCodes = map[string]string{
	"AD": "376", "AE": "971", "AF": "93", "AL": "355", "AM": "374", "AO": "244", "AR": "54", "AT": "43", "AU": "61",
	"AZ": "994", "BA": "387", "BD": "880", "BE": "32", "BF": "226", "BG": "359", "BH": "973", "BI": "257", "BJ": "229",
	"BN": "673", "BO": "591", "BR": "55", "BT": "975", "BW": "267", "BY": "375", "BZ": "501", "CA": "1", "CD": "243",
	"CF": "236", "CG": "242", "CH": "41", "CI": "225", "CL": "56", "CM": "237", "CN": "86", "CO": "57", "CR": "506",
	"CU": "53", "CV": "238", "CY": "357", "CZ": "420", "DE": "49", "DJ": "253", "DK": "45", "DZ": "213", "EC": "593",
	"EE": "372", "EG": "20", "ER": "291", "ES": "34", "ET": "251", "FI": "358", "FJ": "679", "FR": "33", "GA": "241",
	"GB": "44", "GE": "995", "GH": "233", "GM": "220", "GN": "224", "GQ": "240", "GR": "30", "GT": "502", "GW": "245",
	"GY": "592", "HK": "852", "HN": "504", "HR": "385", "HT": "509", "HU": "36", "ID": "62", "IE": "353", "IL": "972",
	"IN": "91", "IQ": "964", "IR": "98", "IS": "354", "IT": "39", "JO": "962", "JP": "81", "KE": "254", "KG": "996",
	"KH": "855", "KM": "269", "KP": "850", "KR": "82", "KW": "965", "KZ": "7", "LA": "856", "LB": "961", "LI": "423",
	"LK": "94", "LR": "231", "LS": "266", "LT": "370", "LU": "352", "LV": "371", "LY": "218", "MA": "212", "MC": "377",
	"MD": "373", "ME": "382", "MG": "261", "MK": "389", "ML": "223", "MM": "95", "MN": "976", "MO": "853", "MR": "222",
	"MT": "356", "MU": "230", "MV": "960", "MW": "265", "MX": "52", "MY": "60", "MZ": "258", "NA": "264", "NE": "227",
	"NG": "234", "NI": "505", "NL": "31", "NO": "47", "NP": "977", "NZ": "64", "OM": "968", "PA": "507", "PE": "51",
	"PG": "675", "PH": "63", "PK": "92", "PL": "48", "PS": "970", "PT": "351", "PY": "595", "QA": "974", "RO": "40",
	"RS": "381", "RU": "7", "RW": "250", "SA": "966", "SC": "248", "SD": "249", "SE": "46", "SG": "65", "SI": "386",
	"SK": "421", "SL": "232", "SN": "221", "SO": "252", "SR": "597", "SS": "211", "SV": "503", "SY": "963", "SZ": "268",
	"TD": "235", "TG": "228", "TH": "66", "TJ": "992", "TM": "993", "TN": "216", "TR": "90", "TW": "886", "TZ": "255",
	"UA": "380", "UG": "256", "US": "1", "UY": "598", "UZ": "998", "VE": "58", "VN": "84", "YE": "967", "ZA": "27",
	"ZM": "260", "ZW": "263",
}

// ParseCountries reads a comma-separated list of ISO country codes ("SA,AE")
// or calling codes ("+966"), and returns the number prefixes they allow
// ("+966", "+971"). An empty list allows every country (nil).
func ParseCountries(list string) ([]string, error) {
	var out []string
	for _, f := range strings.Split(list, ",") {
		f = strings.ToUpper(strings.TrimSpace(f))
		if f == "" {
			continue
		}
		if code, ok := strings.CutPrefix(f, "+"); ok {
			if _, err := strconv.ParseUint(code, 10, 16); err != nil || len(code) > 3 || code[0] == '0' {
				return nil, fmt.Errorf("sms: bad calling code %q", f)
			}
			out = append(out, "+"+code)
			continue
		}
		code, ok := callingCodes[f]
		if !ok {
			return nil, fmt.Errorf("sms: unknown country %q: give its calling code instead, such as +966", f)
		}
		out = append(out, "+"+code)
	}
	return out, nil
}

// Allowed says whether an E.164 number is in one of the allowed prefixes
// (ParseCountries); every number is when there are none.
func Allowed(phone string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, p := range prefixes {
		if strings.HasPrefix(phone, p) {
			return true
		}
	}
	return false
}
