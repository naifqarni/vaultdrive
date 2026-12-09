// Command covercheck reads a Go coverage profile (go test -coverprofile, best
// with -coverpkg=./... so that the server's tests count towards the store),
// prints statement coverage per package and fails when the total falls below
// -min. CI uses it as a floor that only ever moves up; see docs/quality.md.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
)

func main() {
	profile := flag.String("profile", "cover.out", "coverage profile")
	minTotal := flag.Float64("min", 0, "fail when total statement coverage is below this percentage")
	module := flag.String("module", "github.com/naifqarni/vaultdrive/", "prefix trimmed from package paths")
	flag.Parse()

	f, err := os.Open(*profile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer f.Close()

	// A block appears once per test binary that ran it; it counts as covered
	// if any binary hit it.
	type block struct {
		pkg   string
		stmts int
		hit   bool
	}
	blocks := map[string]*block{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "mode:") || line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		file, _, _ := strings.Cut(fields[0], ":")
		stmts, _ := strconv.Atoi(fields[1])
		count, _ := strconv.Atoi(fields[2])
		b := blocks[fields[0]]
		if b == nil {
			b = &block{pkg: strings.TrimPrefix(path.Dir(file), *module), stmts: stmts}
			blocks[fields[0]] = b
		}
		b.hit = b.hit || count > 0
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	total, covered := map[string]int{}, map[string]int{}
	var all, allCovered int
	for _, b := range blocks {
		total[b.pkg] += b.stmts
		all += b.stmts
		if b.hit {
			covered[b.pkg] += b.stmts
			allCovered += b.stmts
		}
	}
	pkgs := make([]string, 0, len(total))
	for p := range total {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	pct := func(c, t int) float64 {
		if t == 0 {
			return 100
		}
		return 100 * float64(c) / float64(t)
	}
	fmt.Println("| Package | Statements | Covered |")
	fmt.Println("|---|---:|---:|")
	for _, p := range pkgs {
		fmt.Printf("| %s | %d | %.1f%% |\n", p, total[p], pct(covered[p], total[p]))
	}
	got := pct(allCovered, all)
	fmt.Printf("| **total** | %d | **%.1f%%** |\n", all, got)
	if got < *minTotal {
		fmt.Fprintf(os.Stderr, "total statement coverage %.1f%% is below the floor of %.1f%%\n", got, *minTotal)
		os.Exit(1)
	}
}
