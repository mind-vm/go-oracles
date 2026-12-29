//go:build oracleprobe

package probe

import "sync"

// Enabled reports whether the binary is built with the oracleprobe tag.
const Enabled = true

var (
	mu     sync.Mutex
	active bool
	seen   map[string]bool
	order  []string
)

// Hit marks the state name as entered.
func Hit(name string) {
	mu.Lock()
	defer mu.Unlock()
	if active && !seen[name] {
		seen[name] = true
		order = append(order, name)
	}
}

func collect(f func()) []string {
	mu.Lock()
	active, seen, order = true, map[string]bool{}, nil
	mu.Unlock()
	defer func() {
		mu.Lock()
		active = false
		mu.Unlock()
	}()
	f()
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), order...)
}
