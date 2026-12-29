# go-oracles API by task

Module `github.com/mind-vm/go-oracles`. Full docs: `go doc <package> <symbol>`.
Worked examples in the module: `examples/quickstart` (smallest complete
oracle), `examples/orders` (domain service and HTTP routes),
`examples/payments` (concurrent histories).

## Property skeleton

```go
// Law <id>
//
// <statement, as a "For every …" sentence>
//
// Authority: <contract section or decision, who, when>.
// Limits: <what the law does not establish>.
//
// Model: <how the model derives the expectation>.
func TestOracle(t *testing.T) {
	oracle.Run(t, oracle.Property[H, P, E]{
		ID:   "<area>.<law>",
		Law:  oracle.Law{Statement: "…", Authority: "…", Limits: []string{"…"}, Status: oracle.Open},
		Owns: []string{"<import path>", "<import path>.(*T).Method"},
		Histories: oracle.Histories[H]{
			Generated:   gen(),                 // *rapid.Generator[H]
			Seeds:       []uint64{1, 2, 3},
			Fixed:       map[string]H{},        // named regressions
			Constructed: map[string]oracle.Constructed[H]{"<name>": {History: h, Enters: []string{"<state>"}}},
			Enumerated:  nil,                   // iter.Seq[H]: every history of a small space
		},
		States:   []string{"<state>"},          // each entered by a constructed history
		Measured: []string{},                   // counted, not required
		Resolve:  resolve,                      // H → P; omit when H == P
		Model:    model,                        // P → E, imports nothing owned
		Driver:   drive,                        // func(ctx, P, *oracle.Recorder)
		Check:    func(_ P, want E, tr oracle.Trace) oracle.Verdict { return oracle.DiffTrace(want, tr) },
		Calibrations: []oracle.Calibration[P]{{Name: "…", Law: "<id>", History: "<constructed or fixed name>", Corrupt: oracle.ReplaceAt("<checkpoint>", wrong)}},
		Bounds:   oracle.Bounds{},              // Timeout (30s), Retries (for scheduling-dependent failures)
	})
}
```

Files: the property in `*_oracle_test.go` (only oracles in it), the model in
its own package or a `model_*.go` file (also `model_*_test.go`).

## Recorder (driver side)

| Call | Use |
|---|---|
| `rec.Observe(cp, v)` | record a public fact; `v` is plain data (no pointers, funcs, chans, unexported fields) |
| `rec.ObserveErr(cp, err)` | record an error as an observation (`oracle.ErrorValue`) |
| `ok := rec.Guard(cp, func(){…})` | run a call; a panic is recorded as `oracle.Panic` and `ok` is false: stop the driver |

## Verdicts (check side)

| Call | Use |
|---|---|
| `oracle.DiffTrace(want, got)` | compare traces in order; violation at the first differing checkpoint |
| `oracle.Differs(cp, want, got)` | compare two values with go-cmp |
| `oracle.Pass()`, `oracle.Violation(cp, diff)` | build a verdict yourself |

## Calibrations

| Wrong answer | How |
|---|---|
| replace an observation | `Corrupt: oracle.ReplaceAt(cp, v)` |
| change an HTTP status | `Corrupt: httporacle.SetStatusAt(cp, status)` |
| change a concurrent op's output | `Corrupt: linearize.SetOutput[I](cp, out)` |
| production configured wrongly | `Driver: mutantDriver` |

## Reach

In production: `probe.Hit("<area>.<state>")` (constant name) at each boundary
state. The probe is empty without `-tags oracleprobe`. Under the tag, a
constructed history that misses a state in its `Enters` fails.

## HTTP (`oracle/httporacle`)

```go
c := &httporacle.Client{
	Handler: h,                       // in process; or BaseURL: "http://…" (black-box)
	Auth:    func(r *http.Request, as string) { r.Header.Set("Authorization", token(as)) },
	Mask:    map[string][]string{"*": {"/created_at"}, "GET /orders/*": {"/etag"}},
	IDs:     map[string][]string{"GET /orders": {"/orders/*/id"}}, // only for numeric IDs
	Headers: []string{"Location"},
}
c.Do(ctx, rec, "op[0] create", httporacle.Request{Method: "POST", Path: "/orders", Body: body, As: "alice", BindRef: "$o1", BindFrom: "/id"})
c.Do(ctx, rec, "op[1] get", httporacle.Request{Method: "GET", Path: "/orders/$o1", As: "alice"})
```

`Request.Header` adds headers. `Client.Tokens` (route pattern → pointers) turns
opaque values such as hashes and ETags into `$token1`, `$token2`, … by first
appearance; the model numbers distinct values the same way. `Do` returns the
observed response, for sending on a token.

A response is observed as `httporacle.Response{Status, Body, Headers}`. Bound
IDs come back as symbols; numeric IDs outside `BindFrom` only at the pointers
in `IDs`. Masked values are `httporacle.Masked`. In the check,
apply `httporacle.AsMultiset("/items")` to both traces for unordered lists.
`httporacle.JSON(v)` turns a typed value into the observed body form for the
model. Make one Client per history.

## Database per history (`oracle/pgtemplate`)

`tpl := pgtemplate.New(adminDB, "app_template", dsnFor)`. Call
`tpl.Prepare(ctx, migrate)` once. Call `dsn, drop, err := tpl.Clone(ctx)` per
history.

## Concurrency (`oracle/linearize`)

```go
// model package
type Spec = linearize.Model[State, Op, Result] // Init, Step (pure: return a new state), Describe
func Expect(p linearize.Plan[Op]) Spec { … }

// property
Model:  m.Expect,
Driver: func(ctx context.Context, p linearize.Plan[Op], rec *oracle.Recorder) {
	linearize.Drive(ctx, rec, p, linearize.Options{Attempts: 10, Jitter: 200 * time.Microsecond},
		func() linearize.Invoke[Op, Result] { svc := newSystem(); return func(ctx context.Context, op Op) Result { … } })
},
Check:  func(_ linearize.Plan[Op], spec Spec, tr oracle.Trace) oracle.Verdict { return linearize.Check(spec, tr) },
Bounds: oracle.Bounds{Retries: 5},
```

`Plan{Before, Clients [][]Op, After}`: Before runs sequentially, then the
clients run concurrently, then After runs sequentially. Use After for a final
read of global state, such as the list of charges. Checkpoints:
`linearize.Checkpoint(attempt, client, i)`, `"a0 seq[i]"`, `"a0 client[c] op[i]"`.
A timeout is recorded as `linearize.NoAnswer`.

## Commands

| Command | Purpose |
|---|---|
| `go test ./...` | all campaigns |
| `go test -tags oracleprobe ./...` | also verify reach |
| `oraclelint ./...` | static rules: literal law and Owns, model independence, driver does not judge, plain data, doc comment, probes |
| `oracle-gaps -list ./...` | oracles, owned packages, unowned packages |
| `oracle-gaps [-only ids] [-jobs n] ./pkg/...` | gap check; report in `.oracle-gaps/summary.md` and `results.json` |

## Reading a failure

A violation prints `ORACLE_VIOLATION {"id":…,"checkpoint":…}`, the law, the
shrunk `history:`, `expected:`, `trace:`, a `diff: (-want +got)` and a
`replay:` line. An oracle error (driver panic, timeout, non-data observation,
invalid property) never carries the marker. rapid keeps failing inputs in
`testdata/rapid/` and replays them first.
