package httporacle

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mind-vm/go-oracles/oracle"
)

// firstID is above 2^53, so a float64 cannot hold it exactly.
const firstID = 9007199254740993

// numericAPI generates numeric IDs, as a bigserial column does. A node's
// parent must be sent as a number.
func numericAPI() http.Handler {
	next := int64(firstID)
	write := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /nodes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Parent int64 `json:"parent"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			write(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		id := next
		next++
		write(w, http.StatusCreated, map[string]any{"id": id, "parent": in.Parent, "size": 7})
	})
	mux.HandleFunc("GET /nodes/{id}", func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, map[string]any{"path": r.URL.Path, "ids": []int64{firstID, firstID + 1, 5}})
	})
	return mux
}

func TestNumericIDs(t *testing.T) {
	srv := httptest.NewServer(numericAPI())
	defer srv.Close()
	for name, c := range map[string]*Client{
		"in process": {Handler: numericAPI()},
		"black-box":  {BaseURL: srv.URL},
	} {
		t.Run(name, func(t *testing.T) {
			c.IDs = map[string][]string{"POST /nodes": {"/parent"}, "GET /nodes/*": {"/ids/*"}}
			tr := traceOf(t, c,
				Request{Method: "POST", Path: "/nodes", Body: map[string]any{"parent": 0}, BindRef: "$a", BindFrom: "/id"},
				Request{Method: "POST", Path: "/nodes", Body: map[string]any{"parent": "$a"}, BindRef: "$b", BindFrom: "/id"},
				Request{Path: "/nodes/$b"},
			)
			want := oracle.Trace{
				{Checkpoint: "req0", Value: Response{Status: 201, Body: JSON(map[string]any{"id": "$a", "parent": 0, "size": 7})}},
				{Checkpoint: "req1", Value: Response{Status: 201, Body: JSON(map[string]any{"id": "$b", "parent": "$a", "size": 7})}},
				// 5 is bound to no symbol, so it stays a number.
				{Checkpoint: "req2", Value: Response{Status: 200, Body: JSON(map[string]any{"path": "/nodes/$b", "ids": []any{"$a", "$b", 5}})}},
			}
			if v := oracle.DiffTrace(want, tr); !v.Pass {
				t.Fatalf("at %s: %s", v.Checkpoint, v.Diff)
			}
		})
	}
}

// A number equal to a bound ID is an ID only where the client says so.
func TestNumbersAreNotIDsByChance(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":1,"count":1}`)
	})
	tr := traceOf(t, &Client{Handler: h}, Request{Method: "POST", Path: "/", BindRef: "$a", BindFrom: "/id"})
	want := Response{Status: 200, Body: JSON(map[string]any{"id": "$a", "count": 1})}
	if v := oracle.Differs("req0", want, tr[0].Value); !v.Pass {
		t.Fatal(v.Diff)
	}
}

// An ID inside a longer word or number is not that ID.
func TestSymbolizeWholeIDsOnly(t *testing.T) {
	r := NewRefs()
	r.Bind("$a", "1")
	r.Bind("$b", "ord_1")
	for in, want := range map[string]string{
		"/orders/1":       "/orders/$a",
		"/orders/1/of/1":  "/orders/$a/of/$a",
		"/orders/10":      "/orders/10",
		"item 211":        "item 211",
		"/orders/ord_1":   "/orders/$b",
		"/orders/ord_10":  "/orders/ord_10",
		"ord_10 or ord_1": "ord_10 or $b",
	} {
		if got := r.symbolize(in); got != want {
			t.Errorf("symbolize(%q) = %q, want %q", in, got, want)
		}
	}
}

// net/http guarantees a server handler a non-nil body and the request's
// host, address and URI, so in-process handlers must get them too.
func TestInProcessRequestIsAServerRequest(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 || r.Host == "" || r.RemoteAddr == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, r.RequestURI)
	})
	tr := traceOf(t, &Client{Handler: h}, Request{Method: "POST", Path: "/a/b?c=d"})
	if v := oracle.Differs("req0", Response{Status: 200, Body: "/a/b?c=d"}, tr[0].Value); !v.Pass {
		t.Fatal(v.Diff)
	}
}

// A document whose version hash follows its content: it changes with an edit
// and comes back when the content does.
func TestTokensAndHeaders(t *testing.T) {
	content, key := "a", ""
	hash := func() string { return "hash-of-" + content }
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("Idempotency-Key")
		if m := r.Header.Get("If-Match"); m != "" && m != hash() {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			content = string(b)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"hash": hash(), "note": "is " + hash(), "empty": ""})
	})
	c := &Client{Handler: h, Tokens: map[string][]string{"*": {"/hash", "/empty"}}}
	rec := &oracle.Recorder{}
	ctx := t.Context()
	first := c.Do(ctx, rec, "read", Request{Path: "/doc"})
	c.Do(ctx, rec, "edit", Request{Method: "PUT", Path: "/doc", Body: "b", Header: map[string]string{"Idempotency-Key": "k1"}})
	if key != "k1" {
		t.Errorf("Idempotency-Key = %q", key)
	}
	read, _ := lookup(first.Body, "/hash")
	c.Do(ctx, rec, "stale", Request{Method: "PUT", Path: "/doc", Body: "c", Header: map[string]string{"If-Match": read.(string)}})
	c.Do(ctx, rec, "current", Request{Method: "PUT", Path: "/doc", Body: "a", Header: map[string]string{"If-Match": "$token2"}})

	doc := func(tok string) Response {
		return Response{Status: 200, Body: JSON(map[string]string{"hash": tok, "note": "is " + tok, "empty": ""})}
	}
	got, err := rec.Trace()
	if err != nil {
		t.Fatal(err)
	}
	want := oracle.Trace{
		{Checkpoint: "read", Value: doc("$token1")},
		{Checkpoint: "edit", Value: doc("$token2")},
		{Checkpoint: "stale", Value: Response{Status: 412}},
		{Checkpoint: "current", Value: doc("$token1")},
	}
	if v := oracle.DiffTrace(want, got); !v.Pass {
		t.Fatalf("at %s: %s", v.Checkpoint, v.Diff)
	}
}

// A retried create that answers with the first resource is an observation,
// not a broken plan.
func TestRetriedCreateKeepsTheFirstSymbol(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"x1"}`)
	})
	c := &Client{Handler: h}
	tr := traceOf(t, c,
		Request{Method: "POST", Path: "/", BindRef: "$a", BindFrom: "/id"},
		Request{Method: "POST", Path: "/", BindRef: "$b", BindFrom: "/id"},
	)
	want := Response{Status: 200, Body: JSON(map[string]string{"id": "$a"})}
	if v := oracle.Differs("req1", want, tr[1].Value); !v.Pass {
		t.Fatal(v.Diff)
	}
	if _, ok := c.Refs.ID("$b"); ok {
		t.Error("$b was bound")
	}
}
