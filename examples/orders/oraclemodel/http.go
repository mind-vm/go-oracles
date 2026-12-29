package oraclemodel

import (
	"github.com/mind-vm/go-oracles/oracle"
	"github.com/mind-vm/go-oracles/oracle/httporacle"
)

// The HTTP contract of the example (examples/orders/httpapi/README.md):
//
//	POST /orders              201 order, Location: /orders/{id}
//	GET  /orders              200 {"orders": [order…]}, any order
//	GET  /orders/{id}         200 order | 404
//	POST /orders/{id}/pay     200 order | 404 | 409
//	POST /orders/{id}/cancel  200 order | 404 | 409
//
// An order is {"id", "owner", "status", "created_at"}; errors are
// {"error": "not_found" | "conflict"}. created_at is free, so it is masked.
// Every response is JSON (Content-Type: application/json). A request without
// a user is 401 {"error": "unauthenticated"} and changes nothing.

type orderBody struct {
	ID        string `json:"id"`
	Owner     string `json:"owner"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

func body(o Order) any {
	return httporacle.JSON(orderBody{ID: o.Symbol, Owner: o.Owner, Status: o.Status, CreatedAt: httporacle.Masked})
}

func jsonHeaders(extra ...string) map[string]string {
	h := map[string]string{"Content-Type": "application/json"}
	for i := 0; i+1 < len(extra); i += 2 {
		h[extra[i]] = extra[i+1]
	}
	return h
}

func errorResponse(code string) httporacle.Response {
	status := map[string]int{"not_found": 404, "conflict": 409, "unauthenticated": 401}[code]
	return httporacle.Response{Status: status, Body: httporacle.JSON(map[string]string{"error": code}), Headers: jsonHeaders()}
}

// ModelHTTP returns the trace the HTTP contract owes for a plan.
func ModelHTTP(p Plan) oracle.Trace {
	s := NewState()
	var out oracle.Trace
	for i, op := range p {
		var resp httporacle.Response
		if op.As == "" {
			resp = errorResponse("unauthenticated")
		} else if op.Kind == "list" {
			orders := []any{}
			for _, o := range s.Visible(op.As) {
				orders = append(orders, body(o))
			}
			resp = httporacle.Response{Status: 200, Body: map[string]any{"orders": orders}, Headers: jsonHeaders()}
		} else {
			r := s.Apply(op)
			switch {
			case r.Code != "ok":
				resp = errorResponse(r.Code)
			case op.Kind == "create":
				o, _ := s.Order(op.Order, op.As)
				resp = httporacle.Response{Status: 201, Body: body(o), Headers: jsonHeaders("Location", "/orders/"+op.Order)}
			default:
				o, _ := s.Order(op.Order, op.As)
				resp = httporacle.Response{Status: 200, Body: body(o), Headers: jsonHeaders()}
			}
		}
		out = append(out, oracle.Observation{Checkpoint: Checkpoint(i, op), Value: resp})
	}
	return out
}
