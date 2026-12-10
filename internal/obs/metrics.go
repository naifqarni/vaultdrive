// Package obs holds the server's observability primitives: Prometheus
// metrics without a client library, and request IDs.
//
// The metrics are a small, dependency-free subset of the Prometheus data
// model: counters, gauges and histograms with a fixed set of label names,
// exposed in the text exposition format (version 0.0.4) that every
// Prometheus-compatible scraper reads.
package obs

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Registry holds metric families and writes them out.
type Registry struct {
	mu       sync.Mutex
	families []family
	names    map[string]bool
}

type family interface {
	name() string
	write(w io.Writer)
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{names: map[string]bool{}} }

func (r *Registry) add(f family) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.names[f.name()] {
		panic("obs: metric registered twice: " + f.name())
	}
	r.names[f.name()] = true
	r.families = append(r.families, f)
}

// Write writes every family in the text exposition format, sorted by name.
func (r *Registry) Write(w io.Writer) {
	r.mu.Lock()
	fs := append([]family(nil), r.families...)
	r.mu.Unlock()
	sort.Slice(fs, func(i, j int) bool { return fs[i].name() < fs[j].name() })
	for _, f := range fs {
		f.write(w)
	}
}

// Handler serves the registry for a scraper.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		r.Write(w)
	})
}

// series is the shared part of the vector types: label names and the
// children keyed by their joined label values.
type series[T any] struct {
	fname, help, kind string
	labels            []string
	mu                sync.RWMutex
	children          map[string]*T
	values            map[string][]string
	newChild          func() *T
}

func (s *series[T]) name() string { return s.fname }

func (s *series[T]) with(values ...string) *T {
	if len(values) != len(s.labels) {
		panic(fmt.Sprintf("obs: %s takes %d labels, got %d", s.fname, len(s.labels), len(values)))
	}
	key := strings.Join(values, "\xff")
	s.mu.RLock()
	c := s.children[key]
	s.mu.RUnlock()
	if c != nil {
		return c
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c = s.children[key]; c == nil {
		c = s.newChild()
		s.children[key] = c
		s.values[key] = append([]string(nil), values...)
	}
	return c
}

// each calls f for each child in a stable order.
func (s *series[T]) each(f func(labels string, c *T)) {
	s.mu.RLock()
	keys := make([]string, 0, len(s.children))
	for k := range s.children {
		keys = append(keys, k)
	}
	s.mu.RUnlock()
	sort.Strings(keys)
	for _, k := range keys {
		s.mu.RLock()
		c, vals := s.children[k], s.values[k]
		s.mu.RUnlock()
		f(labelString(s.labels, vals), c)
	}
}

func (s *series[T]) header(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", s.fname, escapeHelp(s.help), s.fname, s.kind)
}

func newSeries[T any](name, help, kind string, labels []string, mk func() *T) *series[T] {
	return &series[T]{fname: name, help: help, kind: kind, labels: labels,
		children: map[string]*T{}, values: map[string][]string{}, newChild: mk}
}

// Counter is a value that only goes up.
type Counter struct{ v atomic.Uint64 }

// Inc adds one.
func (c *Counter) Inc() { c.v.Add(1) }

// Add adds n.
func (c *Counter) Add(n uint64) { c.v.Add(n) }

// Value returns the current count.
func (c *Counter) Value() uint64 { return c.v.Load() }

// CounterVec is a counter family with labels.
type CounterVec struct{ *series[Counter] }

// NewCounterVec registers a counter family.
func (r *Registry) NewCounterVec(name, help string, labels ...string) *CounterVec {
	v := &CounterVec{newSeries(name, help, "counter", labels, func() *Counter { return &Counter{} })}
	r.add(v)
	return v
}

// With returns the counter for the given label values.
func (v *CounterVec) With(values ...string) *Counter { return v.with(values...) }

func (v *CounterVec) write(w io.Writer) {
	v.header(w)
	v.each(func(l string, c *Counter) { fmt.Fprintf(w, "%s%s %d\n", v.fname, l, c.Value()) })
}

// Gauge is a value that goes up and down.
type Gauge struct{ v atomic.Int64 }

// Add adds n, which may be negative.
func (g *Gauge) Add(n int64) { g.v.Add(n) }

// Set sets the value.
func (g *Gauge) Set(n int64) { g.v.Store(n) }

// Value returns the current value.
func (g *Gauge) Value() int64 { return g.v.Load() }

// GaugeFunc reads its value when scraped.
type GaugeFunc struct {
	fname, help string
	f           func() float64
}

func (g *GaugeFunc) name() string { return g.fname }
func (g *GaugeFunc) write(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %s\n", g.fname, escapeHelp(g.help), g.fname, g.fname, formatFloat(g.f()))
}

// NewGaugeFunc registers a gauge whose value f returns at scrape time.
func (r *Registry) NewGaugeFunc(name, help string, f func() float64) {
	r.add(&GaugeFunc{fname: name, help: help, f: f})
}

// NewGauge registers a gauge without labels.
func (r *Registry) NewGauge(name, help string) *Gauge {
	g := &Gauge{}
	r.NewGaugeFunc(name, help, func() float64 { return float64(g.Value()) })
	return g
}

// Histogram counts observations into cumulative buckets.
type Histogram struct {
	bounds []float64
	counts []atomic.Uint64 // one per bound, plus +Inf
	sum    atomic.Uint64   // float64 bits
	count  atomic.Uint64
}

// Observe records one value.
func (h *Histogram) Observe(v float64) {
	i := sort.SearchFloat64s(h.bounds, v)
	h.counts[i].Add(1)
	h.count.Add(1)
	for {
		old := h.sum.Load()
		if h.sum.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+v)) {
			return
		}
	}
}

// Count returns the number of observations.
func (h *Histogram) Count() uint64 { return h.count.Load() }

// HistogramVec is a histogram family with labels.
type HistogramVec struct{ *series[Histogram] }

// DefaultLatencyBuckets suit request durations in seconds, from 1 ms to 10 s.
var DefaultLatencyBuckets = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// NewHistogramVec registers a histogram family with the given upper bounds.
func (r *Registry) NewHistogramVec(name, help string, bounds []float64, labels ...string) *HistogramVec {
	b := append([]float64(nil), bounds...)
	sort.Float64s(b)
	v := &HistogramVec{newSeries(name, help, "histogram", labels, func() *Histogram {
		return &Histogram{bounds: b, counts: make([]atomic.Uint64, len(b)+1)}
	})}
	r.add(v)
	return v
}

// With returns the histogram for the given label values.
func (v *HistogramVec) With(values ...string) *Histogram { return v.with(values...) }

func (v *HistogramVec) write(w io.Writer) {
	v.header(w)
	v.each(func(l string, h *Histogram) {
		var cum uint64
		for i, b := range h.bounds {
			cum += h.counts[i].Load()
			fmt.Fprintf(w, "%s_bucket%s %d\n", v.fname, withLE(l, formatFloat(b)), cum)
		}
		cum += h.counts[len(h.bounds)].Load()
		fmt.Fprintf(w, "%s_bucket%s %d\n", v.fname, withLE(l, "+Inf"), cum)
		fmt.Fprintf(w, "%s_sum%s %s\n", v.fname, l, formatFloat(math.Float64frombits(h.sum.Load())))
		fmt.Fprintf(w, "%s_count%s %d\n", v.fname, l, cum)
	})
}

func withLE(labels, le string) string {
	if labels == "" {
		return `{le="` + le + `"}`
	}
	return labels[:len(labels)-1] + `,le="` + le + `"}`
}

func labelString(names, values []string) string {
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, n := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(n)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(values[i]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
var helpEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`)

func escapeLabel(s string) string { return labelEscaper.Replace(s) }
func escapeHelp(s string) string  { return helpEscaper.Replace(s) }

func formatFloat(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "+Inf"
	case math.IsInf(f, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// CounterFunc reads a monotonically increasing value when scraped, such as a
// total kept elsewhere (the Go runtime's GC count).
type CounterFunc struct {
	fname, help string
	f           func() float64
}

func (c *CounterFunc) name() string { return c.fname }
func (c *CounterFunc) write(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n%s %s\n", c.fname, escapeHelp(c.help), c.fname, c.fname, formatFloat(c.f()))
}

// NewCounterFunc registers a counter whose value f returns at scrape time.
func (r *Registry) NewCounterFunc(name, help string, f func() float64) {
	r.add(&CounterFunc{fname: name, help: help, f: f})
}

// info is a gauge fixed at 1 whose labels carry the information.
type info struct {
	fname, help string
	labels      string
}

func (i *info) name() string { return i.fname }
func (i *info) write(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s%s 1\n", i.fname, escapeHelp(i.help), i.fname, i.fname, i.labels)
}

// NewInfo registers a gauge of value 1 with constant labels, given as name,
// value pairs: the usual shape of a build_info metric.
func (r *Registry) NewInfo(name, help string, pairs ...string) {
	if len(pairs)%2 != 0 {
		panic("obs: NewInfo takes name, value pairs")
	}
	var names, values []string
	for i := 0; i < len(pairs); i += 2 {
		names = append(names, pairs[i])
		values = append(values, pairs[i+1])
	}
	r.add(&info{fname: name, help: help, labels: labelString(names, values)})
}
