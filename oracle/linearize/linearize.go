// Package linearize runs concurrent histories and checks them for
// linearizability with porcupine.
//
// A concurrent history is a Plan: ops that run one after another before and
// after a concurrent part, where several clients run their own ops at the
// same time. Drive runs the plan against production and records one Event per
// op with its call and return time on a logical clock. Check is the judge: the
// trace keeps the law if some order of the ops that respects real time (an op
// that returned before another was called comes first) produces exactly the
// observed outputs when the sequential Model runs them one by one.
//
// Use it inside an oracle.Property: Drive in the driver, Check in the check,
// and a Model written from the law, never from the code.
package linearize

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anishathalye/porcupine"
	"github.com/google/go-cmp/cmp"

	"github.com/mind-vm/go-oracles/oracle"
)

// Plan is a concurrent history. Before runs in order, then every client runs
// its ops in order while the clients run at the same time, then After runs
// in order.
type Plan[I any] struct {
	Before  []I
	Clients [][]I
	After   []I
}

// Len is the number of ops in one run of the plan.
func (p Plan[I]) Len() int {
	n := len(p.Before) + len(p.After)
	for _, c := range p.Clients {
		n += len(c)
	}
	return n
}

// Event is the observation of one op: which attempt and client ran it, its
// input and output, and when it was called and returned on the logical clock
// of its attempt. Client is -1 for the ops before and after the clients.
type Event[I, O any] struct {
	Attempt int
	Client  int
	Input   I
	Output  O
	Call    int64
	Return  int64
}

// Invoke runs one op against production and returns its observable output.
// O must be plain data (see oracle.Recorder.Observe).
type Invoke[I, O any] func(ctx context.Context, in I) O

// Options control how Drive runs a plan.
type Options struct {
	// Attempts is how often the plan runs, each time against a fresh
	// system. A race that needs an unlucky interleaving is likely to show in
	// one of them. At least 1.
	Attempts int
	// Jitter is the most a client waits, at random, before each of its ops.
	// It spreads the interleavings the attempts try, so a race that needs a
	// rare order of requests shows as well. Zero means no waiting.
	Jitter time.Duration
	// Timeout is how long one op may take before it counts as not answered,
	// as for a deadlock; DefaultTimeout when zero.
	Timeout time.Duration
}

// DefaultTimeout is the time an op may take when Options.Timeout is zero.
const DefaultTimeout = 2 * time.Second

// NoAnswer is recorded for an op that did not return within the timeout. A
// client that gets no answer stops, and so does the plan.
type NoAnswer struct {
	After string
}

// Drive runs the plan opts.Attempts times, each time against the system that
// fresh returns, and records one Event per op.
//
// The clients start together behind a barrier. A panic in production is
// recorded as an oracle.Panic and an op that does not return in time as a
// NoAnswer at the op's checkpoint; Check rejects both. Events are recorded
// after every client has finished, in plan order, so the trace has the same
// checkpoints on every run.
func Drive[I, O any](ctx context.Context, rec *oracle.Recorder, p Plan[I], opts Options, fresh func() Invoke[I, O]) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	for a := range max(opts.Attempts, 1) {
		invoke := fresh()
		var clock atomic.Int64
		var stuck atomic.Bool
		// run calls one op and reports whether it answered.
		run := func(client, index int, in I) (record, bool) {
			ev := Event[I, O]{Attempt: a, Client: client, Input: in}
			ev.Call = clock.Add(1)
			out, panicked, answered := call(ctx, invoke, in, timeout)
			ev.Return = clock.Add(1)
			ev.Output = out
			r := record{checkpoint: Checkpoint(a, client, index), value: ev}
			switch {
			case !answered:
				stuck.Store(true)
				r.value = NoAnswer{After: timeout.String()}
			case panicked != nil:
				r.value = *panicked
			}
			return r, answered
		}
		sequence := func(ops []I, offset int) (rs []record) {
			for i, in := range ops {
				r, ok := run(-1, offset+i, in)
				rs = append(rs, r)
				if !ok {
					break
				}
			}
			return rs
		}

		records := sequence(p.Before, 0)
		if !stuck.Load() {
			perClient := make([][]record, len(p.Clients))
			start := make(chan struct{})
			var wg sync.WaitGroup
			for c, ops := range p.Clients {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					for i, in := range ops {
						if opts.Jitter > 0 {
							time.Sleep(rand.N(opts.Jitter))
						}
						r, ok := run(c, i, in)
						perClient[c] = append(perClient[c], r)
						if !ok {
							return
						}
					}
				}()
			}
			close(start)
			wg.Wait()
			for _, rs := range perClient {
				records = append(records, rs...)
			}
		}
		if !stuck.Load() {
			records = append(records, sequence(p.After, len(p.Before))...)
		}
		for _, r := range records {
			rec.Observe(r.checkpoint, r.value)
		}
		if stuck.Load() {
			// Ops still hang in production; a further attempt proves nothing
			// more.
			return
		}
	}
}

type record struct {
	checkpoint string
	value      any
}

// call runs one op. An op that does not return within timeout is left
// running: production is stuck, and the trace says so.
func call[I, O any](ctx context.Context, invoke Invoke[I, O], in I, timeout time.Duration) (out O, panicked *oracle.Panic, answered bool) {
	type result struct {
		out      O
		panicked *oracle.Panic
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if v := recover(); v != nil {
				r.panicked = &oracle.Panic{Message: fmt.Sprint(v)}
			}
			done <- r
		}()
		r.out = invoke(ctx, in)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.out, r.panicked, true
	case <-timer.C:
		return out, nil, false
	}
}

// Checkpoint names the observation of one op: "a0 seq[1]" for the second op
// that runs alone (before or after the clients) and "a0 client[2] op[0]" for
// the first op of client 2, both in attempt 0. For client -1, index counts
// the ops before and after the clients together.
func Checkpoint(attempt, client, index int) string {
	if client < 0 {
		return fmt.Sprintf("a%d seq[%d]", attempt, index)
	}
	return fmt.Sprintf("a%d client[%d] op[%d]", attempt, client, index)
}

// CheckpointLinearizable is the checkpoint of every linearizability
// violation. It is the same for every failing run, so a failure is stable
// while rapid shrinks it, whichever interleaving showed it.
const CheckpointLinearizable = "linearizable"

// Model is the sequential specification of the system: its initial state and
// what one op returns and leaves behind. Step must not change s; return a new
// state instead. States are compared with go-cmp, unexported fields included.
type Model[S, I, O any] struct {
	Init func() S
	Step func(s S, in I) (next S, out O)
	// Describe formats one op for violation reports. Optional.
	Describe func(in I, out O) string
}

var cmpOpts = []cmp.Option{cmp.Exporter(func(reflect.Type) bool { return true })}

// Check judges a trace recorded by Drive: every attempt must be linearizable
// with respect to m. The first attempt that is not gives the violation, with
// the longest order of ops the model could explain and the ops that could not
// come next.
func Check[S, I, O any](m Model[S, I, O], tr oracle.Trace) oracle.Verdict {
	attempts, v := events[I, O](tr)
	if !v.Pass {
		return v
	}
	for _, evs := range attempts {
		if v := checkAttempt(m, evs); !v.Pass {
			return v
		}
	}
	return oracle.Pass()
}

func events[I, O any](tr oracle.Trace) ([][]Event[I, O], oracle.Verdict) {
	var attempts [][]Event[I, O]
	for _, o := range tr {
		ev, ok := o.Value.(Event[I, O])
		if !ok {
			return nil, oracle.Violation(CheckpointLinearizable, fmt.Sprintf("op %s did not return an output: %#v", o.Checkpoint, o.Value))
		}
		for len(attempts) <= ev.Attempt {
			attempts = append(attempts, nil)
		}
		attempts[ev.Attempt] = append(attempts[ev.Attempt], ev)
	}
	return attempts, oracle.Pass()
}

func checkAttempt[S, I, O any](m Model[S, I, O], evs []Event[I, O]) oracle.Verdict {
	ops := make([]porcupine.Operation, len(evs))
	for i, ev := range evs {
		ops[i] = porcupine.Operation{ClientId: ev.Client + 1, Input: ev.Input, Output: ev.Output, Call: ev.Call, Return: ev.Return}
	}
	pm := porcupine.Model{
		Init: func() any { return m.Init() },
		Step: func(state, input, output any) (bool, any) {
			next, want := m.Step(state.(S), input.(I))
			return cmp.Equal(want, output, cmpOpts...), next
		},
		Equal: func(a, b any) bool { return cmp.Equal(a, b, cmpOpts...) },
	}
	res, info := porcupine.CheckOperationsVerbose(pm, ops, 0)
	if res == porcupine.Ok {
		return oracle.Pass()
	}
	return oracle.Violation(CheckpointLinearizable, explain(m, evs, longest(info)))
}

// longest returns the longest partial linearization porcupine found, as
// indexes into the attempt's events.
func longest(info porcupine.LinearizationInfo) []int {
	var best []int
	for _, partition := range info.PartialLinearizations() {
		for _, lin := range partition {
			if len(lin) > len(best) {
				best = lin
			}
		}
	}
	return best
}

func explain[S, I, O any](m Model[S, I, O], evs []Event[I, O], lin []int) string {
	describe := func(in I, out O) string {
		if m.Describe != nil {
			return m.Describe(in, out)
		}
		return fmt.Sprintf("%+v → %+v", in, out)
	}
	who := func(ev Event[I, O]) string {
		if ev.Client < 0 {
			return "seq"
		}
		return fmt.Sprintf("client %d", ev.Client)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "attempt %d is not linearizable: no order of its ops that respects real time gives the observed outputs.\n", evs[0].Attempt)
	b.WriteString("observed (by call time, [call, return] on the logical clock):\n")
	order := make([]int, len(evs))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return evs[order[a]].Call < evs[order[b]].Call })
	for _, i := range order {
		ev := evs[i]
		fmt.Fprintf(&b, "  [%3d,%3d] %-8s %s\n", ev.Call, ev.Return, who(ev), describe(ev.Input, ev.Output))
	}

	state := m.Init()
	fmt.Fprintf(&b, "longest order the model explains (%d of %d ops):\n", len(lin), len(evs))
	done := map[int]bool{}
	for _, i := range lin {
		var out O
		state, out = m.Step(state, evs[i].Input)
		done[i] = true
		fmt.Fprintf(&b, "  %-8s %s\n", who(evs[i]), describe(evs[i].Input, out))
	}

	// The ops that could come next: not yet placed, and called before every
	// other remaining op returned.
	minReturn := int64(-1)
	for i, ev := range evs {
		if !done[i] && (minReturn < 0 || ev.Return < minReturn) {
			minReturn = ev.Return
		}
	}
	b.WriteString("none of the ops that could come next matches the model (-want +got):\n")
	var next []int
	for i, ev := range evs {
		if !done[i] && ev.Call < minReturn {
			next = append(next, i)
		}
	}
	slices.SortFunc(next, func(a, b int) int { return int(evs[a].Call - evs[b].Call) })
	for _, i := range next {
		_, want := m.Step(state, evs[i].Input)
		fmt.Fprintf(&b, "  %s %s\n", who(evs[i]), describe(evs[i].Input, evs[i].Output))
		for _, line := range strings.Split(strings.TrimRight(cmp.Diff(want, evs[i].Output, cmpOpts...), "\n"), "\n") {
			fmt.Fprintf(&b, "    %s\n", line)
		}
	}
	return b.String()
}

// SetOutput returns a Calibration.Corrupt function that replaces the output
// of the op recorded at checkpoint. If the trace has no event there it is
// returned unchanged, which fails the calibration.
func SetOutput[I, O any](checkpoint string, out O) func(oracle.Trace) oracle.Trace {
	return func(tr oracle.Trace) oracle.Trace {
		got := slices.Clone(tr)
		for i, o := range got {
			if ev, ok := o.Value.(Event[I, O]); ok && o.Checkpoint == checkpoint {
				ev.Output = out
				got[i].Value = ev
				return got
			}
		}
		return got
	}
}
