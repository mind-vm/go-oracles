package wallet_test

import (
	"context"
	"errors"
	"testing"

	"pgregory.net/rapid"

	wallet "github.com/mind-vm/go-oracles/examples/quickstart"
	"github.com/mind-vm/go-oracles/oracle"
)

// Law wallet.never-negative
//
// For every sequence of deposits, withdrawals and balance reads, a positive
// amount moves the balance by exactly that amount, a withdrawal that would
// take the balance below zero is refused, a non-positive amount is refused,
// and every answer carries the balance after the op (a refusal leaves it
// unchanged).
//
// Authority: examples/quickstart/README.md, "Contract".
// Limits: one client at a time (concurrent calls are not judged); no
// overflow; no currencies.
//
// Model: model (model_wallet_test.go) keeps the balance as an int; the
// driver observes one Result per op.
func TestOracle(t *testing.T) {
	oracle.Run(t, oracle.Property[[]Op, []Op, oracle.Trace]{
		ID: "wallet.never-negative",
		Law: oracle.Law{
			Statement: "For every op sequence the balance moves by exactly each positive amount, never goes below zero, refused ops change nothing, and every answer carries the balance.",
			Authority: "examples/quickstart/README.md#contract",
			Limits:    []string{"one client at a time", "no overflow", "no currencies"},
			Status:    oracle.Adopted,
		},
		Owns: []string{"github.com/mind-vm/go-oracles/examples/quickstart"},
		Histories: oracle.Histories[[]Op]{
			Generated: genHistory(),
			Seeds:     []uint64{1, 2, 3},
			Constructed: map[string]oracle.Constructed[[]Op]{
				"overdraw": {
					History: []Op{{"deposit", 5}, {"withdraw", 6}, {"balance", 0}},
					Enters:  []string{"wallet.withdraw.insufficient"},
				},
				"zero-amount": {
					History: []Op{{"deposit", 3}, {"deposit", 0}, {"withdraw", -1}},
					Enters:  []string{"wallet.amount.invalid"},
				},
			},
		},
		States: []string{"wallet.withdraw.insufficient", "wallet.amount.invalid"},
		Model:  model,
		Driver: drive,
		Check: func(_ []Op, want oracle.Trace, tr oracle.Trace) oracle.Verdict {
			return oracle.DiffTrace(want, tr)
		},
		Calibrations: []oracle.Calibration[[]Op]{{
			Name: "overdraw succeeds", Law: "wallet.never-negative", History: "overdraw",
			Corrupt: oracle.ReplaceAt("op[1] withdraw", Result{Code: "ok", Balance: -1}),
		}},
	})
}

func genHistory() *rapid.Generator[[]Op] {
	op := rapid.Custom(func(t *rapid.T) Op {
		return Op{
			Kind:   rapid.SampledFrom([]string{"deposit", "withdraw", "balance"}).Draw(t, "kind"),
			Amount: rapid.IntRange(-1, 5).Draw(t, "amount"),
		}
	})
	return rapid.SliceOfN(op, 1, 20)
}

// drive runs the plan against a fresh wallet and only records what it sees.
func drive(_ context.Context, p []Op, rec *oracle.Recorder) {
	w := wallet.New()
	for i, op := range p {
		var balance int
		var err error
		switch op.Kind {
		case "deposit":
			balance, err = w.Deposit(op.Amount)
		case "withdraw":
			balance, err = w.Withdraw(op.Amount)
		case "balance":
			balance = w.Balance()
		}
		rec.Observe(checkpoint(i, op), result(balance, err))
	}
}

// result maps production's answer to the observation.
func result(balance int, err error) Result {
	switch {
	case err == nil:
		return Result{Code: "ok", Balance: balance}
	case errors.Is(err, wallet.ErrInvalidAmount):
		return Result{Code: "invalid_amount", Balance: balance}
	case errors.Is(err, wallet.ErrInsufficientFunds):
		return Result{Code: "insufficient_funds", Balance: balance}
	default:
		return Result{Code: "error: " + err.Error()}
	}
}
