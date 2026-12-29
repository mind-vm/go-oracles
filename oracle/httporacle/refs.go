package httporacle

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// symbolPattern matches a symbolic reference such as "$order1".
var symbolPattern = regexp.MustCompile(`\$[A-Za-z0-9_]+`)

// Refs maps symbolic references ("$o1") to the IDs production generates, for
// one history. The model works only with symbols; the client translates
// symbols to IDs in requests and IDs back to symbols in observations.
type Refs struct {
	mu    sync.Mutex
	ids   map[string]string // symbol → id
	syms  map[string]string // id → symbol
	order []string          // ids in binding order, for stable replacement
	// numeric holds the ids production returned as JSON numbers.
	numeric map[string]bool
	tokens  int // number of tokens named so far
}

func NewRefs() *Refs {
	return &Refs{ids: map[string]string{}, syms: map[string]string{}, numeric: map[string]bool{}}
}

// Bind binds symbol to id. Rebinding a symbol, or binding an id to a second
// symbol, panics: a plan must give every resource one name.
func (r *Refs) Bind(symbol, id string) { r.bind(symbol, id, false) }

func (r *Refs) bind(symbol, id string, numeric bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !symbolPattern.MatchString(symbol) || symbolPattern.FindString(symbol) != symbol {
		panic(fmt.Sprintf("httporacle: %q is not a symbol like $name", symbol))
	}
	if old, ok := r.ids[symbol]; ok {
		panic(fmt.Sprintf("httporacle: symbol %s is already bound to %q", symbol, old))
	}
	if old, ok := r.syms[id]; ok {
		panic(fmt.Sprintf("httporacle: id %q is already bound to %s", id, old))
	}
	r.ids[symbol] = id
	r.syms[id] = symbol
	r.order = append(r.order, id)
	r.numeric[id] = numeric
}

// value returns what a JSON body sends for the string s: the ID when s is a
// bound symbol, in the JSON type production returned it, otherwise s.
func (r *Refs) value(s string) any {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.ids[s]
	switch {
	case !ok:
		return s
	case r.numeric[id]:
		return json.Number(id)
	}
	return id
}

// token returns the symbol of an opaque value, naming a new one $token<n>.
func (r *Refs) token(value string) string {
	if s, ok := r.Symbol(value); ok {
		return s
	}
	r.mu.Lock()
	r.tokens++
	s := fmt.Sprintf("$token%d", r.tokens)
	r.mu.Unlock()
	r.Bind(s, value)
	return s
}

// ID returns the id bound to symbol.
func (r *Refs) ID(symbol string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.ids[symbol]
	return id, ok
}

// Symbol returns the symbol bound to id.
func (r *Refs) Symbol(id string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.syms[id]
	return s, ok
}

// expand replaces every bound symbol in s by its id. An unbound symbol stays
// as it is, so it names no resource.
func (r *Refs) expand(s string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return symbolPattern.ReplaceAllStringFunc(s, func(sym string) string {
		if id, ok := r.ids[sym]; ok {
			return id
		}
		return sym
	})
}

// symbolize replaces bound ids inside s by their symbols, longest id first so
// that an id that contains another is replaced whole. An id next to a letter
// or a digit is part of something else ("1" in "10") and stays.
func (r *Refs) symbolize(s string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.syms[s]; ok {
		return id
	}
	ids := append([]string(nil), r.order...)
	sortByLenDesc(ids)
	for _, id := range ids {
		if id == "" {
			continue
		}
		s = replaceWhole(s, id, r.syms[id])
	}
	return s
}

// replaceWhole replaces old in s where no letter or digit touches it.
func replaceWhole(s, old, new string) string {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	var b strings.Builder
	for from := 0; ; {
		i := strings.Index(s[from:], old)
		if i < 0 {
			b.WriteString(s[from:])
			return b.String()
		}
		start, end := from+i, from+i+len(old)
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if word(before) || word(after) {
			// Go on one byte later: the next match may overlap this one.
			b.WriteString(s[from : start+1])
			from = start + 1
			continue
		}
		b.WriteString(s[from:start])
		b.WriteString(new)
		from = end
	}
}
