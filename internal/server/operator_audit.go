package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// The operator log (docs/admin.md, "Operator log").
//
// Every action an operator takes, in the panel, through its API or with the
// operator commands, is appended to operator_audit with who took it (the
// operator's ID and name), what it was, on what, when and from which
// address. The table is append-only: triggers refuse UPDATE and DELETE, and
// retention never touches it. Each entry is numbered from 1 and holds the
// SHA-256 of its own fields and of the entry before it; operator_audit_head
// holds the last number and hash. Editing, removing or reordering an entry,
// even with the triggers dropped, breaks the chain from there on, and
// removing the newest entries leaves a head that no entry matches.
//
// audit_events (audit.go) still gets its own copy of the actions that touch
// an organization, so the organization's admins see them in their Activity
// monitor; this log is the operators' own and names the person.

// opEntry is one entry of the operator log.
type opEntry struct {
	Seq          int64
	Time         int64
	OperatorID   string
	OperatorName string
	Action       string
	Target       string
	Tenant       string
	ClientIP     string
	RequestID    string
	PrevHash     string
	Hash         string
}

// chainHash is the hash an entry must carry: SHA-256 over a JSON array of
// its fields in a fixed order, the previous entry's hash included.
func (e opEntry) chainHash() string {
	b, _ := json.Marshal([]any{"vaultdrive-operator-log-v1", e.Seq, e.Time, e.OperatorID, e.OperatorName,
		e.Action, e.Target, e.Tenant, e.ClientIP, e.RequestID, e.PrevHash})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// appendOperatorLog adds e to the operator log, after the newest entry.
// Entries are numbered one at a time: the transaction first bumps the head
// row, which on Postgres also locks it until the entry is in.
func appendOperatorLog(ctx context.Context, st *store.Store, e opEntry) error {
	if e.Time == 0 {
		e.Time = store.Now()
	}
	if e.OperatorName == "" {
		e.OperatorName = e.OperatorID
	}
	return st.TxContext(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "operator-log"); err != nil {
			return err
		}
		row := e
		var err error
		if row.Seq, row.PrevHash, err = store.NextOperatorLogSeq(context.TODO(), tx); err != nil {
			return err
		}
		row.Hash = row.chainHash()
		return store.AddOperatorLogEntry(context.TODO(), tx, store.OperatorLogEntry(row))
	})
}

// OperatorLogCheck is the result of checking the operator log's chain.
type OperatorLogCheck struct {
	Intact   bool
	Entries  int64
	HeadSeq  int64
	HeadHash string
	// BrokenAt is the number of the first entry that does not fit, or the
	// head's number when the newest entries are missing.
	BrokenAt int64
	Problem  string
}

// VerifyOperatorLog walks the whole operator log and checks every link.
func VerifyOperatorLog(ctx context.Context, st *store.Store) (OperatorLogCheck, error) {
	var c OperatorLogCheck
	var err error
	if c.HeadSeq, c.HeadHash, err = store.OperatorLogHead(ctx, st.DB); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = sql.ErrNoRows // verifyOperatorLog's "no head" answer
		}
		return c, err
	}
	fail := func(seq int64, problem string) (OperatorLogCheck, error) {
		c.BrokenAt, c.Problem = seq, problem
		return c, nil
	}
	prev := ""
	var want int64 = 1
	const batch = 1000
	for {
		page, err := store.OperatorLogFrom(ctx, st.DB, want, batch)
		if err != nil {
			return c, err
		}
		for _, se := range page {
			e := opEntry(se)
			switch {
			case e.Seq != want:
				return fail(want, "entry "+strconv.FormatInt(want, 10)+" is missing")
			case e.PrevHash != prev:
				return fail(e.Seq, "entry "+strconv.FormatInt(e.Seq, 10)+" does not follow the entry before it")
			case e.chainHash() != e.Hash:
				return fail(e.Seq, "entry "+strconv.FormatInt(e.Seq, 10)+" was changed")
			}
			prev = e.Hash
			want++
			c.Entries++
		}
		if len(page) < batch {
			break
		}
	}
	if c.Entries != c.HeadSeq || prev != c.HeadHash {
		return fail(c.Entries+1, "the log ends at entry "+strconv.FormatInt(c.Entries, 10)+
			" but its head says "+strconv.FormatInt(c.HeadSeq, 10))
	}
	c.Intact = true
	return c, nil
}

// operatorLog lists the operator log, newest first. q matches an
// operator's name, the start of an action, or text in its target.
func (a *adminAPI) operatorLog(r *http.Request) (any, error) {
	offset, q := page(r)
	var f store.OperatorLogFilter
	if q != "" {
		f = store.OperatorLogFilter{Name: q, ActionLike: strings.TrimPrefix(likePattern(q), "%"), TargetLike: likePattern(q)}
	}
	total, entries, err := store.OperatorLogPage(r.Context(), a.s.st.DB, f, adminPageSize, offset)
	if err != nil {
		return nil, err
	}
	list := []J{}
	for _, e := range entries {
		list = append(list, J{"Seq": e.Seq, "Time": e.Time, "OperatorID": e.OperatorID, "Operator": e.OperatorName, "Action": e.Action,
			"Target": e.Target, "TenantID": e.Tenant, "ClientIP": e.ClientIP, "RequestID": e.RequestID, "Hash": e.Hash})
	}
	return J{"Entries": list, "Total": total, "Offset": offset, "PageSize": adminPageSize}, nil
}

// verifyOperatorLog answers the chain check. Keep HeadSeq and HeadHash
// somewhere else from time to time: a later log must hold that hash at that
// number, which also catches the whole log being rewritten.
func (a *adminAPI) verifyOperatorLog(r *http.Request) (any, error) {
	c, err := VerifyOperatorLog(r.Context(), a.s.st)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, adminErr(http.StatusInternalServerError, "The operator log's head is missing")
		}
		return nil, err
	}
	return c, nil
}
