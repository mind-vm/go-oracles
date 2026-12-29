// Package httporacle drives HTTP routes for oracles: in process through an
// http.Handler, or black-box against a base URL.
//
// Server-generated values are the core problem of HTTP oracles: a model
// cannot predict IDs, timestamps or ETags, and must not read them from
// production. A plan therefore names resources by symbols ("$o1"). The
// client binds each symbol to the ID production returns, expands symbols in
// requests, and turns bound IDs in responses back into symbols. Values the
// contract leaves free are masked, and lists without a guaranteed order are
// compared as multisets by the check (AsMultiset).
package httporacle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"

	"github.com/mind-vm/go-oracles/oracle"
)

// Response is the observation of one request.
type Response struct {
	Status int
	// Body is the decoded JSON body in generic form (see JSON), the body as
	// a string when it is not JSON, or nil when it is empty.
	Body any
	// Headers holds the observed headers that are present, or nil.
	Headers map[string]string
}

// Request is one HTTP call of a plan.
type Request struct {
	Method string
	// Path may contain symbols: "/orders/$o1/cancel".
	Path string
	// Body is sent as JSON; a string or []byte is sent as it is. Strings in
	// a JSON body that are bound symbols are replaced by their IDs, as a
	// number when production returned the ID as a number.
	Body any
	// Header holds extra request headers, such as Idempotency-Key. Values
	// may contain symbols.
	Header map[string]string
	// As is the auth context (a role or user symbol), passed to Client.Auth.
	As string
	// BindRef binds this symbol to the ID found at BindFrom (a JSON pointer
	// into the response body) when the response is 2xx. An ID that is
	// already bound keeps its first symbol, and BindRef stays unbound.
	BindRef  string
	BindFrom string
}

// Client sends the requests of one history. Make a new one per history.
type Client struct {
	// Handler is the in-process target (the default mode).
	Handler http.Handler
	// BaseURL is the black-box target, used when Handler is nil.
	BaseURL string
	// HTTPClient is used in black-box mode; http.DefaultClient when nil.
	HTTPClient *http.Client
	// Refs maps symbols to production IDs; created on first use when nil.
	Refs *Refs
	// Auth sets the request's credentials for Request.As. A request with As
	// and no Auth is an oracle error.
	Auth func(r *http.Request, as string)
	// Mask maps a route pattern to JSON pointers of body values to replace
	// by Masked. A pattern is "*" for every route, or an optional method and
	// a path.Match pattern on the symbolic path: "POST /orders/*/cancel".
	// A pointer segment "*" selects every array element or object member.
	Mask map[string][]string
	// IDs maps a route pattern (as in Mask) to JSON pointers of body values
	// that hold IDs. It is needed only for numeric IDs: a number there that
	// is bound to a symbol is observed as the symbol. IDs in strings, and
	// the value at a request's BindFrom, are recognized without it.
	IDs map[string][]string
	// Tokens maps a route pattern (as in Mask) to JSON pointers of opaque
	// strings whose content no contract states but whose identity matters,
	// such as an ETag or a content hash. Each new value is observed as
	// "$token1", "$token2", … in the order of appearance in this history, and
	// a value seen before as the same symbol. So a model can say that a value
	// changed, stayed or came back, and a later request can send any of them.
	Tokens map[string][]string
	// Headers are the response headers to observe; all others are ignored.
	Headers []string
}

// Do sends r and records the response at checkpoint. A panic of an
// in-process handler is recorded as oracle.Panic. Transport failures and
// misuse panic, which the oracle reports as an oracle error, never as a law
// violation.
//
// Do returns the response as it was observed, with symbols, so a driver can
// send on what a client would have read, such as a token. It is the zero
// Response after a panic. The driver still must not judge it.
func (c *Client) Do(ctx context.Context, rec *oracle.Recorder, checkpoint string, r Request) Response {
	if c.Refs == nil {
		c.Refs = NewRefs()
	}
	req := c.newRequest(ctx, r)
	var status int
	var header http.Header
	var raw []byte
	if c.Handler != nil {
		// A panic of an in-process handler is production's answer, not a
		// broken driver: record it, so the law judges it.
		if !rec.Guard(checkpoint, func() { status, header, raw = c.send(req) }) {
			return Response{}
		}
	} else {
		status, header, raw = c.send(req)
	}

	body := decode(header, raw)
	if r.BindRef != "" && status >= 200 && status < 300 {
		c.bind(r, body)
	}
	resp := Response{Status: status, Body: c.normalizeBody(r, body)}
	for _, h := range c.Headers {
		if v := header.Get(h); v != "" {
			if resp.Headers == nil {
				resp.Headers = map[string]string{}
			}
			resp.Headers[http.CanonicalHeaderKey(h)] = c.Refs.symbolize(v)
		}
	}
	rec.Observe(checkpoint, resp)
	return resp
}

func (c *Client) newRequest(ctx context.Context, r Request) *http.Request {
	var body io.Reader
	contentType := ""
	switch b := r.Body.(type) {
	case nil:
	case string:
		body = strings.NewReader(c.Refs.expand(b))
	case []byte:
		body = bytes.NewReader(b)
	default:
		expanded := mapScalars(JSON(b), func(v any) any {
			if s, ok := v.(string); ok {
				return c.Refs.value(s)
			}
			return v
		})
		data, err := json.Marshal(expanded)
		if err != nil {
			panic(fmt.Sprintf("httporacle: request body: %v", err))
		}
		body = bytes.NewReader(data)
		contentType = "application/json"
	}

	target := c.Refs.expand(r.Path)
	if c.Handler == nil {
		if c.BaseURL == "" {
			panic("httporacle: Client needs a Handler or a BaseURL")
		}
		target = strings.TrimSuffix(c.BaseURL, "/") + target
	}
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		panic(fmt.Sprintf("httporacle: %s %s: %v", method, r.Path, err))
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range r.Header {
		req.Header.Set(k, c.Refs.expand(v))
	}
	if r.As != "" {
		if c.Auth == nil {
			panic(fmt.Sprintf("httporacle: request %s %s acts as %q, but Client.Auth is nil", method, r.Path, r.As))
		}
		c.Auth(req, r.As)
	}
	return req
}

func (c *Client) send(req *http.Request) (int, http.Header, []byte) {
	if c.Handler != nil {
		// The request was built as a client's; give the handler what
		// net/http guarantees a server's.
		if req.Body == nil {
			req.Body = http.NoBody
		}
		if req.Host == "" {
			req.Host = "example.com"
		}
		req.RequestURI = req.URL.RequestURI()
		req.RemoteAddr = "192.0.2.1:1234"
		w := httptest.NewRecorder()
		c.Handler.ServeHTTP(w, req)
		res := w.Result()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, raw
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		panic(fmt.Sprintf("httporacle: %s %s: %v", req.Method, req.URL, err))
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		panic(fmt.Sprintf("httporacle: reading %s %s: %v", req.Method, req.URL, err))
	}
	return res.StatusCode, res.Header, raw
}

// decode returns the JSON body with its numbers as json.Number, so that
// numeric IDs beyond 2^53 keep their digits; normalizeBody turns the numbers
// that are not IDs into float64.
func decode(header http.Header, raw []byte) any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	ct := header.Get("Content-Type")
	if strings.Contains(ct, "json") || ct == "" {
		var v any
		if err := json.Unmarshal(raw, &v); err == nil {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			var exact any
			if err := dec.Decode(&exact); err == nil {
				return exact
			}
		}
	}
	return string(raw)
}

func (c *Client) bind(r Request, body any) {
	v, ok := lookup(body, r.BindFrom)
	if !ok {
		return // the observation shows the missing ID
	}
	id, numeric := "", false
	switch v := v.(type) {
	case string:
		id = v
	case json.Number:
		id, numeric = v.String(), true
	default:
		return
	}
	// An ID that already has a name keeps it: production answered with an
	// existing resource, as for a retried create. The observation shows the
	// old symbol, and the law says whether that is right.
	if _, known := c.Refs.Symbol(id); !known {
		c.Refs.bind(r.BindRef, id, numeric)
	}
}

func (c *Client) normalizeBody(r Request, body any) any {
	symbol := func(v any) any {
		if n, ok := v.(json.Number); ok {
			if s, ok := c.Refs.Symbol(n.String()); ok {
				return s
			}
		}
		return v
	}
	if r.BindRef != "" {
		if segs, err := parsePointer(r.BindFrom); err == nil {
			body = update(body, segs, symbol)
		}
	}
	body = updateRoutes("IDs", c.IDs, r, body, symbol)
	body = updateRoutes("Tokens", c.Tokens, r, body, func(v any) any {
		if s, ok := v.(string); ok && s != "" {
			return c.Refs.token(s)
		}
		return v
	})
	body = mapScalars(body, func(v any) any {
		switch v := v.(type) {
		case string:
			return c.Refs.symbolize(v)
		case json.Number:
			f, _ := v.Float64() // decode has checked the range
			return f
		}
		return v
	})
	return updateRoutes("Mask", c.Mask, r, body, func(any) any { return Masked })
}

// updateRoutes applies f to the values that the pointers of every matching
// route pattern select. field names the Client field in error messages.
func updateRoutes(field string, routes map[string][]string, r Request, body any, f func(any) any) any {
	for _, pattern := range slices.Sorted(maps.Keys(routes)) {
		if !matchRoute(pattern, r.Method, r.Path) {
			continue
		}
		for _, p := range routes[pattern] {
			segs, err := parsePointer(p)
			if err != nil {
				panic(fmt.Sprintf("httporacle: %s[%q]: %v", field, pattern, err))
			}
			body = update(body, segs, f)
		}
	}
	return body
}

// matchRoute matches "*", "/path/glob" or "METHOD /path/glob" against a
// request's method and symbolic path (without query).
func matchRoute(pattern, method, p string) bool {
	if pattern == "*" {
		return true
	}
	if method == "" {
		method = http.MethodGet
	}
	if m, rest, ok := strings.Cut(pattern, " "); ok {
		if !strings.EqualFold(m, method) {
			return false
		}
		pattern = rest
	}
	p, _, _ = strings.Cut(p, "?")
	ok, err := path.Match(pattern, p)
	if err != nil {
		panic(fmt.Sprintf("httporacle: route pattern %q: %v", pattern, err))
	}
	return ok
}
