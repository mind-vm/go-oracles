package orders_test

import (
	"context"
	"errors"
	"testing"

	"pgregory.net/rapid"

	"github.com/mind-vm/go-oracles/examples/orders"
	m "github.com/mind-vm/go-oracles/examples/orders/oraclemodel"
	"github.com/mind-vm/go-oracles/oracle"
)

// Law orders.lifecycle
//
// For every sequence of create, get, pay and cancel by two users on up to
// three orders, each result follows the lifecycle open → paid | cancelled:
// a paid order can still be cancelled, a cancelled order stays cancelled and
// a second cancel is a conflict, pay needs an open order, and another user's
// order is not found (never forbidden), so its existence is not revealed.
//
// Authority: docs/fachkonzept.md, section 5.5 (example law).
// Limits: no concurrency, no pagination, no webhooks.
//
// Model: oraclemodel.Model simulates the lifecycle on symbols; it never sees
// production IDs. The driver binds each symbol to the ID production returns
// and observes one oraclemodel.Result per op.
func TestOracle(t *testing.T) {
	oracle.Run(t, oracle.Property[m.History, m.Plan, oracle.Trace]{
		ID: "orders.lifecycle",
		Law: oracle.Law{
			Statement: "For every op sequence each result follows the lifecycle open → paid|cancelled; cancelled is final; other users' orders are not found.",
			Authority: "docs/fachkonzept.md#5.5 (example law)",
			Limits:    []string{"no concurrency", "no pagination", "no webhooks"},
			Status:    oracle.Adopted,
		},
		Owns: []string{"github.com/mind-vm/go-oracles/examples/orders"},
		Histories: oracle.Histories[m.History]{
			Generated: genHistory(),
			Seeds:     []uint64{1, 2, 3},
			Constructed: map[string]oracle.Constructed[m.History]{
				"double-cancel": {
					History: m.Ops("create $o1 alice", "cancel $o1 alice", "cancel $o1 alice"),
					Enters:  []string{"orders.cancel.already-cancelled"},
				},
				"foreign-access": {
					History: m.Ops("create $o1 alice", "get $o1 bob", "pay $o1 bob", "cancel $o1 bob", "get $o1 alice"),
					Enters:  []string{"orders.foreign.hidden"},
				},
				"pay-after-cancel": {
					History: m.Ops("create $o1 alice", "cancel $o1 alice", "pay $o1 alice"),
					Enters:  []string{"orders.pay.not-open"},
				},
			},
		},
		States:   []string{"orders.cancel.already-cancelled", "orders.foreign.hidden", "orders.pay.not-open"},
		Measured: []string{"orders.list.own-only"},
		Resolve:  m.Resolve,
		Model:    m.Model,
		Driver:   drive(func(op m.Op) string { return op.As }),
		Check: func(_ m.Plan, want oracle.Trace, tr oracle.Trace) oracle.Verdict {
			return oracle.DiffTrace(want, tr)
		},
		Calibrations: []oracle.Calibration[m.Plan]{
			{
				Name: "second cancel succeeds", Law: "orders.lifecycle", History: "double-cancel",
				Corrupt: oracle.ReplaceAt("op[2] cancel", m.Result{Code: "ok", Status: "cancelled"}),
			},
			{
				// A mutant driver: production used without the caller's identity.
				Name: "auth context ignored", Law: "orders.lifecycle", History: "foreign-access",
				Driver: drive(func(m.Op) string { return "alice" }),
			},
		},
	})
}

func genHistory() *rapid.Generator[m.History] {
	op := rapid.Custom(func(t *rapid.T) m.Op {
		return m.Op{
			Kind:  rapid.SampledFrom([]string{"create", "get", "pay", "cancel"}).Draw(t, "kind"),
			Order: rapid.SampledFrom([]string{"$o1", "$o2", "$o3"}).Draw(t, "order"),
			As:    rapid.SampledFrom([]string{"alice", "bob"}).Draw(t, "as"),
		}
	})
	return rapid.Custom(func(t *rapid.T) m.History {
		return rapid.SliceOfN(op, 1, 30).Draw(t, "ops")
	})
}

// drive returns a driver that runs the plan against a fresh service, acting
// as user(op).
func drive(user func(m.Op) string) func(context.Context, m.Plan, *oracle.Recorder) {
	return func(_ context.Context, p m.Plan, rec *oracle.Recorder) {
		svc := orders.NewService()
		ids := map[string]string{} // symbol → production ID
		for i, op := range p {
			id, ok := ids[op.Order]
			if !ok {
				id = op.Order // an unbound symbol names no order
			}
			var o orders.Order
			var err error
			// A panic of production is its answer at this checkpoint.
			if !rec.Guard(m.Checkpoint(i, op), func() {
				switch op.Kind {
				case "create":
					o = svc.Create(user(op))
					ids[op.Order] = o.ID
				case "get":
					o, err = svc.Get(user(op), id)
				case "pay":
					o, err = svc.Pay(user(op), id)
				case "cancel":
					o, err = svc.Cancel(user(op), id)
				}
			}) {
				return
			}
			rec.Observe(m.Checkpoint(i, op), result(o, err))
		}
	}
}

// result maps production's public answer to the observation.
func result(o orders.Order, err error) m.Result {
	switch {
	case err == nil:
		return m.Result{Code: "ok", Status: string(o.Status)}
	case errors.Is(err, orders.ErrNotFound):
		return m.Result{Code: "not_found"}
	case errors.Is(err, orders.ErrConflict):
		return m.Result{Code: "conflict"}
	default:
		return m.Result{Code: "error: " + err.Error()}
	}
}
