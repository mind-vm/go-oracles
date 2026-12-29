package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"pgregory.net/rapid"

	"github.com/mind-vm/go-oracles/examples/orders"
	"github.com/mind-vm/go-oracles/examples/orders/httpapi"
	m "github.com/mind-vm/go-oracles/examples/orders/oraclemodel"
	"github.com/mind-vm/go-oracles/oracle"
	"github.com/mind-vm/go-oracles/oracle/httporacle"
)

// Law orders.http-lifecycle
//
// For every sequence of create, get, list, pay and cancel requests by two
// users and anonymous callers on up to three orders, each response follows the HTTP contract in
// oraclemodel/http.go: the lifecycle open → paid | cancelled, a second cancel
// and pay on a non-open order are 409, another user's order is 404 (never
// 403) and missing from their list, a list holds exactly the caller's
// orders in any order, every response is JSON, and an anonymous request is
// 401 and changes nothing.
//
// Authority: docs/fachkonzept.md, section 5.5 (example law), and the
// contract comment in oraclemodel/http.go.
// Limits: no concurrency, no pagination, no webhooks; created_at is masked,
// so neither its format nor its monotony is established.
//
// Model: oraclemodel.ModelHTTP runs the same lifecycle simulation as the
// domain oracle and renders the owed responses on symbols. The driver sends
// each op through httporacle, which binds "$oN" to the returned id.
func TestOracle(t *testing.T) {
	unordered := httporacle.AsMultiset("/orders")
	oracle.Run(t, oracle.Property[m.History, m.Plan, oracle.Trace]{
		ID: "orders.http-lifecycle",
		Law: oracle.Law{
			Statement: "Every response follows the orders HTTP contract: open → paid|cancelled, cancelled is final, other users' orders are 404 and unlisted, a list holds exactly the caller's orders, anonymous requests are 401.",
			Authority: "docs/fachkonzept.md#5.5 (example law); examples/orders/oraclemodel/http.go contract",
			Limits:    []string{"no concurrency", "no pagination", "no webhooks", "created_at is masked"},
			Status:    oracle.Adopted,
		},
		Owns: []string{
			"github.com/mind-vm/go-oracles/examples/orders",
			"github.com/mind-vm/go-oracles/examples/orders/httpapi",
		},
		Histories: oracle.Histories[m.History]{
			Generated: genHistory(),
			Seeds:     []uint64{1, 2, 3},
			Constructed: map[string]oracle.Constructed[m.History]{
				"double-cancel": {
					History: m.Ops("create $o1 alice", "cancel $o1 alice", "cancel $o1 alice"),
					Enters:  []string{"orders.cancel.already-cancelled"},
				},
				"foreign-access": {
					History: m.Ops("create $o1 alice", "get $o1 bob", "pay $o1 bob", "cancel $o1 bob", "list bob", "get $o1 alice"),
					Enters:  []string{"orders.foreign.hidden"},
				},
				"anonymous": {
					History: m.Ops("create $o1 -", "create $o1 alice", "cancel $o1 -", "get $o1 alice", "list -"),
					Enters:  []string{"orders.auth.required"},
				},
				"list-mixed-owners": {
					History: m.Ops("create $o1 alice", "create $o2 bob", "create $o3 alice", "pay $o3 alice", "list alice", "list bob"),
					Enters:  []string{"orders.list.own-only"},
				},
			},
		},
		States:   []string{"orders.cancel.already-cancelled", "orders.foreign.hidden", "orders.list.own-only", "orders.auth.required"},
		Measured: []string{"orders.pay.not-open"},
		Resolve:  m.Resolve,
		Model:    m.ModelHTTP,
		Driver:   drive(func(op m.Op) string { return op.As }),
		Check: func(_ m.Plan, want oracle.Trace, tr oracle.Trace) oracle.Verdict {
			return oracle.DiffTrace(unordered(want), unordered(tr))
		},
		Calibrations: []oracle.Calibration[m.Plan]{
			{
				Name: "second cancel returns 200", Law: "orders.http-lifecycle", History: "double-cancel",
				Corrupt: httporacle.SetStatusAt("op[2] cancel", 200),
			},
			{
				Name: "auth context ignored", Law: "orders.http-lifecycle", History: "foreign-access",
				Driver: drive(func(m.Op) string { return "alice" }),
			},
			{
				Name: "list leaks a foreign order", Law: "orders.http-lifecycle", History: "list-mixed-owners",
				Corrupt: func(tr oracle.Trace) oracle.Trace {
					bob := tr[5].Value.(httporacle.Response)
					alice := tr[4].Value.(httporacle.Response)
					bob.Body = map[string]any{"orders": append(
						append([]any{}, bob.Body.(map[string]any)["orders"].([]any)...),
						alice.Body.(map[string]any)["orders"].([]any)[0])}
					tr[5].Value = bob
					return tr
				},
			},
		},
	})
}

func genHistory() *rapid.Generator[m.History] {
	op := rapid.Custom(func(t *rapid.T) m.Op {
		return m.Op{
			Kind:  rapid.SampledFrom([]string{"create", "get", "list", "pay", "cancel"}).Draw(t, "kind"),
			Order: rapid.SampledFrom([]string{"$o1", "$o2", "$o3"}).Draw(t, "order"),
			As:    rapid.SampledFrom([]string{"alice", "bob", ""}).Draw(t, "as"),
		}
	})
	return rapid.Custom(func(t *rapid.T) m.History {
		h := rapid.SliceOfN(op, 1, 30).Draw(t, "ops")
		for i := range h {
			if h[i].Kind == "list" {
				h[i].Order = ""
			}
		}
		return h
	})
}

// drive sends the plan to a fresh in-process server, acting as user(op).
func drive(user func(m.Op) string) func(context.Context, m.Plan, *oracle.Recorder) {
	return func(ctx context.Context, p m.Plan, rec *oracle.Recorder) {
		c := &httporacle.Client{
			Handler: httpapi.New(orders.NewService()),
			Auth:    func(r *http.Request, as string) { r.Header.Set("X-User", as) },
			Mask:    map[string][]string{"*": {"/created_at", "/orders/*/created_at"}},
			Headers: []string{"Location", "Content-Type"},
		}
		for i, op := range p {
			c.Do(ctx, rec, m.Checkpoint(i, op), request(op, user(op)))
		}
	}
}

func request(op m.Op, as string) httporacle.Request {
	switch op.Kind {
	case "create":
		return httporacle.Request{Method: "POST", Path: "/orders", As: as, BindRef: op.Order, BindFrom: "/id"}
	case "list":
		return httporacle.Request{Method: "GET", Path: "/orders", As: as}
	case "get":
		return httporacle.Request{Method: "GET", Path: "/orders/" + op.Order, As: as}
	default: // pay, cancel
		return httporacle.Request{Method: "POST", Path: "/orders/" + op.Order + "/" + op.Kind, As: as}
	}
}
