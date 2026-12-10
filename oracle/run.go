package oracle

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"pgregory.net/rapid"

	"github.com/mind-vm/go-oracles/oracle/probe"
)

// ViolationMarker starts the structured line every violation writes to the
// test log. The gap check counts only kills that carry it.
const ViolationMarker = "ORACLE_VIOLATION"

// GapModeEnv is set to 1 by the gap check (cmd/oracle-gaps). Under it, Run
// leaves out the random campaign and the calibrations.
const GapModeEnv = "ORACLE_GAPS"

func gapMode() bool { return os.Getenv(GapModeEnv) == "1" }

// Run registers the property as subtests of t, under the property's ID:
//
//	<ID>/seeds/<seed>      one rapid campaign per fixed seed
//	<ID>/random            a rapid campaign with a random seed
//	<ID>/fixed/<name>      each fixed history
//	<ID>/constructed/<name>
//	<ID>/enumerated        every enumerated history
//	<ID>/calibration/<name>
//
// A property whose law is not adopted is skipped. A violation is shrunk by
// rapid and reported with the minimal history, the expected result, the
// trace, the diff, a replay line and an ORACLE_VIOLATION marker.
func Run[H, P, E any](t *testing.T, p Property[H, P, E]) {
	t.Helper()
	run(testingT{t}, p)
}

// tester is the part of *testing.T the runner uses, so the runner can be
// tested with a fake.
type tester interface {
	rapid.TB
	Run(name string, f func(tester)) bool
	Context() context.Context
	// rapidTB is what rapid.Check receives: the *testing.T itself, so rapid
	// sees the test deadline.
	rapidTB() rapid.TB
}

type testingT struct{ *testing.T }

func (t testingT) Run(name string, f func(tester)) bool {
	return t.T.Run(name, func(t *testing.T) { f(testingT{t}) })
}
func (t testingT) rapidTB() rapid.TB { return t.T }

func run[H, P, E any](t tester, p Property[H, P, E]) {
	t.Helper()
	id := p.ID
	if id == "" {
		id = "invalid-property"
	}
	t.Run(id, func(t tester) {
		if err := p.validate(); err != nil {
			t.Fatalf("oracle %q is not a valid property:\n%v", p.ID, err)
		}
		if p.Law.Status != Adopted {
			t.Skipf("oracle %q: law is %s, not adopted, so it protects nothing yet: %s", p.ID, p.Law.Status, p.Law.Statement)
		}
		r := &runner[H, P, E]{p: p}
		hs := p.Histories

		if len(hs.Seeds) > 0 {
			t.Run("seeds", func(t tester) {
				for _, seed := range hs.Seeds {
					t.Run(strconv.FormatUint(seed, 10), func(t tester) { r.seedCampaign(t, seed) })
				}
			})
		}
		// Under the gap check only the reproducible campaigns judge a mutant:
		// a random seed would make kills differ from run to run.
		if hs.Generated != nil && !gapMode() {
			t.Run("random", r.randomCampaign)
		}
		if len(hs.Fixed) > 0 {
			t.Run("fixed", func(t tester) {
				for _, name := range sortedKeys(hs.Fixed) {
					h := hs.Fixed[name]
					t.Run(name, func(t tester) { r.single(t, h) })
				}
			})
		}
		if len(hs.Constructed) > 0 {
			t.Run("constructed", func(t tester) {
				if !probe.Enabled {
					t.Logf("oracle %q: reach is not verified; run the tests with -tags oracleprobe", p.ID)
				}
				for _, name := range sortedKeys(hs.Constructed) {
					c := hs.Constructed[name]
					t.Run(name, func(t tester) { r.constructed(t, c) })
				}
			})
		}
		if hs.Enumerated != nil {
			t.Run("enumerated", r.enumerated)
		}
		// Calibrations judge the check, not production, so a mutant of
		// production cannot be killed by one.
		if len(p.Calibrations) > 0 && !gapMode() {
			t.Run("calibration", func(t tester) {
				for _, c := range p.Calibrations {
					t.Run(c.Name, func(t tester) { r.calibrate(t, c) })
				}
			})
		}
	})
}

type runner[H, P, E any] struct {
	p Property[H, P, E]
}

// seedMu serializes the seed campaigns, because rapid reads its seed from a
// process-wide flag.
var seedMu sync.Mutex

func (r *runner[H, P, E]) seedCampaign(t tester, seed uint64) {
	t.Helper()
	seedMu.Lock()
	defer seedMu.Unlock()
	// An explicit -rapid.seed is a replay of one failing check, as rapid
	// suggests it; it wins over the campaign's seed.
	if old := flag.Lookup("rapid.seed").Value.String(); old != "0" {
		t.Logf("oracle: -rapid.seed=%s replaces the campaign seed %d", old, seed)
	} else {
		if err := flag.Set("rapid.seed", strconv.FormatUint(seed, 10)); err != nil {
			t.Fatalf("oracle: cannot set rapid.seed: %v", err)
		}
		defer func() { _ = flag.Set("rapid.seed", old) }()
	}

	replay := fmt.Sprintf("go test -run '%s' (the campaign is fixed by seed %d)", runPattern(t.Name()), seed)
	rapid.Check(t.rapidTB(), r.property(t.Context(), replay))
}

func (r *runner[H, P, E]) randomCampaign(t tester) {
	t.Helper()
	replay := fmt.Sprintf("go test -run '%s' with the -rapid.seed or -rapid.failfile that rapid reports above", runPattern(t.Name()))
	rapid.Check(t.rapidTB(), r.property(t.Context(), replay))
}

func (r *runner[H, P, E]) property(ctx context.Context, replay string) func(*rapid.T) {
	seenFailure := false
	return func(rt *rapid.T) {
		h := r.p.Histories.Generated.Draw(rt, "history")
		runs := 1
		if seenFailure {
			// Shrinking: a history whose failure needs an unlucky schedule
			// gets more chances, so the failure survives the replays.
			runs += r.p.Bounds.Retries
		}
		for range runs {
			// The failure message must be the same each time rapid replays
			// the history, or rapid takes the failure for flaky and stops
			// shrinking: so only the headline goes into it, and the details,
			// which may show values in an order the contract leaves free or
			// an interleaving that differs per run, into the log.
			if headline, details, failed := r.judge(ctx, h); failed {
				seenFailure = true
				rt.Log(details)
				rt.Fatalf("%s\nreplay: %s", headline, replay)
			}
		}
	}
}

func (r *runner[H, P, E]) single(t tester, h H) {
	t.Helper()
	if headline, details, failed := r.judge(t.Context(), h); failed {
		t.Fatalf("%s\n%s\nreplay: go test -run '%s'", headline, details, runPattern(t.Name()))
	}
}

// constructed runs a constructed history and, under the oracleprobe tag,
// requires it to enter the states it names (ORC-015).
func (r *runner[H, P, E]) constructed(t tester, c Constructed[H]) {
	t.Helper()
	headline, details, failed, hits := r.judgeReach(t.Context(), c.History)
	if failed {
		t.Fatalf("%s\n%s\nreplay: go test -run '%s'", headline, details, runPattern(t.Name()))
	}
	if !probe.Enabled {
		return
	}
	var missing []string
	for _, s := range c.Enters {
		if !slices.Contains(hits, s) {
			missing = append(missing, s)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("oracle %q: the history does not enter %s, which it names (ORC-015); probes hit: %v", r.p.ID, strings.Join(missing, ", "), hits)
	}
	var unclaimed []string
	for _, h := range hits {
		if !slices.Contains(r.p.States, h) && !slices.Contains(r.p.Measured, h) {
			unclaimed = append(unclaimed, h)
		}
	}
	if len(unclaimed) > 0 {
		t.Logf("probes outside States and Measured: %v", unclaimed)
	}
}

func (r *runner[H, P, E]) enumerated(t tester) {
	t.Helper()
	n := 0
	var report string
	for h := range r.p.Histories.Enumerated {
		if headline, details, failed := r.judge(t.Context(), h); failed {
			report = headline + "\n" + details
			break
		}
		n++
	}
	if report != "" {
		t.Fatalf("enumerated history #%d:\n%s\nreplay: go test -run '%s'", n, report, runPattern(t.Name()))
	}
	if n == 0 {
		t.Fatalf("oracle %q: Histories.Enumerated yielded no history", r.p.ID)
	}
	t.Logf("%d enumerated histories kept the law", n)
}

// judge runs one history. When it fails it returns a headline and details:
// for a violation, the headline carries the marker; for an oracle error (a
// panic, a timeout, data that is not data), it does not.
func (r *runner[H, P, E]) judge(ctx context.Context, h H) (headline, details string, failed bool) {
	headline, details, failed, _ = r.judgeReach(ctx, h)
	return headline, details, failed
}

// judgeReach is judge that also returns the states the history entered,
// under the oracleprobe tag.
func (r *runner[H, P, E]) judgeReach(ctx context.Context, h H) (headline, details string, failed bool, hits []string) {
	plan, want, err := r.expect(h)
	if err != nil {
		return fmt.Sprintf("oracle %q error: %v", r.p.ID, err), fmt.Sprintf("history: %+v", h), true, nil
	}
	trace, hits, err := r.drive(ctx, r.p.Driver, plan)
	if err != nil {
		return fmt.Sprintf("oracle %q error: %v", r.p.ID, err), fmt.Sprintf("history: %+v\ntrace so far: %s", h, formatTrace(trace)), true, hits
	}
	v, err := r.check(plan, want, trace)
	if err != nil {
		return fmt.Sprintf("oracle %q error: %v", r.p.ID, err), fmt.Sprintf("history: %+v", h), true, hits
	}
	if v.Pass {
		return "", "", false, hits
	}
	marker, _ := json.Marshal(struct {
		ID         string `json:"id"`
		Checkpoint string `json:"checkpoint"`
	}{r.p.ID, v.Checkpoint})
	return fmt.Sprintf("%s %s\nlaw %q violated at %q: %s", ViolationMarker, marker, r.p.ID, v.Checkpoint, r.p.Law.Statement),
		fmt.Sprintf("history: %+v\nexpected: %s\ntrace: %s\ndiff: %s", h, formatExpected(want), formatTrace(trace), v.Diff), true, hits
}

// expect resolves the plan and runs the model.
func (r *runner[H, P, E]) expect(h H) (plan P, want E, err error) {
	defer func() {
		if x := recover(); x != nil {
			err = fmt.Errorf("resolve or model panicked: %v", x)
		}
	}()
	if r.p.Resolve != nil {
		plan = r.p.Resolve(h)
	} else {
		plan = any(h).(P)
	}
	return plan, r.p.Model(plan), nil
}

// probeMu serializes driver runs under the oracleprobe tag, because probes
// record into one process-wide collection.
var probeMu sync.Mutex

// drive runs a driver with the property's timeout and returns the trace and,
// under the oracleprobe tag, the states entered. A driver that does not
// return in time is abandoned.
func (r *runner[H, P, E]) drive(ctx context.Context, driver func(context.Context, P, *Recorder), plan P) (trace Trace, hits []string, err error) {
	if probe.Enabled {
		probeMu.Lock()
		defer probeMu.Unlock()
	}
	hits = probe.Collect(func() { trace, err = r.driveOnce(ctx, driver, plan) })
	return trace, hits, err
}

func (r *runner[H, P, E]) driveOnce(ctx context.Context, driver func(context.Context, P, *Recorder), plan P) (Trace, error) {
	timeout := r.p.Bounds.timeout()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rec := &Recorder{}
	done := make(chan error, 1)
	go func() {
		defer func() {
			if x := recover(); x != nil {
				done <- fmt.Errorf("driver panicked: %v", x)
			}
		}()
		driver(ctx, plan, rec)
		done <- nil
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(timeout):
		err = fmt.Errorf("driver did not return within %v", timeout)
	}
	trace, dataErr := rec.result()
	return trace, errors.Join(err, dataErr)
}

func (r *runner[H, P, E]) check(plan P, want E, trace Trace) (v Verdict, err error) {
	defer func() {
		if x := recover(); x != nil {
			err = fmt.Errorf("check panicked: %v", x)
		}
	}()
	v = r.p.Check(plan, want, trace)
	if !v.Pass && v.Checkpoint == "" {
		return v, errors.New("check returned a verdict that is neither oracle.Pass() nor a violation with a checkpoint")
	}
	return v, nil
}

func (r *runner[H, P, E]) namedHistory(name string) H {
	if h, ok := r.p.Histories.Fixed[name]; ok {
		return h
	}
	return r.p.Histories.Constructed[name].History
}

// calibrate requires the check to reject a known wrong answer (ORC-006).
func (r *runner[H, P, E]) calibrate(t tester, c Calibration[P]) {
	t.Helper()
	h := r.namedHistory(c.History)
	plan, want, err := r.expect(h)
	if err != nil {
		t.Fatalf("calibration %q: %v", c.Name, err)
	}

	var wrong Trace
	if c.Corrupt != nil {
		trace, _, err := r.drive(t.Context(), r.p.Driver, plan)
		if err != nil {
			t.Fatalf("calibration %q: the real driver failed on history %q: %v", c.Name, c.History, err)
		}
		base, err := r.check(plan, want, trace)
		if err != nil {
			t.Fatalf("calibration %q: %v", c.Name, err)
		}
		if !base.Pass {
			t.Fatalf("calibration %q: history %q already violates the law at %q, so a corruption proves nothing: %s", c.Name, c.History, base.Checkpoint, base.Diff)
		}
		wrong = c.Corrupt(cloneTrace(trace))
		if cmp.Equal(trace, wrong, cmpOpts...) {
			t.Fatalf("calibration %q: Corrupt changed nothing in the trace of history %q", c.Name, c.History)
		}
	} else {
		trace, _, err := r.drive(t.Context(), c.Driver, plan)
		if err != nil {
			t.Fatalf("calibration %q: the mutant driver failed instead of giving a wrong answer: %v", c.Name, err)
		}
		wrong = trace
	}

	v, err := r.check(plan, want, wrong)
	if err != nil {
		t.Fatalf("calibration %q: %v", c.Name, err)
	}
	if v.Pass {
		t.Fatalf("calibration %q not detected: law %q accepted the wrong answer on history %q\ntrace: %s", c.Name, c.Law, c.History, formatTrace(wrong))
	}
	t.Logf("calibration %q rejected at %q", c.Name, v.Checkpoint)
}

// maxTraceLines bounds the trace in failure reports; a concurrent history
// run many times records far more, and its diff names the run that failed.
const maxTraceLines = 40

func formatTrace(tr Trace) string {
	if len(tr) == 0 {
		return "(empty)"
	}
	var b strings.Builder
	for i, o := range tr {
		if i == maxTraceLines {
			fmt.Fprintf(&b, "\n  … %d more observations", len(tr)-i)
			break
		}
		fmt.Fprintf(&b, "\n  %s: %+v", o.Checkpoint, o.Value)
	}
	return b.String()
}

// formatExpected prints the model's result, or only its type when it holds
// functions, such as a sequential specification.
func formatExpected(want any) string {
	v := reflect.ValueOf(want)
	if v.Kind() == reflect.Func {
		return fmt.Sprintf("(%T)", want)
	}
	if v.Kind() == reflect.Struct {
		for i := range v.NumField() {
			if v.Field(i).Kind() == reflect.Func {
				return fmt.Sprintf("(%T)", want)
			}
		}
	}
	return fmt.Sprintf("%+v", want)
}

// runPattern turns a test name into a -run pattern that matches exactly it.
func runPattern(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	return strings.Join(parts, "/")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
