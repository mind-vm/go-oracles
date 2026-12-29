package oracle

import (
	"fmt"
	"reflect"
	"sync"
)

// Observation is one recorded public fact at the checkpoint where the
// contract owes it.
type Observation struct {
	Checkpoint string
	Value      any
}

// Trace is the ordered list of observations of one history.
type Trace []Observation

// ErrorValue is how ObserveErr records a non-nil error: its message as data.
type ErrorValue struct {
	Message string
}

// DataError reports an observed value that is not plain data.
type DataError struct {
	Checkpoint string
	Path       string
	Reason     string
}

func (e *DataError) Error() string {
	where := e.Checkpoint
	if e.Path != "" {
		where += " at " + e.Path
	}
	return fmt.Sprintf("observation %s is not plain data: %s (observe values, not production objects: copy the fields you need into a struct, format times, use ObserveErr for errors)", where, e.Reason)
}

// Recorder collects the observations of one driver run. It is safe for
// concurrent use.
type Recorder struct {
	mu    sync.Mutex
	trace Trace
	err   error
}

// Observe records a public fact. v must be plain data: booleans, numbers,
// strings, and arrays, slices, maps, structs with exported fields and
// interfaces made of them. Pointers, functions, channels and structs with
// unexported fields are rejected, so an observation can never alias
// production state. The value is deep-copied when recorded.
func (r *Recorder) Observe(checkpoint string, v any) {
	copied, err := copyData(reflect.ValueOf(v), "", 0)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		if r.err == nil {
			de := err.(*DataError)
			de.Checkpoint = fmt.Sprintf("%q", checkpoint)
			r.err = de
		}
		return
	}
	var value any
	if copied.IsValid() {
		value = copied.Interface()
	}
	r.trace = append(r.trace, Observation{Checkpoint: checkpoint, Value: value})
}

// ObserveErr records an error from production as an observation, not as a
// test failure: nil for no error, otherwise ErrorValue{Message: err.Error()}.
func (r *Recorder) ObserveErr(checkpoint string, err error) {
	if err == nil {
		r.Observe(checkpoint, nil)
		return
	}
	r.Observe(checkpoint, ErrorValue{Message: err.Error()})
}

// Panic is how Guard records a panic of production: its message as data.
type Panic struct {
	Message string
}

// Guard calls f, the call of one production entry point. If f panics, the
// panic is recorded at checkpoint as Panic{Message} instead of ending the
// driver, so the check can judge it against the law like any other answer,
// and Guard returns false. A driver should stop its plan then: production
// state after a panic is unknown.
func (r *Recorder) Guard(checkpoint string, f func()) (ok bool) {
	defer func() {
		if x := recover(); x != nil {
			r.Observe(checkpoint, Panic{Message: fmt.Sprint(x)})
			ok = false
		}
	}()
	f()
	return true
}

// Trace returns a copy of what has been recorded so far and the first error,
// such as a value that is not plain data. Run reads it after the driver
// returns; tests of driver helpers read it to look at their recording.
func (r *Recorder) Trace() (Trace, error) { return r.result() }

func (r *Recorder) result() (Trace, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append(Trace(nil), r.trace...), r.err
}

const maxDataDepth = 64

// copyData checks that v is plain data and returns a deep copy of it.
func copyData(v reflect.Value, path string, depth int) (reflect.Value, error) {
	if !v.IsValid() {
		return v, nil
	}
	if depth > maxDataDepth {
		return v, &DataError{Path: path, Reason: "nested too deeply (cycle?)"}
	}
	t := v.Type()
	switch v.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		out := reflect.New(t).Elem()
		out.Set(v)
		return out, nil
	case reflect.Array:
		out := reflect.New(t).Elem()
		for i := 0; i < v.Len(); i++ {
			e, err := copyData(v.Index(i), fmt.Sprintf("%s[%d]", path, i), depth+1)
			if err != nil {
				return v, err
			}
			out.Index(i).Set(e)
		}
		return out, nil
	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(t), nil
		}
		out := reflect.MakeSlice(t, v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			e, err := copyData(v.Index(i), fmt.Sprintf("%s[%d]", path, i), depth+1)
			if err != nil {
				return v, err
			}
			out.Index(i).Set(e)
		}
		return out, nil
	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(t), nil
		}
		out := reflect.MakeMapWithSize(t, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			kp := fmt.Sprintf("%s[%v]", path, iter.Key())
			k, err := copyData(iter.Key(), kp, depth+1)
			if err != nil {
				return v, err
			}
			e, err := copyData(iter.Value(), kp, depth+1)
			if err != nil {
				return v, err
			}
			out.SetMapIndex(k, e)
		}
		return out, nil
	case reflect.Struct:
		out := reflect.New(t).Elem()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			fp := path + "." + f.Name
			if !f.IsExported() {
				return v, &DataError{Path: fp, Reason: fmt.Sprintf("%s has unexported fields", t)}
			}
			e, err := copyData(v.Field(i), fp, depth+1)
			if err != nil {
				return v, err
			}
			out.Field(i).Set(e)
		}
		return out, nil
	case reflect.Interface:
		out := reflect.New(t).Elem()
		if v.IsNil() {
			return out, nil
		}
		e, err := copyData(v.Elem(), path, depth+1)
		if err != nil {
			return v, err
		}
		out.Set(e)
		return out, nil
	default:
		return v, &DataError{Path: path, Reason: fmt.Sprintf("a %s (%s) is not data", v.Kind(), t)}
	}
}

func cloneTrace(tr Trace) Trace {
	out := make(Trace, len(tr))
	for i, o := range tr {
		// Values in a trace were copied by Observe, so copying again cannot fail.
		c, _ := copyData(reflect.ValueOf(o.Value), "", 0)
		var value any
		if c.IsValid() {
			value = c.Interface()
		}
		out[i] = Observation{Checkpoint: o.Checkpoint, Value: value}
	}
	return out
}
