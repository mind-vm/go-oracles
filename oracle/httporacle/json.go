package httporacle

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Masked replaces a masked value in an observation.
const Masked = "<masked>"

// JSON turns a Go value into the generic JSON form that observed bodies
// have (map[string]any, []any, float64, string, bool, nil), so a model can
// write its expected body as a typed struct. It panics if v does not marshal.
func JSON(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("httporacle.JSON: %v", err))
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		panic(fmt.Sprintf("httporacle.JSON: %v", err))
	}
	return out
}

// mapStrings returns a copy of a generic JSON value with f applied to every
// string, object keys excluded.
func mapStrings(v any, f func(string) string) any {
	switch v := v.(type) {
	case string:
		return f(v)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[k] = mapStrings(e, f)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = mapStrings(e, f)
		}
		return out
	default:
		return v
	}
}

// parsePointer splits a JSON pointer (RFC 6901). A segment "*" matches every
// element of an array or every member of an object.
func parsePointer(p string) ([]string, error) {
	if p == "" {
		return nil, nil
	}
	if !strings.HasPrefix(p, "/") {
		return nil, fmt.Errorf("JSON pointer %q must start with /", p)
	}
	segs := strings.Split(p[1:], "/")
	for i, s := range segs {
		segs[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}
	return segs, nil
}

// lookup returns the value at pointer p, without wildcards.
func lookup(v any, p string) (any, bool) {
	segs, err := parsePointer(p)
	if err != nil {
		return nil, false
	}
	for _, s := range segs {
		switch c := v.(type) {
		case map[string]any:
			e, ok := c[s]
			if !ok {
				return nil, false
			}
			v = e
		case []any:
			i, err := strconv.Atoi(s)
			if err != nil || i < 0 || i >= len(c) {
				return nil, false
			}
			v = c[i]
		default:
			return nil, false
		}
	}
	return v, true
}

// update applies f to every value the pointer selects in place. A path that
// does not exist is left alone: absence is itself an observation.
func update(v any, segs []string, f func(any) any) any {
	if len(segs) == 0 {
		return f(v)
	}
	s, rest := segs[0], segs[1:]
	switch c := v.(type) {
	case map[string]any:
		if s == "*" {
			for k, e := range c {
				c[k] = update(e, rest, f)
			}
		} else if e, ok := c[s]; ok {
			c[s] = update(e, rest, f)
		}
	case []any:
		if s == "*" {
			for i, e := range c {
				c[i] = update(e, rest, f)
			}
		} else if i, err := strconv.Atoi(s); err == nil && i >= 0 && i < len(c) {
			c[i] = update(c[i], rest, f)
		}
	}
	return v
}

// canonical is a total order key for generic JSON values: their encoding,
// which sorts object keys.
func canonical(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	return string(b)
}

func sortCanonical(xs []any) {
	slices.SortStableFunc(xs, func(a, b any) int { return cmp.Compare(canonical(a), canonical(b)) })
}

func sortByLenDesc(xs []string) {
	slices.SortStableFunc(xs, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
}

func replaceAll(s, old, new string) string { return strings.ReplaceAll(s, old, new) }
