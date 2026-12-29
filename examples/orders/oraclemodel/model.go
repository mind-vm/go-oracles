// Package oraclemodel is the independent model of the orders oracles. It must
// not import the orders packages (ORC-002): it is a small simulation written
// from the law, not from the code.
package oraclemodel

import (
	"fmt"
	"slices"

	"github.com/mind-vm/go-oracles/oracle"
)

// Op is one action of a history. Orders are named by symbols ("$o1"), never
// by the IDs production generates.
type Op struct {
	Kind  string // create | get | pay | cancel | list (list only over HTTP)
	Order string // "$o1" … "$o3"; unused by list
	As    string // "alice" | "bob", or "" for an anonymous request (HTTP only)
}

// History is any sequence of ops, as generated.
type History []Op

// Plan is a history with the plan rule applied: a create of a symbol that is
// already bound is dropped, so every symbol names at most one order. An
// anonymous create binds nothing.
type Plan []Op

// Result is the outcome of one op in the domain model.
type Result struct {
	Code   string // ok | not_found | conflict
	Status string // open | paid | cancelled, empty unless Code is ok
}

func Resolve(h History) Plan {
	bound := map[string]bool{}
	var p Plan
	for _, op := range h {
		if op.Kind == "create" && op.As != "" {
			if bound[op.Order] {
				continue
			}
			bound[op.Order] = true
		}
		p = append(p, op)
	}
	return p
}

// Checkpoint names the observation of op i.
func Checkpoint(i int, op Op) string { return fmt.Sprintf("op[%d] %s", i, op.Kind) }

// Order is the model's view of one order.
type Order struct {
	Symbol string
	Owner  string
	Status string
}

// State is the lifecycle simulation: open → paid | cancelled, cancelled is
// final, and another user's order does not exist for the caller.
type State struct {
	orders map[string]*Order
}

func NewState() *State { return &State{orders: map[string]*Order{}} }

// Apply runs one create, get, pay or cancel and returns its result.
func (s *State) Apply(op Op) Result {
	o, ok := s.orders[op.Order]
	visible := ok && o.Owner == op.As
	switch op.Kind {
	case "create":
		s.orders[op.Order] = &Order{Symbol: op.Order, Owner: op.As, Status: "open"}
		return Result{Code: "ok", Status: "open"}
	case "get":
		if !visible {
			return Result{Code: "not_found"}
		}
		return Result{Code: "ok", Status: o.Status}
	case "pay":
		switch {
		case !visible:
			return Result{Code: "not_found"}
		case o.Status != "open":
			return Result{Code: "conflict"}
		}
		o.Status = "paid"
		return Result{Code: "ok", Status: "paid"}
	case "cancel":
		switch {
		case !visible:
			return Result{Code: "not_found"}
		case o.Status == "cancelled":
			return Result{Code: "conflict"}
		}
		o.Status = "cancelled"
		return Result{Code: "ok", Status: "cancelled"}
	}
	panic(fmt.Sprintf("unknown op kind %q", op.Kind))
}

// Order returns the order a symbol names, as the given user sees it.
func (s *State) Order(symbol, user string) (Order, bool) {
	o, ok := s.orders[symbol]
	if !ok || o.Owner != user {
		return Order{}, false
	}
	return *o, true
}

// Visible returns the user's orders, by symbol.
func (s *State) Visible(user string) []Order {
	var out []Order
	for _, o := range s.orders {
		if o.Owner == user {
			out = append(out, *o)
		}
	}
	slices.SortFunc(out, func(a, b Order) int {
		if a.Symbol < b.Symbol {
			return -1
		}
		return 1
	})
	return out
}

// Model returns the trace the law owes for a plan of the domain service.
func Model(p Plan) oracle.Trace {
	s := NewState()
	var out oracle.Trace
	for i, op := range p {
		out = append(out, oracle.Observation{Checkpoint: Checkpoint(i, op), Value: s.Apply(op)})
	}
	return out
}

// Ops builds a history from lines such as "create $o1 alice" or "list alice";
// the user "-" is anonymous.
func Ops(lines ...string) History {
	h := make(History, len(lines))
	for i, l := range lines {
		var op Op
		n, _ := fmt.Sscan(l, &op.Kind, &op.Order, &op.As)
		switch {
		case n == 3:
		case n == 2 && op.Kind == "list":
			op.As, op.Order = op.Order, ""
		default:
			panic(fmt.Sprintf("op %q: want \"kind $order user\" or \"list user\"", l))
		}
		if op.As == "-" {
			op.As = ""
		}
		h[i] = op
	}
	return h
}
