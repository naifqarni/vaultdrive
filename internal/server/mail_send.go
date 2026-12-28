package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/mail"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// POST /mail/v4/messages/send/direct: the route Proton Calendar's web client
// uses to email invitations, replies and cancellations (useSendIcs.ts in
// packages/calendar-settings). There is no mail app here, so the route only
// does what the calendar needs:
//
//   - Recipients on this server (SEND_PM packages, or any address hosted
//     here) get nothing: in-organization invitations reach them through the
//     calendar itself.
//   - External recipients in the clear (SEND_CLEAR) get an iMIP email built
//     here: the client gives the body's and the attachment's session keys in
//     the clear for them (that is how Proton's own API works), so the server
//     decrypts the note and the .ics file and composes a text/plain part, a
//     text/calendar part with the object's METHOD and the .ics attachment.
//   - External recipients with PGP/MIME (SEND_PGP_MIME, SEND_CLEAR_MIME) get
//     the MIME message the client built: encrypted to their key and wrapped
//     as multipart/encrypted, or, signed-only, decrypted with the clear body
//     key and sent unsigned (the server does not hold the user's keys).
//   - PGP/Inline-encrypted and encrypted-to-outside recipients are skipped:
//     the calendar does not produce those for invitations.
//
// Every message goes through the outbox (mail_outbox.go) from the signed-in
// user's own address, only to recipients named in the packages.
func (s *Server) mailSendRoutes() {
	s.handle("POST /mail/v4/messages/send/direct", true, s.sendDirect)
}

// Package types (PACKAGE_TYPE in the clients' mailSettings.ts).
const (
	sendPM        = 1
	sendEO        = 2
	sendClear     = 4
	sendPGPInline = 8
	sendPGPMIME   = 16
	sendClearMIME = 32
)

const (
	// maxSendRecipients caps the recipients of one request (a calendar
	// event's attendees).
	maxSendRecipients = 100
	// maxSendBody caps the request body.
	maxSendBody = 4 << 20
	// maxSendText caps the decrypted note, maxSendICS the decrypted .ics
	// file and maxSendMIME a decrypted client-built MIME message.
	maxSendText = 64 << 10
	maxSendICS  = 1 << 20
	maxSendMIME = 2 << 20
	// maxSendSubject caps the subject, in bytes.
	maxSendSubject = 512
	// defaultMailSendRate is how many send requests a user may make per
	// minute (half of it at once); saving an event with attendees makes one
	// to three.
	defaultMailSendRate = 30
)

type sendRecipient struct {
	Address string
	Name    string
}

type sendKey struct {
	Key       string
	Algorithm *string
}

type sendPackage struct {
	Addresses map[string]struct {
		Type          int
		BodyKeyPacket string
	}
	MIMEType       string
	Body           string
	Type           int
	BodyKey        *sendKey
	AttachmentKeys []sendKey
}

type sendMessage struct {
	AddressID   string
	ToList      []sendRecipient
	CCList      []sendRecipient
	BCCList     []sendRecipient
	Subject     string
	Sender      *sendRecipient
	Attachments []struct {
		Filename string
		MIMEType string
		Contents string
	}
}

type sendDirectReq struct {
	Message  sendMessage
	Packages []sendPackage
}

// outgoing is one message to one external recipient.
type outgoing struct {
	to  string
	msg []byte
}

func sendInvalid(msg string) error {
	return errf(http.StatusUnprocessableEntity, codeInvalidValue, msg)
}

func (s *Server) sendDirect(c *ctx) (J, error) {
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	if err := s.allowMailSend(c); err != nil {
		return nil, err
	}
	var req sendDirectReq
	if err := json.NewDecoder(http.MaxBytesReader(c.w, c.r.Body, maxSendBody)).Decode(&req); err != nil {
		return nil, errBadInput
	}
	m := &req.Message
	env, listed, err := s.sendEnvelope(c, m)
	if err != nil {
		return nil, err
	}

	// The calendar sends exactly one attachment, the .ics file.
	if len(m.Attachments) != 1 || !isCalendarType(m.Attachments[0].MIMEType) {
		return nil, sendInvalid("Only calendar invitations can be sent")
	}
	att := m.Attachments[0]
	attData, err := attachmentDataPacket(att.Contents)
	if err != nil {
		return nil, err
	}

	out, recipients, skipped, err := s.packageMessages(c.tenantID, &req, env, listed, att.Filename, attData)
	if err != nil {
		return nil, err
	}
	if recipients == 0 {
		return nil, sendInvalid("No recipients")
	}
	if skipped > 0 {
		s.log.Warn("calendar email not sent to recipients with PGP/Inline or password encryption", "user", c.userID, "count", skipped)
	}
	if len(out) > 0 && s.cfg.Mailer == nil {
		s.log.Warn("calendar email dropped: no mail server is set up", "user", c.userID, "count", len(out))
		out = nil
	}
	for _, o := range out {
		id, err := s.enqueueRawMail(c.r.Context(), mailCalendar, o.to, m.Subject, o.msg)
		if err != nil {
			return nil, err
		}
		go func() {
			if _, err := s.deliverMail(context.Background(), id); err != nil {
				s.log.Error("mail outbox", "id", id, "err", err)
			}
		}()
	}
	return J{}, nil
}

// sendEnvelope checks the sender (one of the user's own addresses) and the
// header recipient lists, and returns the envelope and the listed addresses.
func (s *Server) sendEnvelope(c *ctx, m *sendMessage) (mail.Envelope, map[string]bool, error) {
	// From: one of the user's own addresses.
	if m.Sender == nil || m.Sender.Address == "" {
		return mail.Envelope{}, nil, sendInvalid("No sender")
	}
	var addrID, fromEmail string
	var unvouched bool
	err := c.db().QueryRow(`SELECT id, email, unvouched<>0 FROM addresses WHERE user_id=? AND email=? COLLATE NOCASE`, c.userID, strings.TrimSpace(m.Sender.Address)).Scan(&addrID, &fromEmail, &unvouched)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && m.AddressID != "" && m.AddressID != addrID) {
		return mail.Envelope{}, nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You can only send from your own address")
	}
	if err != nil {
		return mail.Envelope{}, nil, err
	}
	if strings.ContainsAny(m.Sender.Name, "\r\n") || len(m.Sender.Name) > 256 {
		return mail.Envelope{}, nil, sendInvalid("Invalid sender name")
	}
	from := &netmail.Address{Name: m.Sender.Name, Address: fromEmail}
	var replyTo *netmail.Address
	// Only an address the user is known to hold is vouched for this way: an
	// address an administrator attached without proof, or one kept after
	// leaving an organization, keeps its own From, as before.
	proven := !unvouched && !strings.HasPrefix(fromEmail, "guest:") && !strings.HasPrefix(fromEmail, "left:")
	if sys := s.systemFrom(); sys != nil && proven && !strings.EqualFold(mailDomain(fromEmail), mailDomain(sys.Address)) {
		// The relay can sign and send for its own domain, not for the
		// user's: a From on the user's domain fails DMARC at the
		// recipient. Send as "Alice via <brand>" from the server's own
		// address, with replies to Alice, as calendar services do. The
		// invitation's ORGANIZER stays the user, so iMIP answers reach them.
		name := m.Sender.Name
		if name == "" {
			// A display name holding an address looks like phishing to
			// mail clients; use the address's local part.
			name, _, _ = strings.Cut(fromEmail, "@")
		}
		replyTo = from
		from = &netmail.Address{Name: name + " via " + s.brand(), Address: sys.Address}
	}
	if strings.ContainsAny(m.Subject, "\r\n") || len(m.Subject) > maxSendSubject {
		return mail.Envelope{}, nil, sendInvalid("Invalid subject")
	}

	// Recipients: the header lists, then the packages, which must only name
	// people in them.
	listed := map[string]bool{}
	header := func(list []sendRecipient) ([]*netmail.Address, error) {
		var out []*netmail.Address
		for _, r := range list {
			a, err := checkRecipient(r.Address)
			if err != nil {
				return nil, err
			}
			if strings.ContainsAny(r.Name, "\r\n") || len(r.Name) > 256 {
				return nil, sendInvalid("Invalid recipient name")
			}
			listed[strings.ToLower(a)] = true
			out = append(out, &netmail.Address{Name: r.Name, Address: a})
		}
		return out, nil
	}
	if len(m.ToList)+len(m.CCList)+len(m.BCCList) > maxSendRecipients {
		return mail.Envelope{}, nil, sendInvalid("Too many recipients (at most " + strconv.Itoa(maxSendRecipients) + ")")
	}
	to, err := header(m.ToList)
	if err != nil {
		return mail.Envelope{}, nil, err
	}
	cc, err := header(m.CCList)
	if err != nil {
		return mail.Envelope{}, nil, err
	}
	if _, err := header(m.BCCList); err != nil {
		return mail.Envelope{}, nil, err
	}
	return mail.Envelope{From: from, ReplyTo: replyTo, To: to, Cc: cc, Subject: m.Subject}, listed, nil
}

// systemFrom is the address the configured mailer sends from, or nil when
// there is none or it does not say.
func (s *Server) systemFrom() *netmail.Address {
	f, ok := s.cfg.Mailer.(interface{ FromAddress() *netmail.Address })
	if !ok {
		return nil
	}
	return f.FromAddress()
}

// mailDomain is the part of an address after its last @.
func mailDomain(addr string) string {
	return addr[strings.LastIndexByte(addr, '@')+1:]
}

// packageMessages builds one outgoing message per external recipient of
// the packages. Recipients hosted here get nothing: the calendar delivers.
func (s *Server) packageMessages(tenant string, req *sendDirectReq, env mail.Envelope, listed map[string]bool, filename string, attData []byte) ([]outgoing, int, int, error) {
	var out []outgoing
	seen := map[string]bool{}
	recipients, skipped, internal := 0, 0, 0
	now := s.now()
	for i := range req.Packages {
		p := &req.Packages[i]
		if len(p.Addresses) == 0 {
			continue
		}
		// Built on first use: one message serves every clear recipient of
		// the package.
		var clearMsg, clearMIME []byte
		for email, a := range p.Addresses {
			addr, err := checkRecipient(email)
			if err != nil {
				return nil, 0, 0, err
			}
			key := strings.ToLower(addr)
			if !listed[key] {
				return nil, 0, 0, sendInvalid("A package names someone who is not a recipient")
			}
			if seen[key] {
				return nil, 0, 0, sendInvalid("A recipient is in two packages")
			}
			seen[key] = true
			if recipients++; recipients > maxSendRecipients {
				return nil, 0, 0, sendInvalid("Too many recipients")
			}
			local, err := s.hostedAddress(tenant, addr)
			if err != nil {
				return nil, 0, 0, err
			}
			if a.Type == sendPM || local {
				internal++
				continue
			}
			switch {
			case a.Type == sendClear && p.MIMEType != "multipart/mixed":
				if clearMsg == nil {
					if clearMsg, err = s.clearInvitation(p, env, filename, attData, now); err != nil {
						return nil, 0, 0, err
					}
				}
				out = append(out, outgoing{addr, clearMsg})
			case a.Type == sendClearMIME && p.MIMEType == "multipart/mixed":
				if clearMIME == nil {
					entity, err := decryptPart(p.BodyKey, p.Body, maxSendMIME)
					if err != nil {
						return nil, 0, 0, err
					}
					if clearMIME, err = mail.ComposeMIME(env, entity, now); err != nil {
						return nil, 0, 0, sendInvalid("Invalid MIME message")
					}
				}
				out = append(out, outgoing{addr, clearMIME})
			case a.Type == sendPGPMIME && p.MIMEType == "multipart/mixed":
				msg, err := pgpMIMEMessage(env, p.Body, a.BodyKeyPacket, now)
				if err != nil {
					return nil, 0, 0, err
				}
				out = append(out, outgoing{addr, msg})
			case a.Type == sendPGPInline || a.Type == sendEO:
				skipped++
			default:
				return nil, 0, 0, sendInvalid("Unsupported package type")
			}
		}
	}
	return out, recipients, skipped, nil
}

// allowMailSend charges a send request to the user's own bucket, much
// smaller than the per-session limit: the route sends email to the outside.
// The bucket is in the database, so it is one total across servers.
func (s *Server) allowMailSend(c *ctx) error {
	ctx := store.System(c.Context(), "mail send limit")
	ok, wait, err := store.TakeToken(ctx, s.st.With(ctx), "mail-send:"+c.userID, defaultMailSendRate, defaultMailSendRate/2, time.Now())
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	s.m.rateLimited.With("mail_send").Inc()
	c.w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	return errf(http.StatusTooManyRequests, codeTooManyAttempts, "Too many emails sent. Please try again later")
}

// checkRecipient returns the bare address, refusing anything that could
// carry a header or more than one address.
func checkRecipient(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 254 || strings.ContainsAny(s, "\r\n<>,;\" ") {
		return "", sendInvalid("Invalid recipient address")
	}
	a, err := netmail.ParseAddress(s)
	if err != nil || a.Address != s {
		return "", sendInvalid("Invalid recipient address")
	}
	return s, nil
}

// hostedAddress reports whether an address belongs to an account on this
// server, as seen from tenant. An outside address an admin attached without
// proof (org_guests.go) is that account only inside its own organization: mail
// from anyone else still goes out to the real mailbox.
func (s *Server) hostedAddress(tenant, email string) (bool, error) {
	var userID string
	var unvouched bool
	err := s.st.DB.QueryRow(`SELECT user_id, unvouched FROM addresses WHERE email=? COLLATE NOCASE`, email).Scan(&userID, &unvouched)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || !unvouched {
		return err == nil, err
	}
	owner, err := tenantOf(s.st.DB, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && owner == tenant, err
}

func isCalendarType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	return strings.HasPrefix(t, "text/calendar") || strings.HasPrefix(t, "application/ics")
}

// clearInvitation decrypts a clear package's note and the .ics file with
// the session keys the client gave in the clear, and builds the email.
func (s *Server) clearInvitation(p *sendPackage, env mail.Envelope, filename string, attData []byte, now time.Time) ([]byte, error) {
	text, err := decryptPart(p.BodyKey, p.Body, maxSendText)
	if err != nil {
		return nil, err
	}
	if len(p.AttachmentKeys) != 1 {
		return nil, sendInvalid("Missing attachment key")
	}
	ics, err := decryptData(&p.AttachmentKeys[0], attData, maxSendICS)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(ics, []byte("BEGIN:VCALENDAR")) {
		return nil, sendInvalid("The attachment is not a calendar object")
	}
	msg, err := mail.ComposeInvitation(mail.Invitation{Envelope: env, Text: string(text), ICS: ics, Filename: filename}, now)
	if err != nil {
		return nil, sendInvalid("Invalid message")
	}
	return msg, nil
}

// decryptPart decrypts a base64 data packet with a clear session key.
func decryptPart(k *sendKey, b64 string, limit int) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) == 0 {
		return nil, sendInvalid("Invalid encrypted body")
	}
	return decryptData(k, data, limit)
}

func decryptData(k *sendKey, data []byte, limit int) ([]byte, error) {
	if k == nil {
		return nil, sendInvalid("Missing session key")
	}
	token, err := base64.StdEncoding.DecodeString(k.Key)
	if err != nil || len(token) == 0 {
		return nil, sendInvalid("Invalid session key")
	}
	algo := ""
	if k.Algorithm != nil {
		algo = *k.Algorithm
	}
	switch algo {
	case "aes128", "aes192", "aes256", "": // "" is a v6 (SEIPDv2) session key
	default:
		return nil, sendInvalid("Unsupported session key algorithm")
	}
	pm, err := crypto.NewSessionKeyFromToken(token, algo).Decrypt(data)
	if err != nil {
		return nil, sendInvalid("The message could not be decrypted with its session key")
	}
	out := pm.GetBinary()
	if len(out) > limit {
		return nil, sendInvalid("The message is too large")
	}
	return out, nil
}

// pgpMIMEMessage wraps a PGP/MIME package for one recipient: their key
// packet and the package's data packet, armored, as multipart/encrypted.
func pgpMIMEMessage(env mail.Envelope, body, keyPacket string, now time.Time) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(body)
	if err != nil || len(data) == 0 || len(data) > maxSendMIME {
		return nil, sendInvalid("Invalid encrypted body")
	}
	kp, err := base64.StdEncoding.DecodeString(keyPacket)
	if err != nil || len(kp) == 0 || len(kp) > 4096 {
		return nil, sendInvalid("Invalid body key packet")
	}
	if pkts, err := splitPackets(kp); err != nil || len(pkts) != 1 || (pkts[0].tag != 1 && pkts[0].tag != 3) {
		return nil, sendInvalid("Invalid body key packet")
	}
	if pkts, err := splitPackets(data); err != nil || len(pkts) != 1 || !isDataPacket(pkts[0].tag) {
		return nil, sendInvalid("Invalid encrypted body")
	}
	armored, err := crypto.NewPGPSplitMessage(kp, data).GetArmored()
	if err != nil {
		return nil, err
	}
	msg, err := mail.ComposeMIME(env, mail.PGPMIME(armored), now)
	if err != nil {
		return nil, sendInvalid("Invalid message")
	}
	return msg, nil
}

// attachmentDataPacket finds the encrypted data in an attachment's
// Contents. The calendar sends the data, key and signature packets run
// together (useSendIcs.ts: "not a valid OpenPGP message"); only the data
// packet is needed, with the session key from the package.
func attachmentDataPacket(contents string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(contents)
	if err != nil || len(b) == 0 {
		return nil, sendInvalid("Invalid attachment")
	}
	pkts, err := splitPackets(b)
	if err != nil {
		return nil, sendInvalid("Invalid attachment")
	}
	var data []byte
	for _, p := range pkts {
		if isDataPacket(p.tag) {
			if data != nil {
				return nil, sendInvalid("Invalid attachment")
			}
			data = p.raw
		}
	}
	if data == nil {
		return nil, sendInvalid("Invalid attachment")
	}
	return data, nil
}

// isDataPacket: symmetrically encrypted data (9), SEIPD (18), AEAD (20).
func isDataPacket(tag int) bool { return tag == 9 || tag == 18 || tag == 20 }

type pgpPacket struct {
	tag int
	raw []byte // the whole packet, header included
}

// splitPackets cuts a run of OpenPGP packets (RFC 9580, section 4.2) apart
// without parsing them.
func splitPackets(b []byte) ([]pgpPacket, error) {
	var out []pgpPacket
	for i := 0; i < len(b); {
		start := i
		h := b[i]
		i++
		if h&0x80 == 0 {
			return nil, errors.New("not an OpenPGP packet")
		}
		var tag int
		if h&0x40 != 0 { // new format
			tag = int(h & 0x3f)
			for {
				if i >= len(b) {
					return nil, errors.New("truncated packet")
				}
				o := int(b[i])
				var n int
				partial := false
				switch {
				case o < 192:
					n, i = o, i+1
				case o < 224:
					if i+1 >= len(b) {
						return nil, errors.New("truncated packet")
					}
					n, i = (o-192)<<8+int(b[i+1])+192, i+2
				case o == 255:
					if i+4 >= len(b) {
						return nil, errors.New("truncated packet")
					}
					n, i = int(b[i+1])<<24|int(b[i+2])<<16|int(b[i+3])<<8|int(b[i+4]), i+5
				default:
					n, i, partial = 1<<(o&0x1f), i+1, true
				}
				if n < 0 || i+n > len(b) {
					return nil, errors.New("truncated packet")
				}
				i += n
				if !partial {
					break
				}
			}
		} else { // old format
			tag = int(h>>2) & 0x0f
			var n int
			switch h & 3 {
			case 0:
				if i >= len(b) {
					return nil, errors.New("truncated packet")
				}
				n, i = int(b[i]), i+1
			case 1:
				if i+1 >= len(b) {
					return nil, errors.New("truncated packet")
				}
				n, i = int(b[i])<<8|int(b[i+1]), i+2
			case 2:
				if i+3 >= len(b) {
					return nil, errors.New("truncated packet")
				}
				n, i = int(b[i])<<24|int(b[i+1])<<16|int(b[i+2])<<8|int(b[i+3]), i+4
			default:
				n = len(b) - i
			}
			if n < 0 || i+n > len(b) {
				return nil, errors.New("truncated packet")
			}
			i += n
		}
		out = append(out, pgpPacket{tag: tag, raw: b[start:i]})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no packets")
	}
	return out, nil
}
