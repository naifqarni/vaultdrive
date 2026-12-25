package server_test

import (
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// rawMailer records complete messages (mail.RawSender) and plain notices.
type rawMailer chan sentMail

func (f rawMailer) Send(_ context.Context, to, subject, body string) error {
	f <- sentMail{to, subject, body}
	return nil
}

func (f rawMailer) SendRaw(_ context.Context, to string, msg []byte) error {
	f <- sentMail{to: to, body: string(msg)}
	return nil
}

// mailUsers starts a server with a mailer and signs in alice and bob; frank
// has an account too.
func mailUsers(t *testing.T) (alice, bob *client, st *store.Store, mails rawMailer) {
	mails = make(rawMailer, 16)
	alice, st, _ = newServerWith(t, server.Config{Mailer: mails, Domain: "example.test"})
	bob = &client{t: t, base: alice.base}
	for _, name := range []string{"alice", "bob", "frank"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("password " + name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	for c, name := range map[*client]string{alice: "alice", bob: "bob"} {
		if status, res := c.login(name, "password "+name); status != 200 {
			t.Fatalf("login: %v", res)
		}
	}
	return alice, bob, st, mails
}

func std64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func mailKeyRing(t *testing.T, email string) *crypto.KeyRing {
	t.Helper()
	k, err := crypto.GenerateKey(email, email, "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyRing(k)
	if err != nil {
		t.Fatal(err)
	}
	return kr
}

// invitation builds a send/direct request the way useSendIcs.ts and
// generatePackages.ts do: a signed note encrypted with a fresh session key,
// the .ics file as data, key and detached signature packets run together,
// a clear text/plain package (with the session keys in the clear) and a
// PGP/MIME package for dave.
func invitation(t *testing.T, signer, dave *crypto.KeyRing, ics, note, mimeBody string) J {
	t.Helper()
	bodySK, err := crypto.GenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	body, err := bodySK.EncryptAndSign(crypto.NewPlainMessageFromString(note), signer)
	if err != nil {
		t.Fatal(err)
	}
	attSK, err := crypto.GenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	attData, err := attSK.Encrypt(crypto.NewPlainMessageFromString(ics))
	if err != nil {
		t.Fatal(err)
	}
	attKey, err := signer.EncryptSessionKey(attSK)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := signer.SignDetached(crypto.NewPlainMessageFromString(ics))
	if err != nil {
		t.Fatal(err)
	}
	contents := append(append(append([]byte{}, attData...), attKey...), sig.GetBinary()...)

	mimeSK, err := crypto.GenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	mimeData, err := mimeSK.EncryptAndSign(crypto.NewPlainMessageFromString(mimeBody), signer)
	if err != nil {
		t.Fatal(err)
	}
	daveKP, err := dave.EncryptSessionKey(mimeSK)
	if err != nil {
		t.Fatal(err)
	}
	pmKP, err := signer.EncryptSessionKey(bodySK)
	if err != nil {
		t.Fatal(err)
	}
	return J{
		"Message": J{
			"ToList": []J{
				{"Address": "carol@elsewhere.test", "Name": "Carol"}, {"Address": "bob@example.test", "Name": "Bob"},
				{"Address": "frank@example.test", "Name": "Frank"}, {"Address": "dave@pgp.test", "Name": "Dave"},
			},
			"CCList": []J{}, "BCCList": []J{},
			"Subject": "Invitation: Lunch", "Sender": J{"Address": "alice@example.test", "Name": "Alice"},
			"Body": "-----BEGIN PGP MESSAGE-----...", "MIMEType": "text/plain",
			"Attachments": []J{{"Filename": "invite.ics", "MIMEType": "text/calendar; method=REQUEST", "Contents": std64(contents)}},
		},
		"AttachmentKeys":   std64(attKey),
		"AutoSaveContacts": 0,
		"Packages": []J{
			{
				"MIMEType": "text/plain", "Type": 4 | 1, "Body": std64(body),
				"BodyKey":        J{"Key": bodySK.GetBase64Key(), "Algorithm": "aes256"},
				"AttachmentKeys": []J{{"Key": attSK.GetBase64Key(), "Algorithm": "aes256"}},
				"Addresses": J{
					"carol@elsewhere.test": J{"Type": 4, "Signature": 0},
					"bob@example.test":     J{"Type": 1, "Signature": 1, "BodyKeyPacket": std64(pmKP), "AttachmentKeyPackets": []string{std64(attKey)}},
					// An address on this server gets nothing even if the
					// client thinks it is external.
					"frank@example.test": J{"Type": 4, "Signature": 0},
				},
			},
			{
				"MIMEType": "multipart/mixed", "Type": 16, "Body": std64(mimeData),
				"Addresses": J{"dave@pgp.test": J{"Type": 16, "BodyKeyPacket": std64(daveKP)}},
			},
		},
	}
}

// mimeParts flattens a message into its leaf parts, decoded, by content type.
func mimeParts(t *testing.T, ct string, r io.Reader, out map[string]string) {
	t.Helper()
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(mt, "multipart/") {
		b, _ := io.ReadAll(r)
		out[ct] = string(b)
		return
	}
	mr := multipart.NewReader(r, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		var body io.Reader = p
		if strings.EqualFold(p.Header.Get("Content-Transfer-Encoding"), "base64") {
			body = base64.NewDecoder(base64.StdEncoding, p)
		}
		mimeParts(t, p.Header.Get("Content-Type"), body, out)
	}
}

func TestContractMailSendDirect(t *testing.T) {
	alice, bob, st, mails := mailUsers(t)
	signer, dave := mailKeyRing(t, "alice@example.test"), mailKeyRing(t, "dave@pgp.test")
	for _, method := range []string{"REQUEST", "CANCEL"} {
		ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Proton AG//WebCalendar//EN\r\nMETHOD:" + method +
			"\r\nBEGIN:VEVENT\r\nUID:abc@proton.me\r\nSUMMARY:Lunch\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		mimeBody := "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n--b--\r\n"
		res := alice.ok("POST", "/mail/v4/messages/send/direct", invitation(t, signer, dave, ics, "Alice invited you.", mimeBody))
		if code(res) != 1000 {
			t.Fatalf("send: %v", res)
		}

		got := map[string]string{}
		for range 2 {
			select {
			case m := <-mails:
				got[m.to] = m.body
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: delivered %v", method, got)
			}
		}
		select {
		case m := <-mails:
			t.Fatalf("%s: unexpected mail to %s", method, m.to)
		case <-time.After(200 * time.Millisecond):
		}
		if len(got) != 2 || got["carol@elsewhere.test"] == "" || got["dave@pgp.test"] == "" {
			t.Fatalf("%s: recipients %v", method, got)
		}

		// Carol, in the clear: an iMIP message from alice's own address.
		m, err := mail.ReadMessage(strings.NewReader(got["carol@elsewhere.test"]))
		if err != nil {
			t.Fatal(err)
		}
		if m.Header.Get("From") != `"Alice" <alice@example.test>` || m.Header.Get("Subject") != "Invitation: Lunch" ||
			!strings.Contains(m.Header.Get("To"), "carol@elsewhere.test") {
			t.Fatalf("%s: headers %v", method, m.Header)
		}
		parts := map[string]string{}
		mimeParts(t, m.Header.Get("Content-Type"), m.Body, parts)
		if parts["text/calendar; method="+method+"; charset=UTF-8"] != ics {
			t.Fatalf("%s: calendar part missing: %q", method, parts)
		}
		if parts[`application/ics; method=`+method+`; name="invite.ics"`] != ics {
			t.Fatalf("%s: attachment missing: %q", method, parts)
		}
		if parts["text/plain; charset=UTF-8"] != "Alice invited you." {
			t.Fatalf("%s: note %q", method, parts)
		}

		// Dave, with PGP/MIME: the client's message, encrypted to his key.
		m, err = mail.ReadMessage(strings.NewReader(got["dave@pgp.test"]))
		if err != nil {
			t.Fatal(err)
		}
		mt, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
		if mt != "multipart/encrypted" || m.Header.Get("From") != `"Alice" <alice@example.test>` {
			t.Fatalf("%s: PGP/MIME headers %v", method, m.Header)
		}
		mr := multipart.NewReader(m.Body, params["boundary"])
		mr.NextPart()
		p, _ := mr.NextPart()
		armored, _ := io.ReadAll(p)
		enc, err := crypto.NewPGPMessageFromArmored(string(armored))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := dave.Decrypt(enc, nil, 0)
		if err != nil {
			t.Fatalf("%s: dave's message: %v", method, err)
		}
		if plain.GetString() != strings.ReplaceAll(mimeBody, "\r\n", "\n") {
			t.Fatalf("%s: dave's message: %q", method, plain.GetString())
		}
	}

	// Only the external recipients went into the outbox, and their messages
	// are erased once sent.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM mail_outbox WHERE mime IS NOT NULL`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d messages kept after sending", waiting)
		}
		time.Sleep(20 * time.Millisecond)
	}
	rows, err := st.SystemQ("test").Query(`SELECT recipient FROM mail_outbox WHERE kind='calendar_invitation' AND state=1`)
	if err != nil {
		t.Fatal(err)
	}
	var rcpts []string
	for rows.Next() {
		var r string
		rows.Scan(&r)
		rcpts = append(rcpts, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	sort.Strings(rcpts)
	if strings.Join(rcpts, ",") != "carol@elsewhere.test,carol@elsewhere.test,dave@pgp.test,dave@pgp.test" {
		t.Fatalf("outbox recipients: %v", rcpts)
	}

	// Refused: another user's address as the sender, by email or by ID.
	req := invitation(t, signer, dave, "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nEND:VCALENDAR\r\n", "x", "Content-Type: text/plain\r\n\r\nx")
	foreign := merge(req, J{"Message": merge(req["Message"].(J), J{"Sender": J{"Address": "bob@example.test", "Name": "Bob"}})})
	caRefused(alice, "POST", "/mail/v4/messages/send/direct", foreign, 422, 2011)
	bobAddr := bob.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"].(string)
	foreignID := merge(req, J{"Message": merge(req["Message"].(J), J{"AddressID": bobAddr})})
	caRefused(alice, "POST", "/mail/v4/messages/send/direct", foreignID, 422, 2011)
	// Header injection in the subject or a recipient name.
	inject := merge(req, J{"Message": merge(req["Message"].(J), J{"Subject": "Hi\r\nBcc: victim@elsewhere.test"})})
	caRefused(alice, "POST", "/mail/v4/messages/send/direct", inject, 422, 2001)
	// A package naming someone who is not a recipient.
	extra := merge(req, J{"Message": merge(req["Message"].(J), J{"ToList": []J{{"Address": "carol@elsewhere.test"}}})})
	caRefused(alice, "POST", "/mail/v4/messages/send/direct", extra, 422, 2001)
	// Anything but a calendar invitation.
	notICS := merge(req, J{"Message": merge(req["Message"].(J), J{"Attachments": []J{{"Filename": "a.exe", "MIMEType": "application/octet-stream", "Contents": "AAAA"}}})})
	caRefused(alice, "POST", "/mail/v4/messages/send/direct", notICS, 422, 2001)
	caRefused(alice.as("", ""), "POST", "/mail/v4/messages/send/direct", req, 401, 401)
	select {
	case m := <-mails:
		t.Fatalf("a refused request sent mail to %s", m.to)
	case <-time.After(100 * time.Millisecond):
	}
}

// Invitations only to people on this server are accepted and dropped, and
// a user who sends too many is slowed down.
func TestContractMailSendDirectInternalAndRateLimit(t *testing.T) {
	_, bob, _, mails := mailUsers(t)
	sk, _ := crypto.GenerateSessionKey()
	ics := "BEGIN:VCALENDAR\r\nMETHOD:REPLY\r\nEND:VCALENDAR\r\n"
	data, _ := sk.Encrypt(crypto.NewPlainMessageFromString(ics))
	body, _ := sk.Encrypt(crypto.NewPlainMessageFromString("note"))
	req := J{
		"Message": J{
			"ToList": []J{{"Address": "alice@example.test", "Name": "Alice"}}, "Subject": "Accepted: Lunch",
			"Sender":      J{"Address": "bob@example.test", "Name": "Bob"},
			"Attachments": []J{{"Filename": "invite.ics", "MIMEType": "text/calendar; method=REPLY", "Contents": std64(data)}},
		},
		"Packages": []J{{"MIMEType": "text/plain", "Type": 1, "Body": std64(body),
			"Addresses": J{"alice@example.test": J{"Type": 1, "BodyKeyPacket": "AAAA"}}}},
	}
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		status, res := bob.call("POST", "/mail/v4/messages/send/direct", req)
		switch {
		case status == 200 && code(res) == 1000:
		case status == 429:
			limited = true
		default:
			t.Fatalf("send %d: %d %v", i, status, res)
		}
	}
	if !limited {
		t.Fatal("no rate limit")
	}
	select {
	case m := <-mails:
		t.Fatalf("mail to an internal recipient: %s", m.to)
	case <-time.After(100 * time.Millisecond):
	}
}

// An outside address an admin gave an account without proof is that
// account only inside its own organization: an invitation anyone else
// sends to the address still goes out to the real mailbox.
func TestMailGoesOutPastAnUnprovenAddress(t *testing.T) {
	alice, _, st, mails := mailUsers(t)
	if _, err := st.SystemQ("test").Exec(`INSERT INTO addresses(id,user_id,email,ord,unvouched)
		SELECT 'planted', id, 'carol@elsewhere.test', 2, 1 FROM users WHERE name='frank'`); err != nil {
		t.Fatal(err)
	}
	signer, dave := mailKeyRing(t, "alice@example.test"), mailKeyRing(t, "dave@pgp.test")
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Proton AG//WebCalendar//EN\r\nMETHOD:REQUEST" +
		"\r\nBEGIN:VEVENT\r\nUID:abc@proton.me\r\nSUMMARY:Lunch\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	mimeBody := "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n--b--\r\n"
	alice.ok("POST", "/mail/v4/messages/send/direct", invitation(t, signer, dave, ics, "Alice invited you.", mimeBody))
	got := map[string]bool{}
	for range 2 {
		select {
		case m := <-mails:
			got[m.to] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("delivered %v", got)
		}
	}
	if !got["carol@elsewhere.test"] {
		t.Fatalf("carol's own mailbox got nothing: %v", got)
	}
}

// relayMailer is a rawMailer whose relay sends as one fixed address.
type relayMailer struct {
	rawMailer
	from string
}

func (f relayMailer) FromAddress() *mail.Address { return &mail.Address{Address: f.from} }

// An invitation from an address on a domain the relay does not send for
// goes out from the relay's own address as "Alice via FSS", with replies to
// Alice, so it passes DMARC at the recipient. On the relay's own domain it
// keeps the user's address.
func TestMailSendDirectFromRelayDomain(t *testing.T) {
	for _, tc := range []struct {
		relay, from, replyTo string
		unvouched            bool
	}{
		{"drive@relay.test", `"Alice via FSS" <drive@relay.test>`, `"Alice" <alice@example.test>`, false},
		{"drive@example.test", `"Alice" <alice@example.test>`, "", false},
		// An address nobody proved is not vouched for by the relay.
		{"drive@relay.test", `"Alice" <alice@example.test>`, "", true},
	} {
		mails := relayMailer{make(rawMailer, 16), tc.relay}
		alice, st, _ := newServerWith(t, server.Config{Mailer: mails, Domain: "example.test"})
		if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("password alice"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, res := alice.login("alice", "password alice"); status != 200 {
			t.Fatalf("login: %v", res)
		}
		if tc.unvouched {
			if _, err := st.DB.Exec(`UPDATE addresses SET unvouched=1 WHERE email='alice@example.test'`); err != nil {
				t.Fatal(err)
			}
		}
		signer, dave := mailKeyRing(t, "alice@example.test"), mailKeyRing(t, "dave@pgp.test")
		ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Proton AG//WebCalendar//EN\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:abc@proton.me\r\nSUMMARY:Lunch\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		mimeBody := "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n--b--\r\n"
		if res := alice.ok("POST", "/mail/v4/messages/send/direct", invitation(t, signer, dave, ics, "Alice invited you.", mimeBody)); code(res) != 1000 {
			t.Fatalf("send: %v", res)
		}
		var body string
		for body == "" {
			select {
			case m := <-mails.rawMailer:
				if m.to == "carol@elsewhere.test" {
					body = m.body
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no mail to carol")
			}
		}
		m, err := mail.ReadMessage(strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Header.Get("From"); got != tc.from {
			t.Errorf("relay %s: From %q, want %q", tc.relay, got, tc.from)
		}
		if got := m.Header.Get("Reply-To"); got != tc.replyTo {
			t.Errorf("relay %s: Reply-To %q, want %q", tc.relay, got, tc.replyTo)
		}
	}
}
