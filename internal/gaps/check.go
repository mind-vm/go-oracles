package gaps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Kind classifies a mutant.
type Kind string

const (
	// Killed: an oracle that owns the code reported a law violation.
	Killed Kind = "killed"
	// NotReached: no history of an owning oracle executes the code (gap).
	NotReached Kind = "not-reached"
	// Survived: the code ran and every owning law accepted the mutant (gap).
	Survived Kind = "survived"
	// Crashed: the tests failed with an oracle error, such as a driver
	// panic, and no law rejected the mutant (gap).
	Crashed Kind = "crashed"
	// Unregistered: the tests failed without a violation marker of an
	// owning oracle (gap).
	Unregistered Kind = "unregistered-kill"
	// Timeout: the tests did not finish in time (gap).
	Timeout Kind = "timeout"
	// Invalid: the mutant does not compile; it is not a gap.
	Invalid Kind = "invalid"
	// Blocked: every owning oracle fails or is nondeterministic at
	// baseline, so nothing judges the mutant.
	Blocked Kind = "blocked"
)

// IsGap reports whether a mutant of this kind is a gap that must be closed.
func (k Kind) IsGap() bool {
	switch k {
	case NotReached, Survived, Crashed, Unregistered, Timeout:
		return true
	}
	return false
}

var hints = map[Kind]string{
	NotReached:   "No history reaches this code: add a constructed history that enters it, or remove the code.",
	Survived:     "The code runs but no law tells the mutant apart: add an observation at the checkpoint that shows the difference, a history that exposes it, or a law that owes it. If no contract can tell, the code is dead: remove it.",
	Crashed:      "The mutant makes the driver fail instead of breaking a law: state the behavior as a law, so the change is rejected as a violation.",
	Unregistered: "The tests failed, but not through a law of an owning oracle: let an owning oracle observe the difference.",
	Timeout:      "The mutant hangs the tests: bound the work, or add a law that owes progress.",
}

// Config configures a gap check.
type Config struct {
	Dir        string        // a directory in the module
	Patterns   []string      // packages whose oracle tests are used; "./..." by default
	Out        string        // output directory; ".oracle-gaps" in the module root by default
	Jobs       int           // parallel mutant runs; GOMAXPROCS by default
	Timeout    time.Duration // per mutant run; 60s by default
	Only       []string      // oracle IDs to use; all by default
	MaxMutants int           // 0 for all
	ListOnly   bool          // list the mutants, run nothing
	Log        io.Writer
}

// OracleInfo describes one discovered oracle.
type OracleInfo struct {
	ID       string   `json:"id"`
	Test     string   `json:"test"`
	Package  string   `json:"package"`
	File     string   `json:"file"`
	Owns     []string `json:"owns"`
	Baseline string   `json:"baseline"` // pass | failing | nondeterministic
}

// Result is one mutant and its classification.
type Result struct {
	*Mutant
	Kind     Kind     `json:"kind"`
	KilledBy []string `json:"killed_by,omitempty"`
	Hint     string   `json:"hint,omitempty"`
	Log      string   `json:"log,omitempty"`
}

// Report is the outcome of a gap check.
type Report struct {
	Module   string        `json:"module"`
	Oracles  []OracleInfo  `json:"oracles"`
	Unowned  []string      `json:"unowned"`
	Counts   map[Kind]int  `json:"counts"`
	Gaps     int           `json:"gaps"`
	Mutants  []*Result     `json:"mutants"`
	Duration time.Duration `json:"duration_ns"`
	Out      string        `json:"-"`
	Notes    []string      `json:"notes,omitempty"`
}

// ErrRefused is returned when the check cannot run as asked.
var ErrRefused = errors.New("refused")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

func (c *Config) logf(kind, format string, args ...any) {
	if c.Log != nil {
		fmt.Fprintf(c.Log, "oracle-gaps: %-8s %s\n", kind, fmt.Sprintf(format, args...))
	}
}

// Check runs the gap check.
func Check(ctx context.Context, cfg Config) (*Report, error) {
	start := time.Now()
	if cfg.Dir == "" {
		cfg.Dir = "."
	}
	if len(cfg.Patterns) == 0 {
		cfg.Patterns = []string{"./..."}
	}
	if cfg.Jobs <= 0 {
		cfg.Jobs = runtime.GOMAXPROCS(0)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}

	root, module, err := moduleRoot(cfg.Dir)
	if err != nil {
		return nil, refuse("%v", err)
	}
	if cfg.Out == "" {
		cfg.Out = filepath.Join(root, ".oracle-gaps")
	}
	if cfg.Out, err = filepath.Abs(cfg.Out); err != nil {
		return nil, err
	}
	rep := &Report{Module: module, Counts: map[Kind]int{}, Out: cfg.Out}

	// Discovery.
	all, err := listPackages(root, []string{"./..."})
	if err != nil {
		return nil, refuse("%v", err)
	}
	byPath := map[string]*Package{}
	for _, p := range all {
		byPath[p.ImportPath] = p
	}
	scoped, err := listPackages(cfg.Dir, cfg.Patterns)
	if err != nil {
		return nil, refuse("%v", err)
	}
	oracles, errs := discover(scoped)
	if len(errs) > 0 {
		return nil, refuse("%v", errors.Join(errs...))
	}
	if len(cfg.Only) > 0 {
		oracles = slices.DeleteFunc(oracles, func(o *Oracle) bool { return !slices.Contains(cfg.Only, o.ID) })
	}
	if len(oracles) == 0 && cfg.ListOnly {
		// A module without oracles yet: the list is the map of unowned code.
		for _, p := range scoped {
			if len(p.GoFiles) > 0 {
				rep.Unowned = append(rep.Unowned, p.ImportPath)
				cfg.logf("note", "unowned package %s: no oracle owns its code", p.ImportPath)
			}
		}
		return rep, nil
	}
	if len(oracles) == 0 {
		return nil, refuse("no oracle found in %s (oracle test files are named *_oracle_test.go)", strings.Join(cfg.Patterns, " "))
	}
	seen := map[string]*Oracle{}
	for _, o := range oracles {
		if prev, ok := seen[o.ID]; ok {
			return nil, refuse("oracle ID %q is used twice: %s:%d and %s:%d", o.ID, prev.File, prev.Line, o.File, o.Line)
		}
		seen[o.ID] = o
		if len(o.Owns) == 0 {
			return nil, refuse("oracle %q at %s:%d owns nothing", o.ID, o.File, o.Line)
		}
		cfg.logf("config", "oracle %s (%s %s) owns %s", o.ID, o.TestPkg.ImportPath, o.TestFunc, strings.Join(o.Owns, ", "))
	}

	// Owners: package → function ("" for all) → oracle IDs.
	owned := map[string]map[string][]string{}
	for _, o := range oracles {
		for _, entry := range o.Owns {
			ow, err := resolveOwner(entry, byPath)
			if err != nil {
				return nil, refuse("oracle %q: %v", o.ID, err)
			}
			if owned[ow.Pkg.ImportPath] == nil {
				owned[ow.Pkg.ImportPath] = map[string][]string{}
			}
			owned[ow.Pkg.ImportPath][ow.Func] = append(owned[ow.Pkg.ImportPath][ow.Func], o.ID)
		}
	}
	for _, p := range scoped {
		if len(p.GoFiles) > 0 && owned[p.ImportPath] == nil {
			rep.Unowned = append(rep.Unowned, p.ImportPath)
		}
	}
	for _, u := range rep.Unowned {
		cfg.logf("note", "unowned package %s: no oracle owns its code", u)
	}

	// Mutants.
	var mutants []*Mutant
	for _, path := range sortedKeys(owned) {
		ms, err := generate(byPath[path], owned[path])
		if err != nil {
			return nil, err
		}
		mutants = append(mutants, ms...)
	}
	for i, m := range mutants {
		m.ID = i + 1
	}
	if cfg.MaxMutants > 0 && len(mutants) > cfg.MaxMutants {
		rep.Notes = append(rep.Notes, fmt.Sprintf("only the first %d of %d mutants ran (--max-mutants)", cfg.MaxMutants, len(mutants)))
		mutants = mutants[:cfg.MaxMutants]
	}
	cfg.logf("config", "%d mutants in %d owned packages", len(mutants), len(owned))
	if cfg.ListOnly {
		for _, m := range mutants {
			rep.Mutants = append(rep.Mutants, &Result{Mutant: m})
			cfg.logf("mutant", "%s", m.describe(root))
		}
		return rep, nil
	}

	// Only the subdirectories this check writes are cleared.
	for _, sub := range []string{"logs", "mutants"} {
		if err := os.RemoveAll(filepath.Join(cfg.Out, sub)); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(filepath.Join(cfg.Out, "logs"), 0o755); err != nil {
		return nil, err
	}

	// Baseline: twice, the first with coverage of the owned packages.
	testsOf := func(ids []string) (pkgs, tests []string) {
		for _, id := range ids {
			o := seen[id]
			pkgs = append(pkgs, o.TestPkg.ImportPath)
			tests = append(tests, o.TestFunc)
		}
		slices.Sort(pkgs)
		slices.Sort(tests)
		return slices.Compact(pkgs), slices.Compact(tests)
	}
	allIDs := sortedKeys(seen)
	pkgs, tests := testsOf(allIDs)
	coverFile := filepath.Join(cfg.Out, "baseline.cover")
	base := goTest{dir: root, pkgs: pkgs, run: runPattern(tests), timeout: cfg.Timeout}
	cfg.logf("baseline", "go test %s (twice)", strings.Join(pkgs, " "))
	withCover := base
	withCover.cover, withCover.coverPkg = coverFile, sortedKeys(owned)
	b1, err := withCover.exec(ctx)
	if err != nil {
		return nil, err
	}
	b2, err := base.exec(ctx)
	if err != nil {
		return nil, err
	}
	_ = os.WriteFile(filepath.Join(cfg.Out, "logs", "baseline.log"), []byte(b1.Output+"\n--- second run ---\n"+b2.Output), 0o644)
	if b1.BuildFailed || b2.BuildFailed {
		return nil, refuse("the oracle tests do not build:\n%s", b1.Output)
	}
	healthy := map[string]bool{}
	for _, id := range allIDs {
		o := seen[id]
		key := testKey(o.TestPkg.ImportPath, o.TestFunc)
		f1, f2 := b1.FailedTests[key], b2.FailedTests[key]
		status := "pass"
		switch {
		case f1 && f2:
			status = "failing"
		case f1 != f2:
			status = "nondeterministic"
		default:
			healthy[id] = true
		}
		if !healthy[id] {
			cfg.logf("blocked", "oracle %s is %s at baseline; it judges no mutant (see logs/baseline.log)", id, status)
			rep.Notes = append(rep.Notes, fmt.Sprintf("oracle %s is %s at baseline, so the report is provisional", id, status))
		}
		rep.Oracles = append(rep.Oracles, OracleInfo{ID: id, Test: o.TestFunc, Package: o.TestPkg.ImportPath, File: o.File, Owns: o.Owns, Baseline: status})
	}
	cov, err := readCoverage(coverFile)
	if err != nil {
		return nil, fmt.Errorf("baseline coverage: %w", err)
	}

	// Mutant runs.
	results := make([]*Result, len(mutants))
	sem := make(chan struct{}, cfg.Jobs)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for i, m := range mutants {
		owners := slices.DeleteFunc(slices.Clone(m.Owners), func(id string) bool { return !healthy[id] })
		res := &Result{Mutant: m}
		results[i] = res
		switch {
		case len(owners) == 0:
			res.Kind = Blocked
			continue
		case !cov.reached(m.Pkg+"/"+filepath.Base(m.File), m.Line, m.Col):
			res.Kind = NotReached
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := runMutant(ctx, cfg, root, m, owners, testsOf)
			mu.Lock()
			res.Kind, res.KilledBy, res.Log = r.Kind, r.KilledBy, r.Log
			done++
			cfg.logf("progress", "%d/%d mutants run", done, len(mutants))
			mu.Unlock()
		}()
	}
	wg.Wait()

	for _, r := range results {
		rep.Counts[r.Kind]++
		if r.Kind.IsGap() {
			rep.Gaps++
			r.Hint = hints[r.Kind]
			if r.Operator == "remove-lock" && r.Kind == Survived {
				r.Hint = "The lock guards concurrent access, and no history ran this code at the same time from two clients with a visible effect. " +
					"Add concurrent histories (package oracle/linearize) whose ops overlap here; a race that needs a narrow interleaving shows " +
					"with more Attempts and Jitter, or once the critical section waits on I/O. Until then, the law's Limits must name concurrency."
			}
			cfg.logf("gap", "%s %s:%d (%s) %s → %s", r.Kind, rel(root, r.File), r.Line, r.Operator, r.Original, r.Replacement)
		}
	}
	rep.Mutants = results
	rep.Duration = time.Since(start)
	if err := writeReport(rep, root); err != nil {
		return nil, err
	}
	cfg.logf("summary", "%d mutants: %d killed, %d gaps, %d invalid, %d blocked; report in %s",
		len(results), rep.Counts[Killed], rep.Gaps, rep.Counts[Invalid], rep.Counts[Blocked], filepath.Join(rel(root, cfg.Out), "summary.md"))
	return rep, nil
}

func runMutant(ctx context.Context, cfg Config, root string, m *Mutant, owners []string, testsOf func([]string) ([]string, []string)) *Result {
	res := &Result{Mutant: m}
	dir := filepath.Join(cfg.Out, "mutants", itoa(m.ID))
	defer os.RemoveAll(dir)
	src, err := os.ReadFile(m.File)
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	mutated := filepath.Join(dir, filepath.Base(m.File))
	if err == nil {
		err = os.WriteFile(mutated, m.apply(src), 0o644)
	}
	overlay := filepath.Join(dir, "overlay.json")
	if err == nil {
		data, _ := json.Marshal(map[string]map[string]string{"Replace": {m.File: mutated}})
		err = os.WriteFile(overlay, data, 0o644)
	}
	if err != nil {
		res.Kind, res.Log = Crashed, err.Error()
		return res
	}
	pkgs, tests := testsOf(owners)
	run, err := goTest{dir: root, pkgs: pkgs, run: runPattern(tests), overlay: overlay, timeout: cfg.Timeout}.exec(ctx)
	if err != nil {
		res.Kind, res.Log = Crashed, err.Error()
		return res
	}
	for _, mk := range run.Markers {
		if slices.Contains(owners, mk.ID) && !slices.Contains(res.KilledBy, mk.ID) {
			res.KilledBy = append(res.KilledBy, mk.ID)
		}
	}
	switch {
	case len(res.KilledBy) > 0:
		res.Kind = Killed
	case run.BuildFailed:
		res.Kind = Invalid
	case run.TimedOut:
		res.Kind = Timeout
	case run.Passed:
		res.Kind = Survived
	case run.OracleError:
		res.Kind = Crashed
	default:
		res.Kind = Unregistered
	}
	if res.Kind.IsGap() {
		logFile := filepath.Join(cfg.Out, "logs", "mutant-"+itoa(m.ID)+".log")
		if os.WriteFile(logFile, []byte(run.Output), 0o644) == nil {
			res.Log = rel(root, logFile)
		}
	}
	return res
}

// moduleRoot finds the module that contains dir. In a workspace, go list -m
// names every module of go.work, so the go.mod is asked for instead.
func moduleRoot(dir string) (root, module string, err error) {
	run := func(args ...string) (string, error) {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	mod, err := run("env", "GOMOD")
	if err != nil {
		return "", "", err
	}
	if mod == "" || mod == os.DevNull {
		return "", "", fmt.Errorf("%s is not in a Go module", dir)
	}
	data, err := run("mod", "edit", "-json", mod)
	if err != nil {
		return "", "", fmt.Errorf("go mod edit -json %s: %v", mod, err)
	}
	var file struct{ Module struct{ Path string } }
	if err := json.Unmarshal([]byte(data), &file); err != nil {
		return "", "", fmt.Errorf("%s: %w", mod, err)
	}
	return filepath.Dir(mod), file.Module.Path, nil
}

func rel(root, path string) string {
	if r, err := filepath.Rel(root, path); err == nil {
		return r
	}
	return path
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
