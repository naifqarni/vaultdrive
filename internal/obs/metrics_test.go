package obs

import (
	"context"
	"strings"
	"sync"
	"testing"
)

func TestExposition(t *testing.T) {
	r := NewRegistry()
	c := r.NewCounterVec("test_requests_total", "Requests.", "route", "status")
	c.With("GET /a", "2xx").Inc()
	c.With("GET /a", "2xx").Add(2)
	c.With(`GET /"b"`, "5xx").Inc()
	h := r.NewHistogramVec("test_duration_seconds", "Durations.", []float64{0.1, 1}, "route")
	h.With("GET /a").Observe(0.05)
	h.With("GET /a").Observe(0.5)
	h.With("GET /a").Observe(5)
	g := r.NewGauge("test_in_flight", "In flight.")
	g.Add(3)
	g.Add(-1)

	var b strings.Builder
	r.Write(&b)
	out := b.String()
	for _, want := range []string{
		"# TYPE test_requests_total counter\n",
		`test_requests_total{route="GET /a",status="2xx"} 3` + "\n",
		`test_requests_total{route="GET /\"b\"",status="5xx"} 1` + "\n",
		"# TYPE test_duration_seconds histogram\n",
		`test_duration_seconds_bucket{route="GET /a",le="0.1"} 1` + "\n",
		`test_duration_seconds_bucket{route="GET /a",le="1"} 2` + "\n",
		`test_duration_seconds_bucket{route="GET /a",le="+Inf"} 3` + "\n",
		`test_duration_seconds_sum{route="GET /a"} 5.55` + "\n",
		`test_duration_seconds_count{route="GET /a"} 3` + "\n",
		"test_in_flight 2\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// Families are sorted by name.
	if strings.Index(out, "test_duration") > strings.Index(out, "test_in_flight") {
		t.Error("families not sorted")
	}
}

func TestDuplicateName(t *testing.T) {
	r := NewRegistry()
	r.NewCounterVec("x", "")
	defer func() {
		if recover() == nil {
			t.Error("registering a name twice did not panic")
		}
	}()
	r.NewCounterVec("x", "")
}

func TestConcurrent(t *testing.T) {
	r := NewRegistry()
	c := r.NewCounterVec("c", "", "k")
	h := r.NewHistogramVec("h", "", DefaultLatencyBuckets, "k")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 1000 {
				k := string(rune('a' + (i+j)%3))
				c.With(k).Inc()
				h.With(k).Observe(float64(j) / 1000)
			}
		}()
	}
	wg.Wait()
	var total uint64
	for _, k := range []string{"a", "b", "c"} {
		total += c.With(k).Value()
	}
	if total != 8000 {
		t.Errorf("total %d, want 8000", total)
	}
}

func TestRequestID(t *testing.T) {
	id := NewRequestID()
	if len(id) != 32 || !ValidRequestID(id) {
		t.Fatalf("bad id %q", id)
	}
	for _, bad := range []string{"", strings.Repeat("a", 65), "a b", "a\nb", `a"b`} {
		if ValidRequestID(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	ctx := WithRequestID(context.Background(), "abc")
	if RequestID(ctx) != "abc" || RequestID(context.Background()) != "" {
		t.Error("context round trip")
	}
}

func TestCounterFuncAndInfo(t *testing.T) {
	r := NewRegistry()
	n := 0.0
	r.NewCounterFunc("test_gc_total", "GCs.", func() float64 { n++; return n })
	r.NewInfo("test_build_info", "Build.", "version", `v1 "x"`, "go", "go1.26")
	var b strings.Builder
	r.Write(&b)
	out := b.String()
	for _, want := range []string{
		"# TYPE test_gc_total counter\ntest_gc_total 1\n",
		"# TYPE test_build_info gauge\n" + `test_build_info{version="v1 \"x\"",go="go1.26"} 1` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("odd label pairs did not panic")
		}
	}()
	r.NewInfo("test_bad_info", "Bad.", "version") //nolint:staticcheck // odd pairs on purpose
}
