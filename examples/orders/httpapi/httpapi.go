// Package httpapi serves the orders service over HTTP. The caller's identity
// comes from the X-User header (a stand-in for real authentication).
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/mind-vm/go-oracles/examples/orders"
	"github.com/mind-vm/go-oracles/oracle/probe"
)

type orderJSON struct {
	ID        string `json:"id"`
	Owner     string `json:"owner"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

func toJSON(o orders.Order) orderJSON {
	return orderJSON{ID: o.ID, Owner: o.Owner, Status: string(o.Status), CreatedAt: o.CreatedAt.Format(time.RFC3339Nano)}
}

// New returns the handler for svc.
func New(svc *orders.Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders", authed(func(w http.ResponseWriter, r *http.Request, user string) {
		o := svc.Create(user)
		w.Header().Set("Location", "/orders/"+o.ID)
		write(w, http.StatusCreated, toJSON(o))
	}))
	mux.HandleFunc("GET /orders", authed(func(w http.ResponseWriter, r *http.Request, user string) {
		list := []orderJSON{}
		for _, o := range svc.List(user) {
			list = append(list, toJSON(o))
		}
		write(w, http.StatusOK, map[string]any{"orders": list})
	}))
	mux.HandleFunc("GET /orders/{id}", authed(func(w http.ResponseWriter, r *http.Request, user string) {
		respond(w)(svc.Get(user, r.PathValue("id")))
	}))
	mux.HandleFunc("POST /orders/{id}/pay", authed(func(w http.ResponseWriter, r *http.Request, user string) {
		respond(w)(svc.Pay(user, r.PathValue("id")))
	}))
	mux.HandleFunc("POST /orders/{id}/cancel", authed(func(w http.ResponseWriter, r *http.Request, user string) {
		respond(w)(svc.Cancel(user, r.PathValue("id")))
	}))
	return mux
}

func authed(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := r.Header.Get("X-User")
		if user == "" {
			probe.Hit("orders.auth.required")
			write(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
			return
		}
		h(w, r, user)
	}
}

func respond(w http.ResponseWriter) func(orders.Order, error) {
	return func(o orders.Order, err error) {
		switch {
		case err == nil:
			write(w, http.StatusOK, toJSON(o))
		case errors.Is(err, orders.ErrNotFound):
			write(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		case errors.Is(err, orders.ErrConflict):
			write(w, http.StatusConflict, map[string]string{"error": "conflict"})
		default:
			write(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		}
	}
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
