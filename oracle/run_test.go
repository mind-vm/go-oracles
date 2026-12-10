package oracle

import (
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"github.com/mind-vm/go-oracles/oracle/probe"
)

// fakeT records what the runner reports, so the framework's own failures can
// be tested. Subtests run on their own goroutine, as in package testing.
type fakeT struct {
	name    string
	log     *fakeLog
	mu      sync.Mutex
	failed  bool
	skipped bool
}

type fakeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *fakeLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
}

func (l *fakeLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func newFakeT() *fakeT { return &fakeT{name: "TestFake", log: &fakeLog{}} }

func (t *fakeT) Helper()                  {}
func (t *fakeT) Name() string             { return t.name }
func (t *fakeT) Context() context.Context { return context.Background() }
func (t *fakeT) rapidTB() rapid.TB        { return t }
func (t *fakeT) Logf(format string, args ...any) {
	t.log.add(t.name + ": " + fmt.Sprintf(format, args...))
}
func (t *fakeT) Log(args ...any) { t.log.add(t.name + ": " + fmt.Sprint(args...)) }
func (t *fakeT) Errorf(format string, args ...any) {
	t.Logf(format, args...)
	t.Fail()
}
func (t *fakeT) Error(args ...any) { t.Log(args...); t.Fail() }
func (t *fakeT) Fatalf(format string, args ...any) {
	t.Logf(format, args...)
	t.FailNow()
}
func (t *fakeT) Fatal(args ...any) { t.Log(args...); t.FailNow() }
func (t *fakeT) Fail() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.failed = true
}
func (t *fakeT) FailNow() { t.Fail(); runtime.Goexit() }
func (t *fakeT) Failed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.failed
}
func (t *fakeT) Skipf(format string, args ...any) { t.Logf(format, args...); t.SkipNow() }
func (t *fakeT) Skip(args ...any)                 { t.Log(args...); t.SkipNow() }
func (t *fakeT) SkipNow() {
	t.mu.Lock()
	t.skipped = true
	t.mu.Unlock()
	runtime.Goexit()
}

func (t *fakeT) Run(name string, f func(tester)) bool {
	child := &fakeT{name: t.name + "/" + name, log: t.log}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(child)
	}()
	<-done
	if child.Failed() {
		t.Fail()
	}
	t.log.add(fmt.Sprintf("--- %s failed=%v skipped=%v", child.name, child.failed, child.skipped))
	return !child.Failed()
}

// The property under test: a running sum. The buggy production counts 7
// twice, so the minimal failing history is [7].
type sumHistory []int

func sumProperty(buggy bool) Property[sumHistory, sumHistory, Trace] {
	return Property[sumHistory, sumHistory, Trace]{
		ID: "sum.running",
		Law: Law{
			Statement: "after each add, the total is the sum of all values added so far",
			Authority: "test fixture",
			Limits:    []string{"no overflow"},
			Status:    Adopted,
		},
		Owns: []string{"example.com/sum"},
		Histories: Histories[sumHistory]{
			Generated: rapid.Custom(func(t *rapid.T) sumHistory {
				return rapid.SliceOfN(rapid.IntRange(0, 20), 0, 10).Draw(t, "values")
			}),
			Seeds:       []uint64{1, 2},
			Fixed:       map[string]sumHistory{"empty": {}},
			Constructed: map[string]Constructed[sumHistory]{"one-two": {History: sumHistory{1, 2}, Enters: []string{"sum.nonzero"}}},
		},
		States: []string{"sum.nonzero"},
		Model: func(h sumHistory) Trace {
			var tr Trace
			total := 0
			for i, v := range h {
				total += v
				tr = append(tr, Observation{fmt.Sprintf("add[%d]", i), total})
			}
			return tr
		},
		Driver: func(_ context.Context, h sumHistory, rec *Recorder) {
			total := 0
			for i, v := range h {
				total += v
				if buggy && v == 7 {
					total += v
				}
				if total > 0 {
					probe.Hit("sum.nonzero")
				}
				rec.Observe(fmt.Sprintf("add[%d]", i), total)
			}
		},
		Check: func(_ sumHistory, want Trace, tr Trace) Verdict { return DiffTrace(want, tr) },
		Calibrations: []Calibration[sumHistory]{{
			Name: "second total off by one", Law: "sum.running", History: "one-two",
			Corrupt: ReplaceAt("add[1]", 4),
		}},
	}
}

func runFake[H, P, E any](t *testing.T, p Property[H, P, E]) *fakeT {
	t.Helper()
	if err := flag.Set("rapid.nofailfile", "true"); err != nil {
		t.Fatal(err)
	}
	ft := newFakeT()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ft, p)
	}()
	<-done
	return ft
}

func TestCorrectProductionPasses(t *testing.T) {
	ft := runFake(t, sumProperty(false))
	if ft.Failed() {
		t.Fatalf("correct production failed:\n%s", ft.log)
	}
	log := ft.log.String()
	for _, sub := range []string{"seeds/1", "seeds/2", "random", "fixed/empty", "constructed/one-two", "calibration/second total off by one"} {
		if !strings.Contains(log, "--- TestFake/sum.running/"+sub+" failed=false skipped=false") {
			t.Errorf("subtest %s did not run and pass:\n%s", sub, log)
		}
	}
	if !strings.Contains(log, `calibration "second total off by one" rejected at "add[1]"`) {
		t.Errorf("calibration not reported:\n%s", log)
	}
}

func TestViolationIsShrunkAndMarked(t *testing.T) {
	ft := runFake(t, sumProperty(true))
	if !ft.Failed() {
		t.Fatal("buggy production passed")
	}
	log := ft.log.String()
	if !strings.Contains(log, `ORACLE_VIOLATION {"id":"sum.running","checkpoint":"add[0]"}`) {
		t.Errorf("no violation marker:\n%s", log)
	}
	if !strings.Contains(log, "history: [7]\n") {
		t.Errorf("history was not shrunk to [7]:\n%s", log)
	}
	if !strings.Contains(log, "replay: go test -run '^TestFake$/^sum\\.running$/^seeds$/^1$' (the campaign is fixed by seed 1)") {
		t.Errorf("no replay line for seed 1:\n%s", log)
	}
}

func TestUndetectedCalibrationFails(t *testing.T) {
	p := sumProperty(false)
	p.Check = func(sumHistory, Trace, Trace) Verdict { return Pass() }
	ft := runFake(t, p)
	if !ft.Failed() {
		t.Fatal("a check that accepts everything passed its calibration")
	}
	if !strings.Contains(ft.log.String(), `calibration "second total off by one" not detected`) {
		t.Errorf("wrong failure:\n%s", ft.log)
	}
}

func TestCorruptionThatChangesNothingFails(t *testing.T) {
	p := sumProperty(false)
	p.Calibrations[0].Corrupt = ReplaceAt("no-such-checkpoint", 0)
	ft := runFake(t, p)
	if !ft.Failed() || !strings.Contains(ft.log.String(), "Corrupt changed nothing") {
		t.Errorf("want failure for a corruption that changes nothing:\n%s", ft.log)
	}
}

func TestMutantDriverCalibration(t *testing.T) {
	p := sumProperty(false)
	p.Calibrations = []Calibration[sumHistory]{{
		Name: "total never grows", Law: "sum.running", History: "one-two",
		Driver: func(_ context.Context, h sumHistory, rec *Recorder) {
			for i := range h {
				rec.Observe(fmt.Sprintf("add[%d]", i), 0)
			}
		},
	}}
	ft := runFake(t, p)
	if ft.Failed() {
		t.Fatalf("mutant driver calibration failed:\n%s", ft.log)
	}
}

func TestNotAdoptedIsSkipped(t *testing.T) {
	p := sumProperty(true)
	p.Law.Status = Observed
	ft := runFake(t, p)
	if ft.Failed() {
		t.Fatalf("an observed law ran:\n%s", ft.log)
	}
	if !strings.Contains(ft.log.String(), "failed=false skipped=true") {
		t.Errorf("not skipped:\n%s", ft.log)
	}
}

func TestInvalidPropertyFails(t *testing.T) {
	p := sumProperty(false)
	p.Law.Authority = ""
	p.Law.Limits = nil
	p.Histories.Seeds = []uint64{0}
	p.Histories.Constructed = nil
	p.Calibrations[0].Law = "other"
	ft := runFake(t, p)
	if !ft.Failed() {
		t.Fatal("invalid property passed")
	}
	log := ft.log.String()
	for _, want := range []string{
		"Law.Authority is empty (ORC-001)",
		"Law.Limits is empty",
		"Seeds contains 0",
		`state "sum.nonzero" is entered by no constructed history (ORC-015)`,
		`Law "other" is not this property's ID`,
		`History "one-two" is no fixed or constructed history`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in:\n%s", want, log)
		}
	}
}

func TestDriverPanicIsAnOracleError(t *testing.T) {
	p := sumProperty(false)
	p.Histories = Histories[sumHistory]{Fixed: map[string]sumHistory{"x": {1}}}
	p.States, p.Calibrations = nil, nil
	p.Driver = func(context.Context, sumHistory, *Recorder) { panic("boom") }
	ft := runFake(t, p)
	log := ft.log.String()
	if !ft.Failed() || !strings.Contains(log, "driver panicked: boom") {
		t.Fatalf("want driver panic report:\n%s", log)
	}
	if strings.Contains(log, ViolationMarker) {
		t.Errorf("a crash must not carry the violation marker:\n%s", log)
	}
}

func TestRecorderRejectsNonData(t *testing.T) {
	type withPtr struct{ P *int }
	type hidden struct{ x int }
	for name, v := range map[string]any{
		"pointer":    new(int),
		"func":       func() {},
		"chan":       make(chan int),
		"nested ptr": withPtr{},
		"unexported": hidden{},
		"error":      fmt.Errorf("x"),
	} {
		rec := &Recorder{}
		rec.Observe("cp", v)
		if _, err := rec.result(); err == nil {
			t.Errorf("%s: accepted %T", name, v)
		}
	}
}

func TestRecorderCopiesData(t *testing.T) {
	rec := &Recorder{}
	s := []int{1, 2}
	m := map[string][]int{"a": {1}}
	rec.Observe("s", s)
	rec.Observe("m", m)
	rec.ObserveErr("e", fmt.Errorf("conflict"))
	rec.ObserveErr("ok", nil)
	s[0] = 99
	m["a"][0] = 99
	tr, err := rec.result()
	if err != nil {
		t.Fatal(err)
	}
	want := Trace{{"s", []int{1, 2}}, {"m", map[string][]int{"a": {1}}}, {"e", ErrorValue{"conflict"}}, {"ok", nil}}
	if v := DiffTrace(want, tr); !v.Pass {
		t.Fatalf("observations alias production data: %s", v.Diff)
	}
}

func TestDiffTrace(t *testing.T) {
	a := Trace{{"x", 1}, {"y", 2}}
	cases := []struct {
		name     string
		got      Trace
		pass     bool
		cp, diff string
	}{
		{"equal", Trace{{"x", 1}, {"y", 2}}, true, "", ""},
		{"value", Trace{{"x", 1}, {"y", 3}}, false, "y", "-want +got"},
		{"missing", Trace{{"x", 1}}, false, "y", "missing observation #1"},
		{"extra", Trace{{"x", 1}, {"y", 2}, {"z", 0}}, false, "z", "unexpected observation #2"},
		{"order", Trace{{"y", 2}, {"x", 1}}, false, "x", `want checkpoint "x", got "y"`},
	}
	for _, c := range cases {
		v := DiffTrace(a, c.got)
		if v.Pass != c.pass || v.Checkpoint != c.cp || !strings.Contains(v.Diff, c.diff) {
			t.Errorf("%s: got %+v", c.name, v)
		}
	}
}

// A trace whose order the contract leaves free must still shrink: the failure
// message rapid compares between replays may not show that order.
func TestShrinkingWithFreeOrder(t *testing.T) {
	p := sumProperty(true)
	p.Histories = Histories[sumHistory]{Generated: p.Histories.Generated, Seeds: []uint64{1}}
	p.States, p.Calibrations = nil, nil
	p.Model = func(h sumHistory) Trace {
		sorted := append([]int{}, h...)
		slices.Sort(sorted)
		return Trace{{"all", sorted}}
	}
	p.Driver = func(_ context.Context, h sumHistory, rec *Recorder) {
		out := []int{}
		for _, v := range h {
			out = append(out, v)
			if v == 7 {
				out = append(out, v)
			}
		}
		rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		rec.Observe("all", out)
	}
	p.Check = func(_ sumHistory, want Trace, tr Trace) Verdict {
		got := slices.Clone(tr[0].Value.([]int))
		slices.Sort(got)
		return Differs("all", want[0].Value, got)
	}
	for i := range 5 {
		ft := runFake(t, p)
		if log := ft.log.String(); !strings.Contains(log, "history: [7]\n") {
			t.Fatalf("run %d: not shrunk to [7]:\n%s", i, log)
		}
	}
}

// A failure that shows only in some runs, like a race, still shrinks to the
// minimal history when the property retries during shrinking.
func TestRetriesKeepScheduleDependentFailure(t *testing.T) {
	p := sumProperty(true)
	p.Histories = Histories[sumHistory]{Generated: p.Histories.Generated, Seeds: []uint64{1}}
	p.States, p.Calibrations = nil, nil
	p.Bounds.Retries = 30
	bug := p.Driver
	p.Driver = func(ctx context.Context, h sumHistory, rec *Recorder) {
		if rand.IntN(2) == 0 {
			bug(ctx, h, rec) // counts 7 twice
			return
		}
		sumProperty(false).Driver(ctx, h, rec)
	}
	for i := range 3 {
		ft := runFake(t, p)
		log := ft.log.String()
		if strings.Contains(log, "flaky") || !strings.Contains(log, "history: [7]\n") {
			t.Fatalf("run %d: not shrunk to [7]:\n%s", i, log)
		}
	}
}

func TestGuardRecordsPanic(t *testing.T) {
	rec := &Recorder{}
	if !rec.Guard("ok", func() { rec.Observe("ok", 1) }) {
		t.Fatal("Guard reported a panic for a normal call")
	}
	if rec.Guard("boom", func() { panic("nil map") }) {
		t.Fatal("Guard reported no panic")
	}
	tr, err := rec.result()
	if err != nil {
		t.Fatal(err)
	}
	want := Trace{{"ok", 1}, {"boom", Panic{Message: "nil map"}}}
	if v := DiffTrace(want, tr); !v.Pass {
		t.Fatal(v.Diff)
	}
}

func TestReachNotVerifiedWithoutTag(t *testing.T) {
	if probe.Enabled {
		t.Skip("built with oracleprobe")
	}
	ft := runFake(t, sumProperty(false))
	if !strings.Contains(ft.log.String(), "reach is not verified; run the tests with -tags oracleprobe") {
		t.Errorf("no hint:\n%s", ft.log)
	}
}
