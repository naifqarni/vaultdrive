package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

// opSummary is one operation's line of the report, in milliseconds so the
// JSON is easy to compare between runs.
type opSummary struct {
	Name   string  `json:"name"`
	Count  int     `json:"count"`
	PerSec float64 `json:"req_per_s"`
	P50ms  float64 `json:"p50_ms"`
	P95ms  float64 `json:"p95_ms"`
	P99ms  float64 `json:"p99_ms"`
	MaxMs  float64 `json:"max_ms"`
	Errors int     `json:"errors"`
	First  string  `json:"first_error,omitempty"`
}

// summary is the whole report as -json writes it.
type summary struct {
	Clients    int         `json:"clients"`
	SetupMs    float64     `json:"setup_ms"`
	DurationMs float64     `json:"duration_ms"`
	Requests   int         `json:"requests"`
	PerSec     float64     `json:"req_per_s"`
	Errors     int         `json:"errors"`
	Operations []opSummary `json:"operations"`
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (r *report) summary() summary {
	s := summary{Clients: r.clients, SetupMs: ms(r.setup), DurationMs: ms(r.elapsed), Errors: r.errors()}
	names := make([]string, 0, len(r.lat))
	for name := range r.lat {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		ds := r.lat[name]
		if len(ds) == 0 {
			continue
		}
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		s.Requests += len(ds)
		var perSec float64
		if r.elapsed > 0 {
			perSec = float64(len(ds)) / r.elapsed.Seconds()
		}
		s.Operations = append(s.Operations, opSummary{
			Name: name, Count: len(ds), PerSec: perSec,
			P50ms: ms(pct(ds, .5)), P95ms: ms(pct(ds, .95)), P99ms: ms(pct(ds, .99)), MaxMs: ms(ds[len(ds)-1]),
			Errors: r.errs[name], First: r.firstErr[name],
		})
	}
	if r.elapsed > 0 {
		s.PerSec = float64(s.Requests) / r.elapsed.Seconds()
	}
	return s
}

// markdown writes the report as the table docs/performance.md uses.
func (s summary) markdown(w io.Writer) {
	fmt.Fprintf(w, "%d clients, %.0f s: %d requests, %.0f req/s, %d errors\n\n", s.Clients, s.DurationMs/1000, s.Requests, s.PerSec, s.Errors)
	fmt.Fprintln(w, "| Operation | requests | req/s | p50 | p95 | p99 | max | errors |")
	fmt.Fprintln(w, "|---|---:|---:|---:|---:|---:|---:|---:|")
	for _, o := range s.Operations {
		fmt.Fprintf(w, "| %s | %d | %.0f | %.0f ms | %.0f ms | %.0f ms | %.0f ms | %d |\n",
			o.Name, o.Count, o.PerSec, o.P50ms, o.P95ms, o.P99ms, o.MaxMs, o.Errors)
	}
	for _, o := range s.Operations {
		if o.First != "" {
			fmt.Fprintf(w, "\nFirst error in %s: `%s`\n", o.Name, o.First)
		}
	}
	fmt.Fprintln(w)
}

// writeFiles writes the -json and -markdown outputs, when asked for.
func (r *report) writeFiles(jsonPath, mdPath string) error {
	s := r.summary()
	if jsonPath != "" {
		b, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(jsonPath, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	if mdPath != "" {
		f, err := os.OpenFile(mdPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		s.markdown(f)
		if err := f.Close(); err != nil {
			return err
		}
	}
	return nil
}
