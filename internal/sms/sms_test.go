package sms

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"+966 50 123 4567":   "+966501234567",
		"00966-50-1234567":   "+966501234567",
		"(+1) 415.555.0100":  "+14155550100",
		"+971501234567":      "+971501234567",
		"0501234567":         "",
		"+0501234567":        "",
		"+96650":             "",
		"+9665012345678901":  "",
		"+966 50 123 4567 x": "",
		"+966+501234567":     "",
		"":                   "",
	} {
		got, ok := Normalize(in)
		if got != want || ok != (want != "") {
			t.Errorf("Normalize(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	if m := Mask("+966501234567"); m != "+966*******67" {
		t.Errorf("Mask: %s", m)
	}
}

func TestCountries(t *testing.T) {
	p, err := ParseCountries("sa, AE,+44")
	if err != nil || strings.Join(p, ",") != "+966,+971,+44" {
		t.Fatalf("%v %v", p, err)
	}
	if !Allowed("+966501234567", p) || Allowed("+14155550100", p) || !Allowed("+1415", nil) {
		t.Fatal("Allowed")
	}
	for _, bad := range []string{"XX", "+0", "+12345", "+abc"} {
		if _, err := ParseCountries(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestWebhook(t *testing.T) {
	var got struct{ To, Text string }
	var sig, ts string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts, sig = r.Header.Get("X-Vaultdrive-Timestamp"), r.Header.Get("X-Vaultdrive-Signature")
		if sig != Signature("s3cret", ts, body) {
			w.WriteHeader(401)
			return
		}
		json.Unmarshal(body, &got)
	}))
	defer srv.Close()
	w := &Webhook{URL: srv.URL, Secret: "s3cret", Now: func() time.Time { return time.Unix(1700000000, 0) }}
	if err := w.Check(); err != nil {
		t.Fatal(err)
	}
	if err := w.Send(context.Background(), "+966501234567", "code 1"); err != nil {
		t.Fatal(err)
	}
	if got.To != "+966501234567" || got.Text != "code 1" || ts != "1700000000" {
		t.Fatalf("%+v %s", got, ts)
	}
	if err := (&Webhook{URL: srv.URL, Secret: "other"}).Send(context.Background(), "+966501234567", "x"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("wrong secret: %v", err)
	}
	for _, bad := range []string{"http://sms.example.com/send", "ftp://x", "https://", "::"} {
		if (&Webhook{URL: bad}).Check() == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if (&Webhook{URL: "http://localhost:8080/x"}).Check() != nil {
		t.Error("loopback refused")
	}
}

func TestTwilio(t *testing.T) {
	var form, user, pass, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		form, path = r.PostForm.Encode(), r.URL.Path
		user, pass, _ = r.BasicAuth()
		w.WriteHeader(201)
	}))
	defer srv.Close()
	tw := &Twilio{AccountSID: "AC1", AuthToken: "tok", MessagingServiceSID: "MG1", BaseURL: srv.URL}
	if err := tw.Check(); err != nil {
		t.Fatal(err)
	}
	if err := tw.Send(context.Background(), "+966501234567", "hi"); err != nil {
		t.Fatal(err)
	}
	if path != "/2010-04-01/Accounts/AC1/Messages.json" || user != "AC1" || pass != "tok" ||
		form != "Body=hi&MessagingServiceSid=MG1&To=%2B966501234567" {
		t.Fatalf("%s %s %s %s", path, user, pass, form)
	}
	for _, bad := range []*Twilio{
		{AccountSID: "AC1", AuthToken: "tok"},
		{AccountSID: "AC1", AuthToken: "tok", From: "+14155550100", MessagingServiceSID: "MG1"},
		{AccountSID: "AC1", AuthToken: "tok", From: "nope"},
		{AuthToken: "tok", From: "+14155550100"},
	} {
		if bad.Check() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	srv.Close()
	if err := tw.Send(context.Background(), "+966501234567", "hi"); err == nil {
		t.Fatal("no error from a closed server")
	}
}
