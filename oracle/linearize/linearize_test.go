package linearize

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mind-vm/go-oracles/oracle"
)

// The model: a counter where "inc" returns the new value and "get" the
// current one.
var counterModel = Model[int, string, int]{
	Init: func() int { return 0 },
	Step: func(s int, in string) (int, int) {
		if in == "inc" {
			return s + 1, s + 1
		}
		return s, s
	},
}

type counter interface{ do(op string) int }

type lockedCounter struct {
	mu sync.Mutex
	v  int
}

func (c *lockedCounter) do(op string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if op == "inc" {
		c.v++
	}
	return c.v
}

// racyCounter reads, waits like a slow store would, and writes back, so two
// increments at once can both return the same value.
type racyCounter struct {
	mu sync.Mutex
	v  int
}

func (c *racyCounter) do(op string) int {
	c.mu.Lock()
	v := c.v
	c.mu.Unlock()
	if op != "inc" {
		return v
	}
	time.Sleep(50 * time.Microsecond)
	c.mu.Lock()
	c.v = v + 1
	c.mu.Unlock()
	return v + 1
}

func drive(t *testing.T, p Plan[string], attempts int, fresh func() counter) oracle.Trace {
	t.Helper()
	var rec oracle.Recorder
	Drive(context.Background(), &rec, p, Options{Attempts: attempts}, func() Invoke[string, int] {
		c := fresh()
		return func(_ context.Context, in string) int { return c.do(in) }
	})
	tr, err := rec.Trace()
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

var plan = Plan[string]{
	Before:  []string{"inc"},
	Clients: [][]string{{"inc", "get"}, {"inc", "inc"}, {"get", "inc"}},
	After:   []string{"get"},
}

func TestLinearizableCounterPasses(t *testing.T) {
	tr := drive(t, plan, 20, func() counter { return &lockedCounter{} })
	if got, want := len(tr), 20*plan.Len(); got != want {
		t.Fatalf("recorded %d events, want %d", got, want)
	}
	if v := Check(counterModel, tr); !v.Pass {
		t.Fatalf("correct counter rejected:\n%s", v.Diff)
	}
}

func TestLostUpdateIsRejected(t *testing.T) {
	tr := drive(t, plan, 20, func() counter { return &racyCounter{} })
	v := Check(counterModel, tr)
	if v.Pass {
		t.Fatal("lost update not detected in 20 attempts")
	}
	if v.Checkpoint != CheckpointLinearizable {
		t.Errorf("checkpoint %q, want %q", v.Checkpoint, CheckpointLinearizable)
	}
	for _, want := range []string{"is not linearizable", "longest order the model explains", "-want +got"} {
		if !strings.Contains(v.Diff, want) {
			t.Errorf("diff lacks %q:\n%s", want, v.Diff)
		}
	}
	t.Log(v.Diff)
}

func TestCheckpointsAreStable(t *testing.T) {
	a := drive(t, plan, 2, func() counter { return &lockedCounter{} })
	b := drive(t, plan, 2, func() counter { return &lockedCounter{} })
	for i := range a {
		if a[i].Checkpoint != b[i].Checkpoint {
			t.Fatalf("checkpoint #%d differs between runs: %q vs %q", i, a[i].Checkpoint, b[i].Checkpoint)
		}
	}
	want := []string{"a0 seq[0]", "a0 client[0] op[0]", "a0 client[0] op[1]", "a0 client[1] op[0]"}
	for i, w := range want {
		if a[i].Checkpoint != w {
			t.Errorf("checkpoint #%d = %q, want %q", i, a[i].Checkpoint, w)
		}
	}
	if last := a[plan.Len()-1].Checkpoint; last != "a0 seq[1]" {
		t.Errorf("last checkpoint of attempt 0 = %q, want a0 seq[1]", last)
	}
}

func TestRealTimeOrderIsRespected(t *testing.T) {
	// Sequential ops: inc returned 1 before get was called, so get → 0 is a
	// stale read, even though an order exists where get comes first.
	tr := oracle.Trace{
		{Checkpoint: "a0 seq[0]", Value: Event[string, int]{Client: -1, Input: "inc", Output: 1, Call: 1, Return: 2}},
		{Checkpoint: "a0 seq[1]", Value: Event[string, int]{Client: -1, Input: "get", Output: 0, Call: 3, Return: 4}},
	}
	if Check(counterModel, tr).Pass {
		t.Fatal("stale read after a completed inc accepted")
	}
	// The same ops overlapping: get may take effect first.
	tr[1].Value = Event[string, int]{Client: 1, Input: "get", Output: 0, Call: 1, Return: 4}
	if v := Check(counterModel, tr); !v.Pass {
		t.Fatalf("overlapping get rejected:\n%s", v.Diff)
	}
}

func TestPanicIsRecordedAndRejected(t *testing.T) {
	var rec oracle.Recorder
	Drive(context.Background(), &rec, Plan[string]{Before: []string{"inc", "boom"}}, Options{}, func() Invoke[string, int] {
		return func(_ context.Context, in string) int {
			if in == "boom" {
				panic("kaputt")
			}
			return 1
		}
	})
	tr, err := rec.Trace()
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := tr[1].Value.(oracle.Panic); !ok || p.Message != "kaputt" {
		t.Fatalf("panic not recorded: %#v", tr[1].Value)
	}
	v := Check(counterModel, tr)
	if v.Pass || !strings.Contains(v.Diff, "did not return") {
		t.Fatalf("panic accepted: %+v", v)
	}
}

func TestSetOutput(t *testing.T) {
	tr := drive(t, Plan[string]{Before: []string{"inc", "get"}}, 1, func() counter { return &lockedCounter{} })
	bad := SetOutput[string, int]("a0 seq[1]", 7)(tr)
	if Check(counterModel, bad).Pass {
		t.Fatal("corrupted output accepted")
	}
	if !Check(counterModel, tr).Pass {
		t.Fatal("SetOutput changed the original trace")
	}
	same := SetOutput[string, int]("a0 seq[9]", 7)(tr)
	if !Check(counterModel, same).Pass {
		t.Fatal("unknown checkpoint changed the trace")
	}
}

func TestNoAnswerIsRecordedAndRejected(t *testing.T) {
	var rec oracle.Recorder
	block := make(chan struct{})
	defer close(block)
	p := Plan[string]{Before: []string{"inc"}, Clients: [][]string{{"hang", "inc"}, {"inc"}}, After: []string{"get"}}
	Drive(context.Background(), &rec, p, Options{Attempts: 3, Timeout: 20 * time.Millisecond}, func() Invoke[string, int] {
		c := &lockedCounter{}
		return func(_ context.Context, in string) int {
			if in == "hang" {
				<-block
			}
			return c.do(in)
		}
	})
	tr, err := rec.Trace()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, o := range tr {
		got = append(got, o.Checkpoint)
	}
	// The stuck client stops, the plan stops, and so do the attempts.
	want := []string{"a0 seq[0]", "a0 client[0] op[0]", "a0 client[1] op[0]"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("checkpoints %v, want %v", got, want)
	}
	if na, ok := tr[1].Value.(NoAnswer); !ok || na.After != "20ms" {
		t.Fatalf("no answer not recorded: %#v", tr[1].Value)
	}
	if v := Check(counterModel, tr); v.Pass || !strings.Contains(v.Diff, "did not return") {
		t.Fatalf("missing answer accepted: %+v", v)
	}
}
