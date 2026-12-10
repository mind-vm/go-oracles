package wallet_test

import (
	"fmt"

	"github.com/mind-vm/go-oracles/oracle"
)

// Op is one call of a history.
type Op struct {
	Kind   string // deposit | withdraw | balance
	Amount int    // unused by balance
}

// Result is the public answer to one op. Every answer carries the balance
// after the op, also a refusal.
type Result struct {
	Code    string // ok | invalid_amount | insufficient_funds
	Balance int
}

// checkpoint names the observation of op i.
func checkpoint(i int, op Op) string { return fmt.Sprintf("op[%d] %s", i, op.Kind) }

// model is the law as a few lines of arithmetic, written from the law and
// not from wallet.go: a positive amount moves the balance, a withdrawal that
// would go below zero is refused, and a refused op changes nothing.
func model(p []Op) oracle.Trace {
	balance := 0
	var out oracle.Trace
	for i, op := range p {
		var r Result
		switch {
		case op.Kind == "balance":
			r = Result{Code: "ok", Balance: balance}
		case op.Amount <= 0:
			r = Result{Code: "invalid_amount", Balance: balance}
		case op.Kind == "deposit":
			balance += op.Amount
			r = Result{Code: "ok", Balance: balance}
		case op.Amount > balance:
			r = Result{Code: "insufficient_funds", Balance: balance}
		default:
			balance -= op.Amount
			r = Result{Code: "ok", Balance: balance}
		}
		out = append(out, oracle.Observation{Checkpoint: checkpoint(i, op), Value: r})
	}
	return out
}
