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
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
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
	// a JSON body that are bound symbols are replaced by their IDs.
	Body any
	// As is the auth context (a role or user symbol), passed to Client.Auth.
	As string
	// BindRef binds this symbol to the ID found at BindFrom (a JSON pointer
	// into the response body) when the response is 2xx.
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
	// Headers are the response headers to observe; all others are ignored.
	Headers []string
}

// Do sends r and records the response at checkpoint. A panic of an
// in-process handler is recorded as oracle.Panic. Transport failures and
// misuse panic, which the oracle reports as an oracle error, never as a law
// violation.
func (c *Client) Do(ctx context.Context, rec *oracle.Recorder, checkpoint string, r Request) {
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
			return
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
		expanded := mapStrings(JSON(b), func(s string) string {
			if id, ok := c.Refs.ID(s); ok {
				return id
			}
			return s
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

func decode(header http.Header, raw []byte) any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	ct := header.Get("Content-Type")
	if strings.Contains(ct, "json") || ct == "" {
		var v any
		if err := json.Unmarshal(raw, &v); err == nil {
			return v
		}
	}
	return string(raw)
}

func (c *Client) bind(r Request, body any) {
	v, ok := lookup(body, r.BindFrom)
	if !ok {
		return // the observation shows the missing ID
	}
	var id string
	switch v := v.(type) {
	case string:
		id = v
	case float64:
		id = strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return
	}
	c.Refs.Bind(r.BindRef, id)
}

func (c *Client) normalizeBody(r Request, body any) any {
	body = mapStrings(body, c.Refs.symbolize)
	for pattern, pointers := range c.Mask {
		if !matchRoute(pattern, r.Method, r.Path) {
			continue
		}
		for _, p := range pointers {
			segs, err := parsePointer(p)
			if err != nil {
				panic(fmt.Sprintf("httporacle: Mask[%q]: %v", pattern, err))
			}
			body = update(body, segs, func(any) any { return Masked })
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
