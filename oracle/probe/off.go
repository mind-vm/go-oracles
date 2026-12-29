//go:build !oracleprobe

package probe

// Enabled reports whether the binary is built with the oracleprobe tag.
const Enabled = false

// Hit marks the state name as entered. Without the oracleprobe tag it does
// nothing.
func Hit(name string) {}

func collect(f func()) []string {
	f()
	return nil
}
