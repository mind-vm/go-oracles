package httporacle

import (
	"fmt"

	"github.com/mind-vm/go-oracles/oracle"
)

// AsMultiset returns a trace transform for the check: in every Response, the
// arrays at the given body pointers are put in a canonical order. Applied to
// both the expected and the observed trace, it compares lists whose order the
// contract leaves free as multisets:
//
//	unordered := httporacle.AsMultiset("/items")
//	return oracle.DiffTrace(unordered(want), unordered(tr))
//
// It works on copies; the traces passed in are not changed.
func AsMultiset(pointers ...string) func(oracle.Trace) oracle.Trace {
	parsed := make([][]string, len(pointers))
	for i, p := range pointers {
		segs, err := parsePointer(p)
		if err != nil {
			panic(fmt.Sprintf("httporacle.AsMultiset: %v", err))
		}
		parsed[i] = segs
	}
	return func(tr oracle.Trace) oracle.Trace {
		out := make(oracle.Trace, len(tr))
		for i, o := range tr {
			out[i] = o
			resp, ok := o.Value.(Response)
			if !ok {
				continue
			}
			body := mapStrings(resp.Body, func(s string) string { return s }) // deep copy
			for _, segs := range parsed {
				body = update(body, segs, func(v any) any {
					if xs, ok := v.([]any); ok {
						sortCanonical(xs)
					}
					return v
				})
			}
			resp.Body = body
			out[i].Value = resp
		}
		return out
	}
}

// SetStatusAt returns a Calibration.Corrupt function that changes the status
// of the response at checkpoint.
func SetStatusAt(checkpoint string, status int) func(oracle.Trace) oracle.Trace {
	return func(tr oracle.Trace) oracle.Trace {
		for i := range tr {
			if tr[i].Checkpoint != checkpoint {
				continue
			}
			if resp, ok := tr[i].Value.(Response); ok {
				resp.Status = status
				tr[i].Value = resp
				return tr
			}
		}
		return tr
	}
}
