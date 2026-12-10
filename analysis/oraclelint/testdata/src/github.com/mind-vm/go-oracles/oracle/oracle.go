// Package oracle is a stub of the real package for the analyzer's tests.
package oracle

import "context"

type LawStatus string

const Adopted LawStatus = "adopted"

type Law struct {
	Statement, Authority string
	Limits               []string
	Status               LawStatus
}

type Observation struct {
	Checkpoint string
	Value      any
}

type Trace []Observation

type Verdict struct{ Pass bool }

type Recorder struct{}

func (r *Recorder) Observe(checkpoint string, v any) {}

type Histories[H any] struct{ Fixed map[string]H }

type Property[H, P, E any] struct {
	ID        string
	Law       Law
	Owns      []string
	Histories Histories[H]
	Resolve   func(H) P
	Model     func(P) E
	Driver    func(ctx context.Context, p P, rec *Recorder)
	Check     func(p P, want E, tr Trace) Verdict
	States    []string
	Measured  []string
}

func Run[H, P, E any](t any, p Property[H, P, E]) {}
