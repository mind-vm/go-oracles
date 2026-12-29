// Package oracle is the core of go-oracles: oracle-based testing for Go,
// following the method of TanStack Oracles.
//
// An oracle states a promised behavior as a Law (statement, authority,
// limits), generates histories with rapid, derives the expected result from an
// independent Model, runs the real implementation through a Driver that only
// records Observations, and lets the Check alone decide whether the trace
// violates the law. Calibrations prove that the check rejects known wrong
// answers.
//
// The terms follow the TanStack Oracles glossary. A step-by-step guide is in
// docs/guide.md of the repository, https://github.com/mind-vm/go-oracles.
package oracle

// LawStatus says whether a law may produce expected results.
type LawStatus string

const (
	// Adopted: the authority exists and has approved the law. Only adopted
	// laws run.
	Adopted LawStatus = "adopted"
	// Observed: production does it, but nobody has decided that it should.
	Observed LawStatus = "observed"
	// Open: a question for the owner.
	Open LawStatus = "open"
)

// Law is a promised behavior and where the promise comes from.
type Law struct {
	// Statement says the promise so that a reader could predict an
	// observation without reading the production code.
	Statement string
	// Authority names the contract document and section, or the decision
	// (who, when). Production output is evidence, never authority.
	Authority string
	// Limits lists what this law does not establish.
	Limits []string
	// Status must be Adopted for the property to run.
	Status LawStatus
}
