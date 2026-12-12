package blobstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"time"
)

// Mirror keeps every block in two stores, like a RAID 1 pair of disks: each
// write goes to both, and a read is served by the first store and falls
// back to the second when the first fails or lacks the block. Either store
// can be any backend (a local directory, an S3 bucket), so the two copies
// can live with different providers.
//
// By default a write succeeds only when both stores took it, so a block
// the client was told is stored has two copies. With
// [MirrorOptions.DegradedWrites], a write that reached one store succeeds
// anyway and is counted; [Mirror.Repair] (run by "vaultdrive blocks sync"
// and the server's periodic sync) copies such blocks to the other store
// later.
//
// Blocks are encrypted by the clients and the server never decrypts them,
// so neither store learns more than with a single store.
type Mirror struct {
	stores       [2]Store
	degraded     bool
	writeTimeout time.Duration
	openTimeout  time.Duration
	log          *slog.Logger
	stats        [2]mirrorCounters
	lastWarn     [2]atomic.Int64 // unix nanoseconds of the last warning per store
	suspectUntil [2]atomic.Int64 // unix nanoseconds until which a store that timed out is passed over
}

type mirrorCounters struct {
	writeErrors   atomic.Uint64
	readFallbacks atomic.Uint64
	missing       atomic.Uint64
}

// MirrorOptions configures a [Mirror].
type MirrorOptions struct {
	// DegradedWrites lets Put, Copy and Delete succeed when only one of
	// the two stores took them. Uploads then keep working while a store
	// is down, at the cost of blocks having a single copy until the next
	// sync.
	DegradedWrites bool
	// WriteTimeout bounds each store's part of a Put, Copy or Delete, so
	// a store that hangs (rather than failing) cannot hold uploads
	// forever. 0 means DefaultMirrorWriteTimeout.
	WriteTimeout time.Duration
	// OpenTimeout is how long Open waits for the primary store before it
	// asks the secondary too and serves whichever answers first with the
	// block. 0 means DefaultMirrorOpenTimeout.
	OpenTimeout time.Duration
	// Logger receives warnings for operations that failed on one store,
	// at most one per store every few seconds. Nil discards them.
	Logger *slog.Logger
}

// The default timeouts of a [Mirror]. A block is at most a few MiB.
const (
	DefaultMirrorWriteTimeout = 2 * time.Minute
	DefaultMirrorOpenTimeout  = 5 * time.Second
)

// warnEvery spaces the warnings about one store, which would otherwise
// come once per block while it is down.
const warnEvery = 10 * time.Second

// MirrorStats counts, per store, the operations that failed on it.
type MirrorStats struct {
	// WriteErrors counts Put, Copy and Delete calls that failed on the
	// store.
	WriteErrors uint64
	// ReadFallbacks counts reads that the store could not serve (an
	// error, or a block it lacked while the other store had it), which
	// the other store then served.
	ReadFallbacks uint64
	// Missing counts reads of blocks that this store lacked while the
	// other store had them.
	Missing uint64
}

// NewMirror returns a store that keeps every block in both primary and
// secondary. Reads go to primary first.
func NewMirror(primary, secondary Store, opt MirrorOptions) *Mirror {
	log := opt.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	m := &Mirror{stores: [2]Store{primary, secondary}, degraded: opt.DegradedWrites, log: log,
		writeTimeout: opt.WriteTimeout, openTimeout: opt.OpenTimeout}
	if m.writeTimeout <= 0 {
		m.writeTimeout = DefaultMirrorWriteTimeout
	}
	if m.openTimeout <= 0 {
		m.openTimeout = DefaultMirrorOpenTimeout
	}
	return m
}

// Stores returns the primary and secondary stores.
func (m *Mirror) Stores() (primary, secondary Store) { return m.stores[0], m.stores[1] }

// Stats returns the failure counts of the primary (0) and secondary (1)
// store since the mirror was made.
func (m *Mirror) Stats() [2]MirrorStats {
	var out [2]MirrorStats
	for i := range m.stats {
		out[i] = MirrorStats{
			WriteErrors:   m.stats[i].writeErrors.Load(),
			ReadFallbacks: m.stats[i].readFallbacks.Load(),
			Missing:       m.stats[i].missing.Load(),
		}
	}
	return out
}

var sideName = [2]string{"primary", "secondary"}

// suspectFor is how long a store that timed out is passed over: reads go
// to the other store first and writes skip it (failing in strict mode),
// so a store that hangs costs one timeout per period, not one per request.
const suspectFor = 30 * time.Second

// errSuspect is the error of a write that skipped a store that timed out
// lately.
var errSuspect = errors.New("store skipped: it timed out lately")

func (m *Mirror) suspect(side int) bool {
	return time.Now().UnixNano() < m.suspectUntil[side].Load()
}

func (m *Mirror) markSuspect(side int) {
	m.suspectUntil[side].Store(time.Now().Add(suspectFor).UnixNano())
}

// write runs f on the two stores at once, each with the write timeout,
// and returns their errors. A store that ignores its context (a local
// disk that hangs) is not waited for past the timeout: its call goes on in
// the background, it counts as failed and is passed over for a while.
func (m *Mirror) write(ctx context.Context, f func(ctx context.Context, s Store) error) [2]error {
	var errs [2]error
	done := make(chan struct {
		i   int
		err error
	}, 2)
	running := 0
	for i, s := range m.stores {
		if m.suspect(i) {
			errs[i] = errSuspect
			continue
		}
		running++
		go func() {
			ctx, cancel := context.WithTimeout(ctx, m.writeTimeout)
			defer cancel()
			err := f(ctx, s)
			done <- struct {
				i   int
				err error
			}{i, err}
		}()
	}
	timer := time.NewTimer(m.writeTimeout + time.Second)
	defer timer.Stop()
	finished := [2]bool{}
	for running > 0 {
		select {
		case r := <-done:
			running--
			finished[r.i] = true
			errs[r.i] = r.err
			if errors.Is(r.err, context.DeadlineExceeded) {
				m.markSuspect(r.i)
			}
		case <-timer.C:
			for i := range errs {
				if !finished[i] && errs[i] == nil {
					errs[i] = context.DeadlineExceeded
					m.markSuspect(i)
				}
			}
			return errs
		}
	}
	return errs
}

// warn logs a warning about store side, unless one was logged lately.
func (m *Mirror) warn(side int, msg string, args ...any) {
	now := time.Now().UnixNano()
	last := m.lastWarn[side].Load()
	if now-last < int64(warnEvery) || !m.lastWarn[side].CompareAndSwap(last, now) {
		return
	}
	m.log.Warn(msg, append(args, "store", sideName[side])...)
}

// settle turns the errors of a write on both stores into the result of the
// write, logging and counting a failure on one side.
func (m *Mirror) settle(op, id string, errs [2]error) error {
	failed := 0
	for i, err := range errs {
		if err != nil {
			failed++
			m.stats[i].writeErrors.Add(1)
			m.warn(i, "mirrored block store: write failed on one store", "op", op, "block", id, "err", err)
		}
	}
	switch {
	case failed == 0:
		return nil
	case failed == 1 && m.degraded:
		return nil
	case failed == 1:
		for i, err := range errs {
			if err != nil {
				return fmt.Errorf("mirrored block store: %s on the %s store: %w", op, sideName[i], err)
			}
		}
	}
	// Both failed. "Does not exist" from one store says nothing when the
	// other failed otherwise, so it is only reported when both say so.
	if errors.Is(errs[0], ErrNotExist) && errors.Is(errs[1], ErrNotExist) {
		return ErrNotExist
	}
	return fmt.Errorf("mirrored block store: %s: %w", op, errors.Join(realErrors(errs)...))
}

// realErrors returns the errors that are not ErrNotExist, naming their
// store.
func realErrors(errs [2]error) []error {
	var out []error
	for i, err := range errs {
		if err != nil && !errors.Is(err, ErrNotExist) {
			out = append(out, fmt.Errorf("%s store: %w", sideName[i], err))
		}
	}
	return out
}

// Put writes the block to both stores at once. Both read the data from r:
// when r can read at an offset (bytes.Reader, os.File) both read it in
// place, otherwise it is first read into memory (blocks are at most a few
// MiB).
func (m *Mirror) Put(ctx context.Context, id string, r io.Reader, size int64) error {
	ra, off, ok := readerAt(r, size)
	if !ok {
		src := r
		if size >= 0 {
			src = io.LimitReader(r, size+1)
		}
		data, err := io.ReadAll(src)
		if err != nil {
			return err
		}
		if size >= 0 && int64(len(data)) != size {
			return fmt.Errorf("mirrored block store: read %d bytes, want %d", len(data), size)
		}
		ra, off, size = bytes.NewReader(data), 0, int64(len(data))
	}
	errs := m.write(ctx, func(ctx context.Context, s Store) error {
		return s.Put(ctx, id, io.NewSectionReader(ra, off, size), size)
	})
	return m.settle("put", id, errs)
}

// sizedReaderAt is a reader that knows its length and can read at an
// offset: bytes.Reader, strings.Reader, io.SectionReader.
type sizedReaderAt interface {
	io.ReaderAt
	io.Seeker
	Size() int64
}

// readerAt returns r as an io.ReaderAt and the offset r is at, when r holds
// at least size more bytes.
func readerAt(r io.Reader, size int64) (io.ReaderAt, int64, bool) {
	sr, ok := r.(sizedReaderAt)
	if !ok || size < 0 {
		return nil, 0, false
	}
	off, err := sr.Seek(0, io.SeekCurrent)
	if err != nil || sr.Size()-off < size {
		return nil, 0, false
	}
	return sr, off, true
}

// Open reads the block from the primary store, or from the secondary when
// the primary fails or lacks it. A read that fails part-way through goes
// on from the other store at the same offset.
func (m *Mirror) Open(ctx context.Context, id string) (Object, error) {
	type opened struct {
		side int
		o    Object
		err  error
	}
	// A cancelled caller gets its error at once: a store that answers
	// without looking at ctx could otherwise win the race with ctx.Done.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	results := make(chan opened, 2)
	start := func(i int) {
		go func() {
			o, err := m.stores[i].Open(ctx, id)
			results <- opened{i, o, err}
		}()
	}
	// The primary goes first, unless it timed out lately.
	first := 0
	var errs [2]error
	if m.suspect(0) && !m.suspect(1) {
		first, errs[0] = 1, errSuspect
	}
	start(first)
	started, pending := 1, 1
	timer := time.NewTimer(m.openTimeout)
	defer timer.Stop()
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.err == nil {
				if pending > 0 {
					// The other store is still answering: close what
					// it opens.
					go func() {
						if late := <-results; late.err == nil {
							late.o.Close()
						}
					}()
				}
				if r.side == 1 {
					m.fellBack(0, id, errs[0])
				}
				return &mirrorObject{m: m, ctx: ctx, id: id, side: r.side, cur: r.o, tried: errs[1-r.side] != nil}, nil
			}
			errs[r.side] = r.err
			if started == 1 {
				start(1 - first)
				started, pending = 2, pending+1
			}
		case <-timer.C:
			// The first store is slow: ask the other too, and take
			// whichever has the block first.
			if started == 1 {
				errs[first] = errSlow
				m.markSuspect(first)
				start(1 - first)
				started, pending = 2, pending+1
			}
		case <-ctx.Done():
			// The stores' calls end with ctx; whatever they opened
			// meanwhile is closed.
			go func() {
				for range pending {
					if late := <-results; late.err == nil {
						late.o.Close()
					}
				}
			}()
			return nil, ctx.Err()
		}
	}
	if errors.Is(errs[0], ErrNotExist) && errors.Is(errs[1], ErrNotExist) {
		return nil, ErrNotExist
	}
	// One store lacks the block and the other failed: the block may well
	// exist, so this is an error rather than ErrNotExist.
	return nil, fmt.Errorf("mirrored block store: open: %w", errors.Join(realErrors(errs)...))
}

var errSlow = errors.New("no answer within the open timeout")

// fellBack records that store side could not serve block id.
func (m *Mirror) fellBack(side int, id string, err error) {
	m.stats[side].readFallbacks.Add(1)
	if errors.Is(err, ErrNotExist) {
		m.stats[side].missing.Add(1)
		m.warn(side, "mirrored block store: block missing from one store, served from the other", "block", id)
		return
	}
	m.warn(side, "mirrored block store: read failed on one store, served from the other", "block", id, "err", err)
}

// mirrorObject reads a block from one store and switches to the other,
// once, when a read or seek fails.
type mirrorObject struct {
	m     *Mirror
	ctx   context.Context
	id    string
	side  int
	cur   Object
	pos   int64
	tried bool // the other store was already tried
}

func (o *mirrorObject) Size() int64        { return o.cur.Size() }
func (o *mirrorObject) ModTime() time.Time { return o.cur.ModTime() }
func (o *mirrorObject) Close() error       { return o.cur.Close() }

func (o *mirrorObject) Read(p []byte) (int, error) {
	n, err := o.cur.Read(p)
	o.pos += int64(n)
	if err == nil || errors.Is(err, io.EOF) {
		return n, err
	}
	if !o.switchOver(err) {
		return n, err
	}
	if n > 0 {
		return n, nil
	}
	n, err = o.cur.Read(p)
	o.pos += int64(n)
	return n, err
}

func (o *mirrorObject) Seek(offset int64, whence int) (int64, error) {
	pos, err := o.cur.Seek(offset, whence)
	if err == nil {
		o.pos = pos
		return pos, nil
	}
	if !o.switchOver(err) {
		return pos, err
	}
	pos, err = o.cur.Seek(offset, whence)
	if err == nil {
		o.pos = pos
	}
	return pos, err
}

// switchOver opens the block in the other store at the current offset
// after cause made the current store fail. It reports whether it did: the
// other store must not have been tried yet and must hold a block of the
// same size.
func (o *mirrorObject) switchOver(cause error) bool {
	if o.tried {
		return false
	}
	o.tried = true
	other := 1 - o.side
	next, err := o.m.stores[other].Open(o.ctx, o.id)
	if err != nil {
		return false
	}
	if next.Size() != o.cur.Size() {
		next.Close()
		return false
	}
	if _, err := next.Seek(o.pos, io.SeekStart); err != nil {
		next.Close()
		return false
	}
	o.m.fellBack(o.side, o.id, cause)
	o.cur.Close()
	o.cur, o.side = next, other
	return true
}

// Delete removes the block from both stores.
func (m *Mirror) Delete(ctx context.Context, id string) error {
	errs := m.write(ctx, func(ctx context.Context, s Store) error { return s.Delete(ctx, id) })
	return m.settle("delete", id, errs)
}

// Copy copies the block in both stores. A store that lacks src gets the
// copy from the other store's data.
func (m *Mirror) Copy(ctx context.Context, src, dst string) error {
	errs := m.write(ctx, func(ctx context.Context, s Store) error { return s.Copy(ctx, src, dst) })
	if errors.Is(errs[0], ErrNotExist) && errors.Is(errs[1], ErrNotExist) {
		return ErrNotExist
	}
	for i := range errs {
		if errors.Is(errs[i], ErrNotExist) && errs[1-i] == nil {
			m.stats[i].missing.Add(1)
			m.warn(i, "mirrored block store: block missing from one store, copied from the other", "block", src)
			tctx, cancel := context.WithTimeout(ctx, m.writeTimeout)
			errs[i] = transfer(tctx, m.stores[1-i], m.stores[i], src, dst, nil)
			cancel()
		}
	}
	return m.settle("copy", src, errs)
}

// List lists the blocks of both stores, each once. A block in both is
// given the later of its two modification times, so the garbage collector
// sees how recently either copy was written.
//
// The IDs of the primary store are held in memory while the secondary is
// listed (about 100 bytes per block).
func (m *Mirror) List(ctx context.Context, fn func(id string, modTime time.Time) error) error {
	first := map[string]time.Time{}
	err := m.stores[0].List(ctx, func(id string, mod time.Time) error {
		first[id] = mod
		return nil
	})
	if err != nil {
		return fmt.Errorf("mirrored block store: list the primary store: %w", err)
	}
	err = m.stores[1].List(ctx, func(id string, mod time.Time) error {
		if t, ok := first[id]; ok {
			delete(first, id)
			if t.After(mod) {
				mod = t
			}
		}
		return fn(id, mod)
	})
	if err != nil {
		return err
	}
	for id, mod := range first {
		if err := fn(id, mod); err != nil {
			return err
		}
	}
	return nil
}

// transfer reads block id from src and writes it to dst. When want is not
// nil the data must have that SHA-256, or nothing is written.
func transfer(ctx context.Context, src, dst Store, id, dstID string, want []byte) error {
	o, err := src.Open(ctx, id)
	if err != nil {
		return err
	}
	defer o.Close()
	data, err := io.ReadAll(io.LimitReader(o, maxRepairBlock+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > maxRepairBlock {
		return fmt.Errorf("block %s is larger than %d bytes", id, maxRepairBlock)
	}
	if want != nil {
		if sum := sha256.Sum256(data); !bytes.Equal(sum[:], want) {
			return errCorrupt
		}
	}
	return dst.Put(ctx, dstID, bytes.NewReader(data), int64(len(data)))
}

// maxRepairBlock bounds the memory a repair holds for one block. The server
// takes blocks of at most 8 MiB (internal/server, readBlock); the margin
// covers any future change.
const maxRepairBlock = 16 << 20

var errCorrupt = errors.New("data does not match the block's hash")

// Inventory lists the IDs held by the primary (0) and secondary (1) store.
func (m *Mirror) Inventory(ctx context.Context) ([2]map[string]bool, error) {
	var inv [2]map[string]bool
	for i, s := range m.stores {
		inv[i] = map[string]bool{}
		err := s.List(ctx, func(id string, _ time.Time) error {
			inv[i][id] = true
			return nil
		})
		if err != nil {
			return inv, fmt.Errorf("list the %s store: %w", sideName[i], err)
		}
	}
	return inv, nil
}

// RepairResult is what [Mirror.Repair] found for one block.
type RepairResult int

const (
	// RepairOK: both stores hold the block (verified, with Verify).
	RepairOK RepairResult = iota
	// RepairCopied: one store lacked the block, or held a copy that did
	// not match its hash, and was given the good copy from the other.
	RepairCopied
	// RepairLost: neither store holds a copy that can be used.
	RepairLost
	// RepairConflict: the stores hold different data and no hash says
	// which copy is right; nothing was changed.
	RepairConflict
	// RepairGone: the block disappeared from both stores while it was
	// being repaired (it was deleted meanwhile).
	RepairGone
)

func (r RepairResult) String() string {
	return [...]string{"ok", "copied", "lost", "conflict", "gone"}[r]
}

// RepairOptions tunes [Mirror.Repair].
type RepairOptions struct {
	// Verify reads every copy and checks it against the block's hash,
	// instead of trusting that a stored block is intact.
	Verify bool
	// DryRun finds what needs repairing without writing anything.
	DryRun bool
}

// Repair makes both stores hold a good copy of block id. present says
// which stores held it when [Mirror.Inventory] ran; a store said to lack it
// is asked again. want is the SHA-256
// of the block's data when it is known (nil otherwise): a copy that does
// not match it is never used, and with opt.Verify a store whose copy does
// not match is given the good copy.
func (m *Mirror) Repair(ctx context.Context, id string, present [2]bool, want []byte, opt RepairOptions) (RepairResult, error) {
	// The inventory is a snapshot: a block that arrived since is checked
	// again before it is called missing.
	for i, s := range m.stores {
		if present[i] {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, m.writeTimeout)
		o, err := s.Open(cctx, id)
		switch {
		case err == nil:
			o.Close()
			present[i] = true
		case !errors.Is(err, ErrNotExist):
			cancel()
			return RepairOK, fmt.Errorf("check block %s in the %s store: %w", id, sideName[i], err)
		}
		cancel()
	}
	good := present
	vanished := [2]bool{}
	if opt.Verify {
		var sums [2][]byte
		for i, s := range m.stores {
			if !present[i] {
				continue
			}
			hctx, cancel := context.WithTimeout(ctx, m.writeTimeout)
			sum, err := hashBlock(hctx, s, id)
			cancel()
			if errors.Is(err, ErrNotExist) {
				good[i], vanished[i] = false, true
				continue
			}
			if err != nil {
				return RepairOK, fmt.Errorf("read block %s from the %s store: %w", id, sideName[i], err)
			}
			sums[i] = sum
			if want != nil {
				good[i] = bytes.Equal(sum, want)
			}
		}
		if want == nil && sums[0] != nil && sums[1] != nil && !bytes.Equal(sums[0], sums[1]) {
			return RepairConflict, nil
		}
	}
	if good[0] && good[1] {
		return RepairOK, nil
	}
	if !good[0] && !good[1] {
		if (present[0] || present[1]) && present == vanished {
			return RepairGone, nil
		}
		return RepairLost, nil
	}
	from := 0
	if good[1] {
		from = 1
	}
	if opt.DryRun {
		return RepairCopied, nil
	}
	tctx, cancel := context.WithTimeout(ctx, m.writeTimeout)
	err := transfer(tctx, m.stores[from], m.stores[1-from], id, id, want)
	cancel()
	switch {
	case errors.Is(err, errCorrupt):
		m.log.Warn("mirrored block store: the only copy of a block does not match its hash", "store", sideName[from], "block", id)
		return RepairLost, nil
	case errors.Is(err, ErrNotExist):
		return RepairGone, nil
	case err != nil:
		return RepairOK, fmt.Errorf("copy block %s to the %s store: %w", id, sideName[1-from], err)
	}
	m.log.Info("mirrored block store: block repaired", "to", sideName[1-from], "block", id)
	return RepairCopied, nil
}

func hashBlock(ctx context.Context, s Store, id string) ([]byte, error) {
	o, err := s.Open(ctx, id)
	if err != nil {
		return nil, err
	}
	defer o.Close()
	h := sha256.New()
	if _, err := io.Copy(h, o); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
