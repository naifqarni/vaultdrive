package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Contacts: a user's own contacts (their vCards, stored as the client sent
// them) and the addresses read from the cards that are not encrypted, which
// listings and the share dialog's autocomplete search.

// Contact is one of a user's own contacts.
type Contact struct {
	ID, UserID, Name  string
	Cards             string // the cards, as JSON
	Created, Modified int64
}

// ContactEmail is one address of a contact.
type ContactEmail struct {
	ID, ContactID, Name, Email string
	Ord                        int
	// Proton is set when the address belongs to an account on this server.
	Proton bool
}

// GetContact returns one of a user's contacts, or ErrNotFound.
func GetContact(ctx context.Context, q Querier, userID, id string) (Contact, error) {
	c := Contact{ID: id, UserID: userID}
	err := q.QueryRowContext(ctx, `SELECT name, cards, created, modified FROM contacts WHERE id=? AND user_id=?`, id, userID).
		Scan(&c.Name, &c.Cards, &c.Created, &c.Modified)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// CountContacts is the number of a user's contacts.
func CountContacts(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM contacts WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

// ContactIDs lists the IDs of a user's contacts by name; limit 0 lists all
// of them.
func ContactIDs(ctx context.Context, q Querier, userID string, limit, offset int) ([]string, error) {
	query, args := `SELECT id FROM contacts WHERE user_id=? ORDER BY name, id`, []any{userID}
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}
	return strings1(ctx, q, query, args...)
}

const contactEmailCols = `id, contact_id, name, email, ord,
	EXISTS(SELECT 1 FROM addresses a WHERE a.email=contact_emails.email COLLATE NOCASE)`

func contactEmails(ctx context.Context, q Querier, query string, args ...any) ([]ContactEmail, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ContactEmail
	for rows.Next() {
		var e ContactEmail
		if err := rows.Scan(&e.ID, &e.ContactID, &e.Name, &e.Email, &e.Ord, &e.Proton); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EmailsOfContact lists a contact's addresses in their order.
func EmailsOfContact(ctx context.Context, q Querier, contactID string) ([]ContactEmail, error) {
	return contactEmails(ctx, q, `SELECT `+contactEmailCols+` FROM contact_emails WHERE contact_id=? ORDER BY ord`, contactID)
}

// CountContactEmails is the number of addresses in a user's contacts; with
// email, of those that are that address (in any case).
func CountContactEmails(ctx context.Context, q Querier, userID, email string) (int, error) {
	where, args := contactEmailsWhere(userID, email)
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM contact_emails WHERE `+where, args...).Scan(&n)
	return n, err
}

// UserContactEmails lists the addresses in a user's contacts by name; with
// email, those that are that address (in any case). limit 0 lists all.
func UserContactEmails(ctx context.Context, q Querier, userID, email string, limit, offset int) ([]ContactEmail, error) {
	where, args := contactEmailsWhere(userID, email)
	query := `SELECT ` + contactEmailCols + ` FROM contact_emails WHERE ` + where + ` ORDER BY name, ord`
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}
	return contactEmails(ctx, q, query, args...)
}

func contactEmailsWhere(userID, email string) (string, []any) {
	if email == "" {
		return `user_id=?`, []any{userID}
	}
	return `user_id=? AND email=? COLLATE NOCASE`, []any{userID, email}
}

// ContactEmailAddress is the address of one of a user's contact emails, or
// ErrNotFound.
func ContactEmailAddress(ctx context.Context, q Querier, userID, id string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM contact_emails WHERE id=? AND user_id=?`, id, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return email, err
}

// ContactAddresses lists the addresses of one of a user's contacts, or
// returns ErrNotFound when the user has no such contact.
func ContactAddresses(ctx context.Context, q Querier, userID, id string) ([]string, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM contacts WHERE id=? AND user_id=?`, id, userID).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	return strings1(ctx, q, `SELECT email FROM contact_emails WHERE contact_id=? AND user_id=?`, id, userID)
}

// PutContact stores a contact, new (create) or replacing the one with its
// ID (ErrNotFound when the user has none), and replaces its address list
// with emails. Run it in a transaction.
func PutContact(ctx context.Context, q Querier, c Contact, emails []string, create bool) error {
	w := ctxWrite(ctx)
	if create {
		if _, err := q.ExecContext(w, `INSERT INTO contacts(id,user_id,name,cards,created,modified) VALUES(?,?,?,?,?,?)`,
			c.ID, c.UserID, c.Name, c.Cards, c.Created, c.Modified); err != nil {
			return err
		}
	} else if err := affected(q.ExecContext(w, `UPDATE contacts SET name=?, cards=?, modified=? WHERE id=? AND user_id=?`,
		c.Name, c.Cards, c.Modified, c.ID, c.UserID)); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `DELETE FROM contact_emails WHERE contact_id=?`, c.ID); err != nil {
		return err
	}
	for i, e := range emails {
		if _, err := q.ExecContext(w, `INSERT INTO contact_emails(id,contact_id,user_id,name,email,ord) VALUES(?,?,?,?,?,?)`,
			NewID(), c.ID, c.UserID, c.Name, e, i+1); err != nil {
			return err
		}
	}
	return nil
}

// DeleteContact deletes one of a user's contacts and its addresses, or
// returns ErrNotFound. Run it in a transaction.
func DeleteContact(ctx context.Context, q Querier, userID, id string) error {
	w := ctxWrite(ctx)
	if err := affected(q.ExecContext(w, `DELETE FROM contacts WHERE id=? AND user_id=?`, id, userID)); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `DELETE FROM contact_emails WHERE contact_id=?`, id)
	return err
}

// ClearContacts deletes all of a user's contacts. Run it in a transaction.
func ClearContacts(ctx context.Context, q Querier, userID string) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `DELETE FROM contact_emails WHERE user_id=?`, userID); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `DELETE FROM contacts WHERE user_id=?`, userID)
	return err
}

// OrgContact is another member of a user's organization, or of an
// organization linked to it, listed among the user's contacts.
type OrgContact struct {
	MemberID, OrgID, UserID, Name, Email string
	Created                              int64
	// Linked is set for a member of a linked organization.
	Linked bool
}

// OrgContacts lists the other enabled members of userID's organization whose
// account is not suspended, and those of organizations linked to it when
// both allow sharing outside, with their primary address, leaving out the
// addresses already in userID's own contacts. email, when not empty, keeps
// only that address (in any case). The order is the database's.
func OrgContacts(ctx context.Context, q Querier, userID, email string) ([]OrgContact, error) {
	where := ``
	args := []any{userID, userID}
	if email != "" {
		where = ` AND a.email=? COLLATE NOCASE`
		args = append(args, email)
	}
	rows, err := q.QueryContext(ctx, `SELECT m.id, m.org_id, m.user_id, COALESCE(NULLIF(s.display_name,''), NULLIF(u.display_name,''), u.name), a.email, m.created,
		m.org_id<>me.org_id
		FROM org_members me
		JOIN org_members m ON m.id<>me.id AND m.state=1 AND (m.org_id=me.org_id OR (
			EXISTS(SELECT 1 FROM org_links l WHERE l.state=2 AND
				((l.org_a=me.org_id AND l.org_b=m.org_id) OR (l.org_b=me.org_id AND l.org_a=m.org_id)))
			AND (SELECT external_sharing FROM organizations WHERE id=me.org_id) < 2
			AND (SELECT external_sharing FROM organizations WHERE id=m.org_id) < 2))
		JOIN users u ON u.id=m.user_id AND u.suspended=0
		JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)
		LEFT JOIN address_settings s ON s.address_id=a.id
		WHERE me.user_id=? AND me.state=1
		AND NOT EXISTS(SELECT 1 FROM contact_emails ce WHERE ce.user_id=? AND ce.email=a.email COLLATE NOCASE)`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OrgContact
	for rows.Next() {
		var o OrgContact
		if err := rows.Scan(&o.MemberID, &o.OrgID, &o.UserID, &o.Name, &o.Email, &o.Created, &o.Linked); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// strings1 runs a query of one text column and lists its values.
func strings1(ctx context.Context, q Querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// lower lists ss in lower case.
func lower(ss []string) []string {
	for i, s := range ss {
		ss[i] = strings.ToLower(s)
	}
	return ss
}

// affected is ErrNotFound for a statement that changed no row.
func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
