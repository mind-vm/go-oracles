package httporacle

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mind-vm/go-oracles/oracle"
)

// thingAPI is a small handler with generated IDs, a timestamp, a list in
// varying order and a Location header.
func thingAPI() http.Handler {
	var mu sync.Mutex
	n := 0
	things := map[string]map[string]any{}
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /things", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var in struct {
			Name   string `json:"name"`
			Parent string `json:"parent"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		n++
		id := "thing_" + strings.Repeat("x", n) + "9f3a"
		t := map[string]any{"id": id, "name": in.Name, "parent": in.Parent, "owner": r.Header.Get("X-User"), "created_at": "2026-12-10T10:00:0" + string(rune('0'+n)) + "Z"}
		things[id] = t
		w.Header().Set("Location", "/things/"+id)
		write(w, http.StatusCreated, t)
	})
	mux.HandleFunc("GET /things/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		t, ok := things[r.PathValue("id")]
		if !ok {
			write(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		write(w, http.StatusOK, t)
	})
	mux.HandleFunc("GET /things", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var ids []any
		for id := range things { // map order: no guaranteed order
			ids = append(ids, id)
		}
		write(w, http.StatusOK, map[string]any{"ids": ids})
	})
	mux.HandleFunc("GET /text", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("hello"))
	})
	return mux
}

func traceOf(t *testing.T, c *Client, reqs ...Request) oracle.Trace {
	t.Helper()
	// Run through a property so the recorder is used as in an oracle.
	var got oracle.Trace
	p := oracle.Property[int, int, oracle.Trace]{
		ID:        "httporacle.test",
		Law:       oracle.Law{Statement: "s", Authority: "a", Limits: []string{"l"}, Status: oracle.Adopted},
		Owns:      []string{"x"},
		Histories: oracle.Histories[int]{Fixed: map[string]int{"one": 1}},
		Model:     func(int) oracle.Trace { return nil },
		Driver: func(ctx context.Context, _ int, rec *oracle.Recorder) {
			for i, r := range reqs {
				c.Do(ctx, rec, "req"+string(rune('0'+i)), r)
			}
		},
		Check: func(_ int, _ oracle.Trace, tr oracle.Trace) oracle.Verdict {
			got = tr
			return oracle.Pass()
		},
	}
	oracle.Run(t, p)
	return got
}

func auth(r *http.Request, as string) { r.Header.Set("X-User", as) }

func TestSymbolsMaskAndHeaders(t *testing.T) {
	c := &Client{
		Handler: thingAPI(),
		Auth:    auth,
		Mask:    map[string][]string{"*": {"/created_at"}},
		Headers: []string{"location", "X-Missing"},
	}
	tr := traceOf(t, c,
		Request{Method: "POST", Path: "/things", Body: map[string]string{"name": "a"}, As: "alice", BindRef: "$t1", BindFrom: "/id"},
		Request{Method: "POST", Path: "/things", Body: map[string]string{"name": "b", "parent": "$t1"}, As: "bob", BindRef: "$t2", BindFrom: "/id"},
		Request{Path: "/things/$t2"},
		Request{Path: "/things/$t3"},
		Request{Path: "/text"},
	)
	want := oracle.Trace{
		{Checkpoint: "req0", Value: Response{Status: 201,
			Body:    JSON(map[string]string{"id": "$t1", "name": "a", "parent": "", "owner": "alice", "created_at": Masked}),
			Headers: map[string]string{"Location": "/things/$t1"}}},
		{Checkpoint: "req1", Value: Response{Status: 201,
			Body:    JSON(map[string]string{"id": "$t2", "name": "b", "parent": "$t1", "owner": "bob", "created_at": Masked}),
			Headers: map[string]string{"Location": "/things/$t2"}}},
		{Checkpoint: "req2", Value: Response{Status: 200,
			Body: JSON(map[string]string{"id": "$t2", "name": "b", "parent": "$t1", "owner": "bob", "created_at": Masked})}},
		{Checkpoint: "req3", Value: Response{Status: 404, Body: JSON(map[string]string{"error": "not_found"})}},
		{Checkpoint: "req4", Value: Response{Status: 200, Body: "hello"}},
	}
	if v := oracle.DiffTrace(want, tr); !v.Pass {
		t.Fatalf("at %s: %s", v.Checkpoint, v.Diff)
	}
	if id, _ := c.Refs.ID("$t1"); id != "thing_x9f3a" {
		t.Errorf("$t1 bound to %q", id)
	}
}

func TestMaskByRoute(t *testing.T) {
	c := &Client{Handler: thingAPI(), Mask: map[string][]string{"GET /things/*": {"/created_at"}}}
	tr := traceOf(t, c,
		Request{Method: "POST", Path: "/things", Body: map[string]string{"name": "a"}, BindRef: "$t1", BindFrom: "/id"},
		Request{Path: "/things/$t1"},
	)
	created := tr[0].Value.(Response).Body.(map[string]any)["created_at"]
	got := tr[1].Value.(Response).Body.(map[string]any)["created_at"]
	if created == Masked || got != Masked {
		t.Errorf("mask applied to wrong routes: POST %v, GET %v", created, got)
	}
}

func TestAsMultiset(t *testing.T) {
	c := &Client{Handler: thingAPI()}
	var reqs []Request
	for i := range 6 {
		sym := "$t" + string(rune('1'+i))
		reqs = append(reqs, Request{Method: "POST", Path: "/things", Body: map[string]string{}, BindRef: sym, BindFrom: "/id"})
	}
	reqs = append(reqs, Request{Path: "/things"})
	tr := traceOf(t, c, reqs...)
	last := tr[len(tr)-1:]
	want := oracle.Trace{{Checkpoint: last[0].Checkpoint, Value: Response{Status: 200,
		Body: JSON(map[string]any{"ids": []string{"$t6", "$t5", "$t4", "$t3", "$t2", "$t1"}})}}}
	unordered := AsMultiset("/ids")
	if v := oracle.DiffTrace(unordered(want), unordered(last)); !v.Pass {
		t.Fatalf("multiset comparison failed: %s", v.Diff)
	}
	if v := oracle.DiffTrace(want, unordered(last)); v.Pass {
		t.Fatalf("want order differs from canonical order, so a plain comparison must fail")
	}
	// The transform must not change its input.
	if ids := want[0].Value.(Response).Body.(map[string]any)["ids"].([]any); ids[0] != "$t6" {
		t.Errorf("AsMultiset changed its input: %v", ids)
	}
}

func TestBlackBox(t *testing.T) {
	srv := httptest.NewServer(thingAPI())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/", Mask: map[string][]string{"*": {"/created_at"}}}
	tr := traceOf(t, c,
		Request{Method: "POST", Path: "/things", Body: `{"name":"raw"}`, BindRef: "$t1", BindFrom: "/id"},
		Request{Path: "/things/$t1"},
	)
	want := Response{Status: 200, Body: JSON(map[string]string{"id": "$t1", "name": "raw", "parent": "", "owner": "", "created_at": Masked})}
	if v := oracle.Differs("req1", want, tr[1].Value); !v.Pass {
		t.Fatal(v.Diff)
	}
}

func TestSetStatusAt(t *testing.T) {
	tr := oracle.Trace{{Checkpoint: "a", Value: Response{Status: 409}}}
	got := SetStatusAt("a", 200)(tr)
	if got[0].Value.(Response).Status != 200 {
		t.Fatal("status not set")
	}
}

func TestRefs(t *testing.T) {
	r := NewRefs()
	r.Bind("$a", "id_1")
	r.Bind("$b", "id_10")
	if got := r.symbolize("/x/id_10/y/id_1"); got != "/x/$b/y/$a" {
		t.Errorf("symbolize: %q", got)
	}
	if got := r.expand("/x/$b/$c"); got != "/x/id_10/$c" {
		t.Errorf("expand: %q", got)
	}
	for name, f := range map[string]func(){
		"rebind symbol": func() { r.Bind("$a", "id_2") },
		"rebind id":     func() { r.Bind("$c", "id_1") },
		"not a symbol":  func() { r.Bind("a", "id_3") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}

func TestPointers(t *testing.T) {
	v := JSON(map[string]any{"a": []any{map[string]any{"b": 1}, map[string]any{"b": 2}}, "c~/d": 3})
	if got, ok := lookup(v, "/a/1/b"); !ok || got != 2.0 {
		t.Errorf("lookup: %v %v", got, ok)
	}
	if got, ok := lookup(v, "/c~0~1d"); !ok || got != 3.0 {
		t.Errorf("escaped lookup: %v %v", got, ok)
	}
	segs, _ := parsePointer("/a/*/b")
	update(v, segs, func(any) any { return Masked })
	if got, _ := lookup(v, "/a/0/b"); got != Masked {
		t.Errorf("wildcard update: %v", got)
	}
	segs, _ = parsePointer("/missing/x")
	update(v, segs, func(any) any { return Masked })
	if _, ok := lookup(v, "/missing"); ok {
		t.Error("update created a missing path")
	}
}

func TestHandlerPanicIsObserved(t *testing.T) {
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		var m map[string]int
		m["x"] = 1
	})
	tr := traceOf(t, &Client{Handler: h}, Request{Path: "/"}, Request{Path: "/"})
	want := oracle.Trace{
		{Checkpoint: "req0", Value: oracle.Panic{Message: "assignment to entry in nil map"}},
		{Checkpoint: "req1", Value: oracle.Panic{Message: "assignment to entry in nil map"}},
	}
	if v := oracle.DiffTrace(want, tr); !v.Pass {
		t.Fatal(v.Diff)
	}
}
