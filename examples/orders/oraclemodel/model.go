// Package oraclemodel is the independent model of the orders oracle. It must
// not import the orders package (ORC-002): it is a small simulation written
// from the law, not from the code.
package oraclemodel

import (
	"fmt"

	"github.com/mind-vm/go-oracles/oracle"
)

// Op is one action of a history. Orders are named by symbols ("$o1"), never
// by the IDs production generates.
type Op struct {
	Kind  string // create | get | pay | cancel
	Order string // "$o1" … "$o3"
	As    string // "alice" | "bob"
}

// History is any sequence of ops, as generated.
type History []Op

// Plan is a history with the plan rule applied: a create of a symbol that is
// already bound is dropped, so every symbol names at most one order.
type Plan []Op

// Result is the observation of one op: the outcome code and, on success, the
// order's status.
type Result struct {
	Code   string // ok | not_found | conflict
	Status string // open | paid | cancelled, empty unless Code is ok
}

func Resolve(h History) Plan {
	bound := map[string]bool{}
	var p Plan
	for _, op := range h {
		if op.Kind == "create" {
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

type order struct {
	owner  string
	status string
}

// Model returns the trace the law owes for a plan.
func Model(p Plan) oracle.Trace {
	orders := map[string]*order{}
	var out oracle.Trace
	emit := func(i int, op Op, r Result) {
		out = append(out, oracle.Observation{Checkpoint: Checkpoint(i, op), Value: r})
	}
	for i, op := range p {
		o, ok := orders[op.Order]
		visible := ok && o.owner == op.As
		switch op.Kind {
		case "create":
			orders[op.Order] = &order{owner: op.As, status: "open"}
			emit(i, op, Result{Code: "ok", Status: "open"})
		case "get":
			if !visible {
				emit(i, op, Result{Code: "not_found"})
				continue
			}
			emit(i, op, Result{Code: "ok", Status: o.status})
		case "pay":
			switch {
			case !visible:
				emit(i, op, Result{Code: "not_found"})
			case o.status != "open":
				emit(i, op, Result{Code: "conflict"})
			default:
				o.status = "paid"
				emit(i, op, Result{Code: "ok", Status: "paid"})
			}
		case "cancel":
			switch {
			case !visible:
				emit(i, op, Result{Code: "not_found"})
			case o.status == "cancelled":
				emit(i, op, Result{Code: "conflict"})
			default:
				o.status = "cancelled"
				emit(i, op, Result{Code: "ok", Status: "cancelled"})
			}
		default:
			panic(fmt.Sprintf("unknown op kind %q", op.Kind))
		}
	}
	return out
}

// Ops builds a history from lines such as "create $o1 alice".
func Ops(lines ...string) History {
	h := make(History, len(lines))
	for i, l := range lines {
		var op Op
		if n, err := fmt.Sscan(l, &op.Kind, &op.Order, &op.As); n != 3 || err != nil {
			panic(fmt.Sprintf("op %q: want \"kind $order user\"", l))
		}
		h[i] = op
	}
	return h
}
