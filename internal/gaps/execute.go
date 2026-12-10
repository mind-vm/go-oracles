package gaps

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// testRun is the outcome of one go test invocation.
type testRun struct {
	Passed      bool
	BuildFailed bool
	TimedOut    bool
	OracleError bool            // an oracle error (driver panic, timeout, non-data) or a crash of the test binary
	Markers     []marker        // ORACLE_VIOLATION markers
	FailedTests map[string]bool // top-level tests that failed, by testKey
	Output      string          // the test output, for the logs
}

type marker struct {
	ID         string `json:"id"`
	Checkpoint string `json:"checkpoint"`
}

var (
	markerPattern      = regexp.MustCompile(`ORACLE_VIOLATION (\{[^}]*\})`)
	oracleErrorPattern = regexp.MustCompile(`oracle "[^"]*" error: |^panic: |^fatal error: `)
)

type goTest struct {
	dir      string   // module root
	pkgs     []string // test packages
	run      string   // -run pattern
	overlay  string   // -overlay file, or ""
	cover    string   // -coverprofile file, or ""
	coverPkg []string // -coverpkg packages
	timeout  time.Duration
}

func (g goTest) exec(ctx context.Context) (*testRun, error) {
	// The oracleprobe tag turns on reach: a baseline whose constructed
	// histories miss their states fails.
	args := []string{"test", "-count=1", "-json", "-tags", "oracleprobe", "-run", g.run, "-timeout", g.timeout.String()}
	if g.overlay != "" {
		args = append(args, "-overlay", g.overlay)
	}
	if g.cover != "" {
		args = append(args, "-coverprofile", g.cover, "-coverpkg", strings.Join(g.coverPkg, ","))
	}
	args = append(args, g.pkgs...)

	// The test binary stops itself at -timeout; the context also covers the
	// build and a binary that hangs in its exit.
	ctx, cancel := context.WithTimeout(ctx, g.timeout+2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = g.dir
	// A kill needs the violation, not the minimal history: rapid reports
	// the first failure without shrinking it.
	cmd.Env = append(os.Environ(), "ORACLE_GAPS=1", "RAPID_NOFAILFILE=true", "RAPID_SHRINKTIME=1ms")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()

	r := &testRun{FailedTests: map[string]bool{}}
	var exit *exec.ExitError
	switch {
	case err == nil:
		r.Passed = true
	case errors.As(err, &exit):
	case ctx.Err() != nil:
		r.TimedOut = true
	default:
		return nil, fmt.Errorf("go test: %w", err)
	}

	var out strings.Builder
	sc := bufio.NewScanner(&stdout)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var ev struct {
			Action, Package, Test, Output string
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			out.WriteString(sc.Text() + "\n")
			continue
		}
		switch ev.Action {
		case "build-fail":
			r.BuildFailed = true
		case "build-output":
			out.WriteString(ev.Output)
		case "fail":
			if ev.Test != "" && !strings.Contains(ev.Test, "/") {
				r.FailedTests[testKey(ev.Package, ev.Test)] = true
			}
		case "output":
			out.WriteString(ev.Output)
			for _, m := range markerPattern.FindAllStringSubmatch(ev.Output, -1) {
				var mk marker
				if json.Unmarshal([]byte(m[1]), &mk) == nil {
					r.Markers = append(r.Markers, mk)
				}
			}
			if oracleErrorPattern.MatchString(ev.Output) {
				r.OracleError = true
			}
			if strings.Contains(ev.Output, "panic: test timed out") {
				r.TimedOut = true
			}
			if strings.Contains(ev.Output, "[setup failed]") || strings.Contains(ev.Output, "[build failed]") {
				r.BuildFailed = true
			}
		}
	}
	out.WriteString(stderr.String())
	if strings.Contains(stderr.String(), "[setup failed]") || strings.Contains(stderr.String(), "build failed") {
		r.BuildFailed = true
	}
	r.Output = out.String()
	return r, nil
}

// runPattern matches exactly the given top-level tests.
func runPattern(tests []string) string {
	quoted := make([]string, len(tests))
	for i, t := range tests {
		quoted[i] = regexp.QuoteMeta(t)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

// coverage holds, per file (import path + "/" + name), the covered blocks.
type coverage map[string][]coverBlock

type coverBlock struct {
	startLine, startCol, endLine, endCol int
	count                                int
}

func readCoverage(path string) (coverage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cov := coverage{}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		// file.go:12.34,15.2 3 1
		colon := strings.LastIndex(line, ":")
		if colon < 0 {
			continue
		}
		file, rest := line[:colon], line[colon+1:]
		var b coverBlock
		var stmts int
		if _, err := fmt.Sscanf(rest, "%d.%d,%d.%d %d %d", &b.startLine, &b.startCol, &b.endLine, &b.endCol, &stmts, &b.count); err != nil {
			continue
		}
		cov[file] = append(cov[file], b)
	}
	return cov, nil
}

// reached reports whether a position was executed: false only when the
// position lies in blocks that all ran zero times. A position in no block
// (such as a signature) counts as reached, so it is tested.
func (c coverage) reached(file string, line, col int) bool {
	in, ran := false, false
	for _, b := range c[file] {
		after := line > b.startLine || (line == b.startLine && col >= b.startCol)
		before := line < b.endLine || (line == b.endLine && col < b.endCol)
		if after && before {
			in = true
			if b.count > 0 {
				ran = true
			}
		}
	}
	return !in || ran
}

func testKey(pkg, test string) string { return pkg + " " + test }

func itoa(i int) string { return strconv.Itoa(i) }
