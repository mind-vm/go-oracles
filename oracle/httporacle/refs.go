package httporacle

import (
	"fmt"
	"regexp"
	"sync"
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
}

func NewRefs() *Refs {
	return &Refs{ids: map[string]string{}, syms: map[string]string{}}
}

// Bind binds symbol to id. Rebinding a symbol, or binding an id to a second
// symbol, panics: a plan must give every resource one name.
func (r *Refs) Bind(symbol, id string) {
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
// that an id that contains another is replaced whole.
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
		s = replaceAll(s, id, r.syms[id])
	}
	return s
}
