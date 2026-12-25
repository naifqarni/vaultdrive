package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReportSummary(t *testing.T) {
	r := &report{lat: map[string][]time.Duration{}, errs: map[string]int{}, firstErr: map[string]string{}, clients: 2, elapsed: 2 * time.Second}
	for i := 1; i <= 100; i++ {
		r.add("get user", time.Duration(i)*time.Millisecond, nil)
	}
	r.add("upload small file", 5*time.Millisecond, errors.New("422 nope"))
	r.add("upload small file", 7*time.Millisecond, nil)

	s := r.summary()
	if s.Requests != 102 || s.Errors != 1 || len(s.Operations) != 2 {
		t.Fatalf("summary = %+v", s)
	}
	gu := s.Operations[0]
	if gu.Name != "get user" || gu.P50ms != 50 || gu.P99ms != 99 || gu.MaxMs != 100 || gu.PerSec != 50 {
		t.Fatalf("get user = %+v", gu)
	}
	if up := s.Operations[1]; up.Errors != 1 || up.First != "422 nope" {
		t.Fatalf("upload = %+v", up)
	}

	dir := t.TempDir()
	js, md := filepath.Join(dir, "r.json"), filepath.Join(dir, "r.md")
	if err := r.writeFiles(js, md); err != nil {
		t.Fatal(err)
	}
	var back summary
	b, _ := os.ReadFile(js)
	if err := json.Unmarshal(b, &back); err != nil || back.Requests != 102 {
		t.Fatalf("json %s: %v", b, err)
	}
	var buf bytes.Buffer
	s.markdown(&buf)
	m, _ := os.ReadFile(md)
	if string(m) != buf.String() || !strings.Contains(string(m), "| get user | 100 | 50 | 50 ms | 95 ms | 99 ms | 100 ms | 0 |") {
		t.Fatalf("markdown:\n%s", m)
	}
}

func TestServiceLevels(t *testing.T) {
	if _, err := parseSLOs("get user"); err == nil {
		t.Fatal("an SLO without a limit was accepted")
	}
	if _, err := parseSLOs("x=fast"); err == nil {
		t.Fatal("a bad duration was accepted")
	}
	slos, err := parseSLOs("default")
	if err != nil {
		t.Fatal(err)
	}
	r := &report{lat: map[string][]time.Duration{}, errs: map[string]int{}, firstErr: map[string]string{}}
	for i := 1; i <= 100; i++ {
		r.add("poll core events", time.Duration(i)*4*time.Millisecond, nil)   // p95 380 ms: over 300 ms
		r.add("sign in (web apps)", time.Duration(i)*5*time.Millisecond, nil) // p95 475 ms: under 1 s
		r.add("upload 1-50 MiB file", time.Duration(i)*time.Second, nil)      // exempt
		r.add("list folder", time.Duration(i)*time.Millisecond, nil)          // p95 95 ms
	}
	for i := range 5 {
		r.add("calendar week view", time.Duration(i+1)*time.Second, nil) // too few to judge
	}
	bad := r.missedSLOs(slos)
	if len(bad) != 1 || !strings.HasPrefix(bad[0], "poll core events p95 380ms > 300ms") {
		t.Fatalf("missed = %v", bad)
	}
	if bad := r.missedSLOs(nil); len(bad) != 0 {
		t.Fatalf("no SLOs, missed = %v", bad)
	}
}
