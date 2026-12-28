package account

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/kt"
)

// Querier is what AddressTaken reads with: a database, a transaction or a
// scoped store.Q.
type Querier interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

// AddressTaken says whether a new address email would be another spelling
// of an address that exists (j.doe@ next to jdoe@, J-Doe+x@ ...), or of one
// that was ever in the key transparency tree, even if it was deleted since.
// Key transparency, like Proton, treats all spellings as one address
// (kt.CanonicalEmail): two holders would each break the other's history, and
// a newcomer could otherwise take over a deleted address's history. vrf is
// the server's key transparency key; nil skips the tree check. Load it
// before a transaction: loading may write.
func AddressTaken(q Querier, vrf *kt.VRFKey, email string) (bool, error) {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false, nil
	}
	want := kt.CanonicalEmail(email)
	// Unvouched outside addresses and guests stay out of key transparency,
	// so they take no spelling from anyone.
	rows, err := q.Query(`SELECT email FROM addresses WHERE lower(email) COLLATE "C" ILIKE ? AND unvouched=0 AND email COLLATE "C" NOT ILIKE 'guest:%'`,
		"%@"+strings.ToLower(email[at+1:]))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return false, err
		}
		if kt.CanonicalEmail(e) == want {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	rows.Close()
	if vrf == nil {
		return false, nil
	}
	in, err := kt.VRFInput(email)
	if errors.Is(err, kt.ErrNotASCII) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, out, err := vrf.Prove(in)
	if err != nil {
		return false, err
	}
	var n int
	err = q.QueryRow(`SELECT COUNT(*) FROM kt_identities WHERE vrf_prefix=?`, kt.IdentityPrefix(out)).Scan(&n)
	return n > 0, err
}

// LoadVRFKey is the server's key transparency VRF key, from its persistent
// secret.
func LoadVRFKey(secret func(string) ([]byte, error)) (*kt.VRFKey, error) {
	seed, err := secret("kt-vrf-key")
	if err != nil {
		return nil, err
	}
	return kt.NewVRFKey(seed)
}
