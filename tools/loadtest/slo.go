package main

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
)

// An slo is a service level for the operations whose names match pattern
// (path.Match syntax): their p95 must stay at or under p95.
type slo struct {
	pattern string
	p95     time.Duration
}

// defaultSLOs are the service levels of docs/performance.md, "Service
// levels": metadata calls p95 under 300 ms; a whole web sign-in (eleven
// requests, two SRP exchanges' worth of server CPU) under 1 s; a 4 MiB
// block and the Docs relay as stated. Parts of multi-request operations
// (share cycle, file transfers) are judged by their requests' own lines.
const defaultSLOs = "sign in*=1s,upload block=1s,download block=1s,upload 1-50 MiB file=-,download 1-50 MiB file=-," +
	"upload 4 MiB file=-,download 4 MiB file=-,file cycle=-,share cycle=-,search index walk=-,docs ack=250ms,docs deliver=250ms," +
	"docs connect=1s,office *=250ms,*=300ms"

// parseSLOs reads "pattern=duration,..."; a duration of "-" exempts the
// operations. The first pattern that matches an operation applies.
func parseSLOs(spec string) ([]slo, error) {
	if spec == "default" {
		spec = defaultSLOs
	}
	var out []slo
	for _, f := range strings.Split(spec, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		pat, lim, ok := strings.Cut(f, "=")
		if !ok {
			return nil, fmt.Errorf("slo %q: want pattern=p95", f)
		}
		if _, err := path.Match(pat, ""); err != nil {
			return nil, fmt.Errorf("slo %q: %v", f, err)
		}
		s := slo{pattern: pat, p95: -1}
		if lim != "-" {
			d, err := time.ParseDuration(lim)
			if err != nil || d <= 0 {
				return nil, fmt.Errorf("slo %q: bad duration", f)
			}
			s.p95 = d
		}
		out = append(out, s)
	}
	return out, nil
}

// minSLOSamples is the fewest timings an operation needs before its p95
// is judged: below that the p95 is one slow outlier.
const minSLOSamples = 20

// missedSLOs lists the operations whose p95 is over their service level.
func (r *report) missedSLOs(slos []slo) []string {
	var bad []string
	for name, ds := range r.lat {
		if len(ds) < minSLOSamples {
			continue
		}
		for _, s := range slos {
			if ok, _ := path.Match(s.pattern, name); !ok {
				continue
			}
			if s.p95 >= 0 {
				sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
				if p := pct(ds, .95); p > s.p95 {
					bad = append(bad, fmt.Sprintf("%s p95 %v > %v", name, p.Round(time.Millisecond), s.p95))
				}
			}
			break
		}
	}
	sort.Strings(bad)
	return bad
}
