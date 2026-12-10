package oracle

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"regexp"
	"time"

	"pgregory.net/rapid"
)

// Property is one oracle: a law, the histories it is judged on, an
// independent model, a driver for the real entry point, and the check.
// H is the history, P the plan, E the expected result.
type Property[H, P, E any] struct {
	// ID is stable, such as "orders.cancel-is-final". It names the subtest,
	// the replay line and the ORACLE_VIOLATION marker.
	ID  string
	Law Law
	// Owns lists the production packages or functions this oracle judges,
	// such as "example.com/app/internal/orders" or
	// "example.com/app/internal/orders.(*Service).Cancel". The gap check
	// mutates only these.
	Owns []string

	Histories Histories[H]
	// Resolve turns a history into the plan of concrete actions. Optional
	// when H and P are the same type.
	Resolve func(H) P

	// Model derives the expected result from the plan alone. It must be
	// pure and must not use the owned code (ORC-002).
	Model func(P) E
	// Driver runs the plan against the real entry point and records what it
	// sees. It returns nothing, so it cannot judge.
	Driver func(ctx context.Context, p P, rec *Recorder)
	// Check compares the trace with the model's result. Only the check
	// reports a violation.
	Check func(p P, want E, tr Trace) Verdict

	// States are the declared states the laws depend on. Each must be
	// entered by a constructed history (ORC-015).
	States []string
	// Measured states are counted but not required.
	Measured     []string
	Calibrations []Calibration[P]
	Bounds       Bounds
}

// Histories are the sources of histories a property is judged on.
type Histories[H any] struct {
	// Generated draws histories for the random campaign and for one
	// campaign per seed, with shrinking.
	Generated *rapid.Generator[H]
	// Seeds gives one reproducible campaign each. Requires Generated; 0 is
	// not a seed (rapid reads it as "random").
	Seeds []uint64
	// Fixed are named regressions.
	Fixed map[string]H
	// Constructed histories are built to enter declared states.
	Constructed map[string]Constructed[H]
	// Enumerated runs every history of a bounded space, without shrinking.
	Enumerated iter.Seq[H]
}

// Constructed is a history built to enter declared states.
type Constructed[H any] struct {
	History H
	Enters  []string
}

// Calibration is a named wrong answer that the law must reject (ORC-006).
// Exactly one of Corrupt and Driver is set.
type Calibration[P any] struct {
	Name string
	// Law is the ID of the property that must reject the wrong answer.
	Law string
	// History names a fixed or constructed history of the property.
	History string
	// Corrupt returns a falsified copy of the real trace (variant A).
	Corrupt func(Trace) Trace
	// Driver is a mutant driver, such as production configured wrongly
	// (variant B).
	Driver func(ctx context.Context, p P, rec *Recorder)
}

// Bounds limit a property's runs.
type Bounds struct {
	// Timeout per history; 30 seconds when zero.
	Timeout time.Duration
	// WorkRatio is the gap check's bound on a mutant's extra work: a mutant
	// whose work is more than WorkRatio times the original's is killed.
	// Zero means the default; otherwise at least 1.
	WorkRatio float64
	// Retries is how often a generated history that kept the law is run
	// again, once a campaign has seen a failure, before it counts as
	// passing. Set it when a failure depends on scheduling, such as for
	// concurrent histories (package linearize): rapid then keeps the failure
	// while it shrinks instead of reporting a flaky test. Zero means none.
	Retries int
}

const defaultTimeout = 30 * time.Second

func (b Bounds) timeout() time.Duration {
	if b.Timeout == 0 {
		return defaultTimeout
	}
	return b.Timeout
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// validate checks the property's registration rules. It reports every
// problem, not only the first.
func (p *Property[H, P, E]) validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if !idPattern.MatchString(p.ID) {
		bad("ID %q must match %s", p.ID, idPattern)
	}

	// ORC-001: a law names its statement, authority and limits.
	if p.Law.Statement == "" {
		bad("Law.Statement is empty (ORC-001)")
	}
	if p.Law.Authority == "" {
		bad("Law.Authority is empty (ORC-001)")
	}
	if len(p.Law.Limits) == 0 {
		bad("Law.Limits is empty: say what the law does not establish (ORC-001)")
	}
	for i, l := range p.Law.Limits {
		if l == "" {
			bad("Law.Limits[%d] is empty", i)
		}
	}
	switch p.Law.Status {
	case Adopted, Observed, Open:
	default:
		bad("Law.Status %q is not adopted, observed or open", p.Law.Status)
	}

	if len(p.Owns) == 0 {
		bad("Owns is empty: name the production code this oracle judges")
	}
	for i, o := range p.Owns {
		if o == "" {
			bad("Owns[%d] is empty", i)
		}
	}

	if p.Model == nil {
		bad("Model is nil")
	}
	if p.Driver == nil {
		bad("Driver is nil")
	}
	if p.Check == nil {
		bad("Check is nil")
	}
	if p.Resolve == nil && reflect.TypeFor[H]() != reflect.TypeFor[P]() {
		bad("Resolve is nil, but history %v and plan %v are different types", reflect.TypeFor[H](), reflect.TypeFor[P]())
	}

	hs := p.Histories
	if hs.Generated == nil && len(hs.Fixed) == 0 && len(hs.Constructed) == 0 && hs.Enumerated == nil {
		bad("Histories has no source")
	}
	if len(hs.Seeds) > 0 && hs.Generated == nil {
		bad("Histories.Seeds needs Histories.Generated")
	}
	seen := map[uint64]bool{}
	for _, s := range hs.Seeds {
		if s == 0 {
			bad("Histories.Seeds contains 0, which rapid reads as a random seed")
		}
		if seen[s] {
			bad("Histories.Seeds contains %d twice", s)
		}
		seen[s] = true
	}

	names := map[string]string{}
	for name := range hs.Fixed {
		if name == "" {
			bad("Histories.Fixed has an empty name")
		}
		names[name] = "fixed"
	}

	declared := map[string]bool{}
	for _, s := range p.States {
		if s == "" {
			bad("States has an empty name")
		}
		if declared[s] {
			bad("state %q is declared twice", s)
		}
		declared[s] = true
	}
	for _, s := range p.Measured {
		if declared[s] {
			bad("state %q is both in States and in Measured", s)
		}
	}

	entered := map[string]bool{}
	for name, c := range hs.Constructed {
		if name == "" {
			bad("Histories.Constructed has an empty name")
		}
		if names[name] != "" {
			bad("history name %q is both fixed and constructed", name)
		}
		names[name] = "constructed"
		if len(c.Enters) == 0 {
			bad("constructed history %q enters no state", name)
		}
		for _, s := range c.Enters {
			if !declared[s] {
				bad("constructed history %q enters %q, which is not in States", name, s)
			}
			entered[s] = true
		}
	}
	// ORC-015: every declared state is entered by a constructed history.
	for _, s := range p.States {
		if !entered[s] {
			bad("state %q is entered by no constructed history (ORC-015)", s)
		}
	}

	calNames := map[string]bool{}
	for i, c := range p.Calibrations {
		label := fmt.Sprintf("Calibrations[%d] %q", i, c.Name)
		if c.Name == "" {
			bad("Calibrations[%d] has no name", i)
		}
		if calNames[c.Name] {
			bad("%s: name used twice", label)
		}
		calNames[c.Name] = true
		if c.Law != p.ID {
			bad("%s: Law %q is not this property's ID %q", label, c.Law, p.ID)
		}
		if names[c.History] == "" {
			bad("%s: History %q is no fixed or constructed history", label, c.History)
		}
		if (c.Corrupt == nil) == (c.Driver == nil) {
			bad("%s: set exactly one of Corrupt and Driver", label)
		}
	}

	if p.Bounds.Timeout < 0 {
		bad("Bounds.Timeout is negative")
	}
	if p.Bounds.WorkRatio != 0 && p.Bounds.WorkRatio < 1 {
		bad("Bounds.WorkRatio %v is below 1", p.Bounds.WorkRatio)
	}
	if p.Bounds.Retries < 0 {
		bad("Bounds.Retries %d is negative", p.Bounds.Retries)
	}

	return errors.Join(errs...)
}
