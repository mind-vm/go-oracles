// Command oracle-gaps mutates the production code that oracles own and
// reports every mutant that no law rejects.
//
//	oracle-gaps [flags] [packages]
//
// The packages (./... by default) are searched for oracle test files
// (*_oracle_test.go). Each mutant of owned code runs the owning oracles'
// tests with go test -overlay; only an ORACLE_VIOLATION of an owning oracle
// kills it. The report is written to summary.md and results.json in --out.
//
// Exit codes: 0 the check completed (gaps may be open), 1 gaps are open and
// --fail-on-gaps is set, 2 the check was refused, 3 an internal error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mind-vm/go-oracles/internal/gaps"
)

func main() {
	os.Exit(run())
}

func run() int {
	var cfg gaps.Config
	var only string
	var failOnGaps bool
	flag.StringVar(&cfg.Out, "out", "", "output directory (default .oracle-gaps in the module root)")
	flag.IntVar(&cfg.Jobs, "jobs", 0, "mutants run in parallel (default GOMAXPROCS)")
	flag.DurationVar(&cfg.Timeout, "timeout", 0, "time limit of one mutant's tests (default 60s)")
	flag.StringVar(&only, "only", "", "comma-separated oracle IDs to use (default all)")
	flag.IntVar(&cfg.MaxMutants, "max-mutants", 0, "run at most this many mutants (default all)")
	flag.BoolVar(&cfg.ListOnly, "list", false, "list the mutants without running them")
	flag.BoolVar(&failOnGaps, "fail-on-gaps", false, "exit 1 when gaps are open")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: oracle-gaps [flags] [packages]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if only != "" {
		cfg.Only = strings.Split(only, ",")
	}
	cfg.Patterns = flag.Args()
	cfg.Log = os.Stderr

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rep, err := gaps.Check(ctx, cfg)
	switch {
	case errors.Is(err, gaps.ErrRefused):
		fmt.Fprintf(os.Stderr, "oracle-gaps: refused  %v\n", err)
		return 2
	case err != nil:
		fmt.Fprintf(os.Stderr, "oracle-gaps: error    %v\n", err)
		return 3
	}
	fmt.Fprintf(os.Stderr, "oracle-gaps: done\n")
	if failOnGaps && rep.Gaps > 0 {
		return 1
	}
	return 0
}
