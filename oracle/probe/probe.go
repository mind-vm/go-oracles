// Package probe marks declared states in production code, so an oracle can
// prove that its constructed histories reach them (ORC-015):
//
//	if o.Status == StatusCancelled {
//		probe.Hit("orders.cancel.already-cancelled")
//		return ErrConflict
//	}
//
// Without the build tag oracleprobe, Hit is an empty function that the
// compiler removes: production pays nothing. Under the tag
// (go test -tags oracleprobe), oracle.Run records the hits of each history
// and fails a constructed history that does not enter its states. The gap
// check builds with the tag and never mutates a probe.
//
// The package has no dependencies, so production may import it.
package probe

// Collect runs f and returns the distinct states hit during it, in the order
// first hit. Without the oracleprobe tag it runs f and returns nil.
// Collections do not nest; the caller serializes them.
func Collect(f func()) []string { return collect(f) }
