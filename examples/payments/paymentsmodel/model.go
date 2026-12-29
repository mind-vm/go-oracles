// Package paymentsmodel is the independent model of the payments oracle. It
// must not import the payments package (ORC-002): it states the law as a
// sequential simulation, and linearize.Check finds out whether some order of
// the concurrent requests explains what production did.
package paymentsmodel

import (
	"fmt"
	"maps"
	"slices"

	"github.com/mind-vm/go-oracles/oracle/linearize"
)

// DeclineAbove is what the test gateway declines: any amount above it. It is
// part of the world the law assumes, not of the service.
const DeclineAbove = 999

// Op is one request: a payment, or a look at the charges the gateway made.
type Op struct {
	Kind   string // pay | charges
	Key    string // idempotency key, pay only
	Order  string
	Amount int
}

// History is what is generated: payments before the concurrent part, and
// each client's payments.
type History struct {
	Before  []Op
	Clients [][]Op
}

// Plan is the history with the gateway's charges read at the end.
type Plan = linearize.Plan[Op]

// Resolve appends the charges read, so every history ends with the external
// effect the law is about.
func Resolve(h History) Plan {
	return Plan{Before: h.Before, Clients: h.Clients, After: []Op{{Kind: "charges"}}}
}

// Result is the observable outcome of one op.
type Result struct {
	Code     string // ok | invalid_amount | key_reused | already_paid | declined
	Order    string
	Amount   int
	ChargeID string
	Charges  []string // charges only: "order:amount", sorted
}

type stored struct {
	Order  string
	Amount int
	Result Result
}

// State is what the law remembers: the result of every key that reached the
// gateway, the paid orders and the gateway's charges.
type State struct {
	Keys    map[string]stored
	Paid    map[string]bool
	Charges []string
}

// Spec is the sequential specification.
type Spec = linearize.Model[State, Op, Result]

// Expect returns the specification; it is the same for every plan.
func Expect(Plan) Spec {
	return Spec{Init: initial, Step: step, Describe: describe}
}

func initial() State {
	return State{Keys: map[string]stored{}, Paid: map[string]bool{}, Charges: []string{}}
}

func step(s State, op Op) (State, Result) {
	if op.Kind == "charges" {
		return s, Result{Code: "ok", Charges: slices.Clone(s.Charges)}
	}
	if op.Amount <= 0 {
		return s, Result{Code: "invalid_amount"}
	}
	if st, ok := s.Keys[op.Key]; ok {
		if st.Order == op.Order && st.Amount == op.Amount {
			return s, st.Result
		}
		return s, Result{Code: "key_reused"}
	}
	if s.Paid[op.Order] {
		return s, Result{Code: "already_paid"}
	}

	next := State{Keys: maps.Clone(s.Keys), Paid: maps.Clone(s.Paid), Charges: slices.Clone(s.Charges)}
	r := Result{Code: "declined"}
	if op.Amount <= DeclineAbove {
		// The gateway numbers the charges of an order; one order has at most
		// one charge, so it is always the first.
		r = Result{Code: "ok", Order: op.Order, Amount: op.Amount, ChargeID: "ch_" + op.Order + "_1"}
		next.Paid[op.Order] = true
		next.Charges = append(next.Charges, fmt.Sprintf("%s:%d", op.Order, op.Amount))
		slices.Sort(next.Charges)
	}
	next.Keys[op.Key] = stored{Order: op.Order, Amount: op.Amount, Result: r}
	return next, r
}

func describe(op Op, r Result) string {
	if op.Kind == "charges" {
		return fmt.Sprintf("charges → %v", r.Charges)
	}
	out := r.Code
	if r.Code == "ok" {
		out = r.ChargeID
	}
	return fmt.Sprintf("pay %s %s %d → %s", op.Key, op.Order, op.Amount, out)
}
