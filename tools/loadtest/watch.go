package main

import (
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// watcher samples the CPU time and resident memory of other processes (the
// server, the database) during a run, from /proc, so that a run against
// -url reports what the server used. Linux only; elsewhere it reports
// nothing.
type watcher struct {
	pids   []int
	stop   chan struct{}
	done   sync.WaitGroup
	cpu0   map[int]float64
	cpu1   map[int]float64
	maxRSS map[int]int64
	// io0 and io1 are the processes' disk bytes read and written (/proc/pid/io).
	io0, io1 map[int][2]int64
	t0, t1   time.Time
	// cpus are CPU numbers whose busy time to report (the cores the server
	// and the database are pinned to with taskset).
	cpus         []int
	busy0, busy1 map[int]float64
	// dir is a directory (the server's data) whose growth to report.
	dir          string
	size0, size1 int64
	// db is the server's Postgres database: its size and connections.
	db               *sql.DB
	db0, db1, dbConn int64
}

func (w *watcher) pgSample() {
	var n int64
	if w.db.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()`).Scan(&n) == nil {
		w.dbConn = max(w.dbConn, n-1) // not this watcher's own
	}
}

func (w *watcher) pgSize() int64 {
	var n int64
	w.db.QueryRow(`SELECT pg_database_size(current_database())`).Scan(&n)
	return n
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// cpuBusy reads the busy seconds of each CPU from /proc/stat.
func cpuBusy() map[int]float64 {
	out := map[int]float64{}
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || !strings.HasPrefix(f[0], "cpu") || f[0] == "cpu" {
			continue
		}
		n, err := strconv.Atoi(f[0][3:])
		if err != nil {
			continue
		}
		var busy float64
		for i, v := range f[1:8] {
			if i == 3 || i == 4 { // idle, iowait
				continue
			}
			x, _ := strconv.ParseFloat(v, 64)
			busy += x
		}
		out[n] = busy / clockTicks
	}
	return out
}

// clockTicks is USER_HZ, 100 on every Linux the server runs on.
const clockTicks = 100

func procCPU(pid int) (float64, bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 13 {
		return 0, false
	}
	u, _ := strconv.ParseFloat(f[11], 64)
	k, _ := strconv.ParseFloat(f[12], 64)
	return (u + k) / clockTicks, true
}

// procIO reads the bytes a process made the disk read and write.
func procIO(pid int) [2]int64 {
	var out [2]int64
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "read_bytes:"); ok {
			out[0], _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		}
		if v, ok := strings.CutPrefix(line, "write_bytes:"); ok {
			out[1], _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		}
	}
	return out
}

func procRSS(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			kb, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
			return kb << 10
		}
	}
	return 0
}

func startWatch(spec, cpus, dir string, db *sql.DB) *watcher {
	if spec == "" && cpus == "" && dir == "" && db == nil {
		return nil
	}
	w := &watcher{stop: make(chan struct{}), cpu0: map[int]float64{}, cpu1: map[int]float64{}, maxRSS: map[int]int64{}, io0: map[int][2]int64{}, io1: map[int][2]int64{}, t0: time.Now(), dir: dir, db: db}
	if db != nil {
		w.db0 = w.pgSize()
	}
	if dir != "" {
		w.size0 = dirSize(dir)
	}
	for _, f := range strings.Split(cpus, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			w.cpus = append(w.cpus, n)
		}
	}
	w.busy0 = cpuBusy()
	for _, f := range strings.Split(spec, ",") {
		if pid, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			w.pids = append(w.pids, pid)
			w.cpu0[pid], _ = procCPU(pid)
			w.io0[pid] = procIO(pid)
		}
	}
	w.done.Add(1)
	go func() {
		defer w.done.Done()
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			if w.db != nil {
				w.pgSample()
			}
			for _, pid := range w.pids {
				w.maxRSS[pid] = max(w.maxRSS[pid], procRSS(pid))
				if c, ok := procCPU(pid); ok {
					w.cpu1[pid] = c
					w.io1[pid] = procIO(pid)
				}
			}
			select {
			case <-w.stop:
				return
			case <-t.C:
			}
		}
	}()
	return w
}

func (w *watcher) end() {
	if w == nil {
		return
	}
	close(w.stop)
	w.done.Wait()
	w.t1 = time.Now()
	w.busy1 = cpuBusy()
	if w.dir != "" {
		w.size1 = dirSize(w.dir)
	}
	if w.db != nil {
		w.db1 = w.pgSize()
	}
}

// print writes one line: CPU in percent of one core, and the largest RSS.
func (w *watcher) print(out io.Writer) {
	if w == nil {
		return
	}
	secs := w.t1.Sub(w.t0).Seconds()
	var cpu float64
	var rss, rd, wr int64
	for _, pid := range w.pids {
		cpu += w.cpu1[pid] - w.cpu0[pid]
		rss += w.maxRSS[pid]
		rd += w.io1[pid][0] - w.io0[pid][0]
		wr += w.io1[pid][1] - w.io0[pid][1]
	}
	if len(w.pids) > 0 {
		fmt.Fprintf(out, "watched processes %v: CPU %.0f%% of one core on average, peak RSS %d MiB (summed), disk %.2f MiB/s read, %.2f MiB/s written\n",
			w.pids, 100*cpu/secs, rss>>20, float64(rd)/(1<<20)/secs, float64(wr)/(1<<20)/secs)
	}
	if w.dir != "" {
		fmt.Fprintf(out, "%s grew %.1f MiB during the run\n", w.dir, float64(w.size1-w.size0)/(1<<20))
	}
	if w.db != nil {
		fmt.Fprintf(out, "database grew %.1f MiB during the run; at most %d connections to it\n", float64(w.db1-w.db0)/(1<<20), w.dbConn)
	}
	if len(w.cpus) > 0 {
		var busy float64
		for _, n := range w.cpus {
			busy += w.busy1[n] - w.busy0[n]
		}
		fmt.Fprintf(out, "watched CPUs %v: %.0f%% busy of %d00%%\n", w.cpus, 100*busy/secs, len(w.cpus))
	}
}
