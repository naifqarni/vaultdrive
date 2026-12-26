package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// A backup set is a directory of dated snapshots that share one block
// directory, so each new snapshot copies only the blocks uploaded since the
// last one:
//
//	DIR/blocks/                       every block any kept snapshot needs
//	DIR/snapshots/20261211T031500Z/   manifest.json, database/, blocks.jsonl, config.env
//	DIR/LATEST                        the name of the newest snapshot
//
// RunSet adds a snapshot, then keeps the newest Keep snapshots and the newest
// snapshot of each of the KeepWeekly weeks before them, and deletes blocks no
// kept snapshot needs. Schedule calls it at an interval from the server.

// SetConfig describes a backup set.
type SetConfig struct {
	Dir string
	// Keep is how many of the newest snapshots to keep (at least 1; 7 when
	// zero).
	Keep int
	// KeepWeekly also keeps the newest snapshot of each of this many
	// earlier weeks (4 when zero, none when negative).
	KeepWeekly int
	// ConfigFile, when set, is copied into each snapshot.
	ConfigFile string
	Workers    int
	Log        *slog.Logger
}

func (c *SetConfig) keep() (int, int) {
	keep, weekly := c.Keep, c.KeepWeekly
	if keep <= 0 {
		keep = 7
	}
	if weekly == 0 {
		weekly = 4
	} else if weekly < 0 {
		weekly = 0
	}
	return keep, weekly
}

func (c *SetConfig) log() *slog.Logger {
	if c.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Log
}

const snapshotLayout = "20060102T150405Z"

// RunSet adds one snapshot to the set and prunes it. It returns the new
// snapshot's directory and manifest.
func RunSet(ctx context.Context, st *store.Store, blocks blobstore.Store, cfg SetConfig) (string, *Manifest, error) {
	if cfg.Dir == "" {
		return "", nil, errors.New("backup: no backup directory")
	}
	snaps := filepath.Join(cfg.Dir, "snapshots")
	if err := os.MkdirAll(snaps, 0o700); err != nil {
		return "", nil, err
	}
	unlock, err := lockDir(cfg.Dir)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	// A run that was stopped leaves a partial directory behind.
	if old, _ := filepath.Glob(filepath.Join(snaps, ".partial-*")); len(old) > 0 {
		for _, p := range old {
			os.RemoveAll(p)
		}
	}
	name := time.Now().UTC().Format(snapshotLayout)
	if _, err := os.Stat(filepath.Join(snaps, name)); err == nil {
		return "", nil, fmt.Errorf("backup: snapshot %s already exists", name)
	}
	partial := filepath.Join(snaps, ".partial-"+name)
	m, err := Snapshot(ctx, st, blocks, partial, Options{
		BlocksDir: filepath.Join(cfg.Dir, "blocks"), ConfigFile: cfg.ConfigFile, Workers: cfg.Workers, Log: cfg.Log,
	})
	if err != nil {
		os.RemoveAll(partial)
		return "", nil, err
	}
	// The manifest names the block directory relative to the snapshot; the
	// rename keeps the snapshot at the same depth.
	final := filepath.Join(snaps, name)
	if err := os.Rename(partial, final); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "LATEST"), []byte(name+"\n"), 0o600); err != nil {
		return "", nil, err
	}
	if err := pruneSet(cfg); err != nil {
		cfg.log().Error("backup: pruning old snapshots failed", "err", err)
	}
	return final, m, nil
}

// Snapshots lists the finished snapshots of the set in dir, newest first.
func Snapshots(dir string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(dir, "snapshots"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := time.Parse(snapshotLayout, e.Name()); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "snapshots", e.Name(), ManifestName)); err != nil {
			continue
		}
		out = append(out, e.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// Resolve turns a path given to restore or verify into a snapshot directory:
// a snapshot itself, or a backup set, meaning its newest snapshot.
func Resolve(path string) (string, error) {
	if _, err := os.Stat(filepath.Join(path, ManifestName)); err == nil {
		return path, nil
	}
	if _, err := os.Stat(filepath.Join(path, "snapshots")); err == nil {
		snaps, err := Snapshots(path)
		if err != nil {
			return "", err
		}
		if len(snaps) == 0 {
			return "", fmt.Errorf("%s has no finished snapshot", path)
		}
		return filepath.Join(path, "snapshots", snaps[0]), nil
	}
	return "", fmt.Errorf("%s is neither a backup (no %s) nor a backup set (no snapshots/)", path, ManifestName)
}

// Latest returns when the newest readable snapshot of the set in dir was
// taken, or the zero time when there is none.
func Latest(dir string) time.Time {
	snaps, err := Snapshots(dir)
	if err != nil {
		return time.Time{}
	}
	for _, s := range snaps {
		if m, err := ReadManifest(filepath.Join(dir, "snapshots", s)); err == nil {
			return m.Created
		}
	}
	return time.Time{}
}

// pruneSet deletes the snapshots the retention does not keep, then the
// blocks no kept snapshot needs.
//
// A snapshot this version cannot read (an older format, or a damaged
// manifest) is left alone: it is neither counted nor deleted, so the
// others are pruned as usual, and while it is there no block is deleted,
// since the blocks it needs are unknown. Each run warns about it.
func pruneSet(cfg SetConfig) error {
	all, err := Snapshots(cfg.Dir)
	if err != nil {
		return err
	}
	var snaps, unreadable []string
	for _, s := range all {
		if _, err := ReadManifest(filepath.Join(cfg.Dir, "snapshots", s)); err != nil {
			cfg.log().Warn("backup: a snapshot in the set cannot be read, so it is kept and no block is deleted until it is moved out of the set",
				"snapshot", filepath.Join(cfg.Dir, "snapshots", s), "err", err)
			unreadable = append(unreadable, s)
			continue
		}
		snaps = append(snaps, s)
	}
	keep, weekly := cfg.keep()
	kept := keepSnapshots(snaps, keep, weekly)
	for _, s := range snaps {
		if !kept[s] {
			cfg.log().Info("backup: deleting old snapshot", "snapshot", s)
			if err := os.RemoveAll(filepath.Join(cfg.Dir, "snapshots", s)); err != nil {
				return err
			}
		}
	}
	if len(unreadable) > 0 {
		return nil
	}
	need := map[string]bool{}
	for s := range kept {
		if err := referencedBlocks(filepath.Join(cfg.Dir, "snapshots", s), need); err != nil {
			// Without knowing what a kept snapshot needs, no block is safe
			// to delete.
			return fmt.Errorf("read snapshot %s: %w", s, err)
		}
	}
	bdir, err := blobstore.NewDir(filepath.Join(cfg.Dir, "blocks"))
	if err != nil {
		return err
	}
	var drop []string
	err = bdir.List(context.Background(), func(id string, _ time.Time) error {
		if !need[id] {
			drop = append(drop, id)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range drop {
		if err := bdir.Delete(context.Background(), id); err != nil {
			return err
		}
	}
	if len(drop) > 0 {
		cfg.log().Info("backup: deleted blocks no kept snapshot needs", "blocks", len(drop))
	}
	return nil
}

// keepSnapshots picks the snapshots to keep from names sorted newest first:
// the newest keep, then the newest snapshot of each earlier ISO week that
// they do not cover, for weekly weeks.
func keepSnapshots(names []string, keep, weekly int) map[string]bool {
	kept := map[string]bool{}
	covered := map[string]bool{}
	for i, n := range names {
		w := weekOf(n)
		if i < keep {
			kept[n], covered[w] = true, true
			continue
		}
		if weekly == 0 {
			break
		}
		if covered[w] {
			continue
		}
		kept[n], covered[w] = true, true
		weekly--
	}
	return kept
}

func weekOf(name string) string {
	t, err := time.Parse(snapshotLayout, name)
	if err != nil {
		return name
	}
	y, w := t.ISOWeek()
	return strconv.Itoa(y) + "-" + strconv.Itoa(w)
}

// lockDir takes the set's lock file, so two runs (a scheduled one and one
// from the command line, or two nodes sharing the directory) do not prune
// under each other. A lock older than a day is taken to be left by a run
// that died.
func lockDir(dir string) (func(), error) {
	path := filepath.Join(dir, ".lock")
	for range 2 {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, serr := os.Stat(path)
		if serr != nil || time.Since(info.ModTime()) < 24*time.Hour {
			return nil, fmt.Errorf("backup: another backup of %s is running (lock file %s)", dir, path)
		}
		os.Remove(path)
	}
	return nil, fmt.Errorf("backup: cannot take the lock %s", path)
}

// Schedule runs RunSet every interval until ctx ends. The first run is due
// one interval after the newest snapshot in the set, so a restarted server
// does not take an extra one. On Postgres it takes a session advisory lock
// for each run, so only one of several nodes backs up. onDone is called
// after each run with its error, for metrics.
func Schedule(ctx context.Context, st *store.Store, blocks blobstore.Store, cfg SetConfig, interval time.Duration, onDone func(error)) {
	log := cfg.log()
	for {
		wait := time.Until(Latest(cfg.Dir).Add(interval))
		if wait < 0 {
			wait = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		err := runLocked(ctx, st, func() error {
			_, _, err := RunSet(ctx, st, blocks, cfg)
			return err
		})
		if errors.Is(err, errBusy) {
			// Another node holds the lock; look again after the interval.
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}
			continue
		}
		if err != nil {
			log.Error("scheduled backup failed", "err", err, "dir", cfg.Dir)
			if onDone != nil {
				onDone(err)
			}
			// Try again sooner than a full interval after a failure.
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(interval, time.Hour)):
			}
			continue
		}
		if onDone != nil {
			onDone(nil)
		}
	}
}

var errBusy = errors.New("backup: another node is backing up")

// runLocked runs fn holding a Postgres session advisory lock, or directly on
// SQLite.
func runLocked(ctx context.Context, st *store.Store, fn func() error) error {
	if st.Dialect != "postgres" {
		return fn()
	}
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var got bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended('vaultdrive-backup', 0))`).Scan(&got); err != nil {
		return err
	}
	if !got {
		return errBusy
	}
	defer conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(hashtextextended('vaultdrive-backup', 0))`)
	return fn()
}
