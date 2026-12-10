package oracle

import (
	"fmt"
	"reflect"

	"github.com/google/go-cmp/cmp"
)

// Verdict is the check's judgment of one history. Only the check reports a
// violation; the zero Verdict is neither pass nor a valid violation.
type Verdict struct {
	Pass       bool
	Checkpoint string
	Diff       string
}

// Pass is the verdict for a trace that keeps the law.
func Pass() Verdict { return Verdict{Pass: true} }

// Violation is the verdict for a trace that breaks the law at checkpoint.
func Violation(checkpoint, diff string) Verdict {
	return Verdict{Checkpoint: checkpoint, Diff: diff}
}

var cmpOpts = []cmp.Option{cmp.Exporter(func(reflect.Type) bool { return true })}

// Differs compares want and got exactly and returns Pass when they are equal,
// otherwise a violation at checkpoint with a go-cmp diff (-want +got).
// A nil slice and an empty slice are different observations.
func Differs(checkpoint string, want, got any) Verdict {
	if d := cmp.Diff(want, got, cmpOpts...); d != "" {
		return Violation(checkpoint, "(-want +got)\n"+d)
	}
	return Pass()
}

// DiffTrace compares an expected trace with the observed one in order and
// returns the violation at the first checkpoint where they differ.
func DiffTrace(want, got Trace) Verdict {
	for i := 0; i < max(len(want), len(got)); i++ {
		switch {
		case i >= len(got):
			return Violation(want[i].Checkpoint, fmt.Sprintf("missing observation #%d: want %#v", i, want[i].Value))
		case i >= len(want):
			return Violation(got[i].Checkpoint, fmt.Sprintf("unexpected observation #%d: got %#v", i, got[i].Value))
		case want[i].Checkpoint != got[i].Checkpoint:
			return Violation(want[i].Checkpoint, fmt.Sprintf("observation #%d: want checkpoint %q, got %q", i, want[i].Checkpoint, got[i].Checkpoint))
		}
		if v := Differs(want[i].Checkpoint, want[i].Value, got[i].Value); !v.Pass {
			return v
		}
	}
	return Pass()
}

// ReplaceAt returns a Calibration.Corrupt function that replaces the value of
// the first observation at checkpoint with v. If the trace has no such
// checkpoint it is returned unchanged, which fails the calibration.
func ReplaceAt(checkpoint string, v any) func(Trace) Trace {
	return func(tr Trace) Trace {
		for i := range tr {
			if tr[i].Checkpoint == checkpoint {
				tr[i].Value = v
				return tr
			}
		}
		return tr
	}
}
