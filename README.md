# go-oracles

Oracle-based testing for Go, following the method of
[TanStack Oracles](https://tanstack.com/oracles/latest).

> Status: **v0.1.0, first release.** The method is complete (core, HTTP, gap
> check, reach, concurrency); the API may still change between minor
> versions. Requires Go 1.25.

An oracle states a promised behavior as a **law** (statement, authority,
limits), generates **histories** with [rapid](https://github.com/flyingmutant/rapid),
derives the expected result from an **independent model**, runs the **real
implementation** through a **driver** that only records **observations**, and
lets the **check** alone decide whether the trace violates the law.
**Calibrations** prove that the check rejects known wrong answers, **reach**
probes prove that the histories enter the states the law depends on, and a
**gap check** mutates the code an oracle owns: every mutant no law rejects is
a gap.

This is not a 1:1 port of `@tanstack/oracles`. The method, the terms and the
ORC checklist IDs are taken over; the API is idiomatic Go.

## Get started

```sh
go get github.com/mind-vm/go-oracles@latest
go install github.com/mind-vm/go-oracles/cmd/oracle-gaps@latest
go install github.com/mind-vm/go-oracles/cmd/oraclelint@latest
```

| You want to | Read |
|---|---|
| write your first oracle, step by step | [docs/guide.md](docs/guide.md) and [examples/quickstart](examples/quickstart) |
| let a coding agent write and harden oracles | [docs/agents.md](docs/agents.md) |
| review an oracle | [docs/oracle-checklist.md](docs/oracle-checklist.md) |
| look up an API | `go doc github.com/mind-vm/go-oracles/oracle` (and `/httporacle`, `/linearize`, `/probe`, `/pgtemplate`) |

The sections below are the reference for each part.

### With a coding agent

The skill in [skills/go-oracles](skills/go-oracles) teaches an agent the whole
workflow: finding candidates, proposing laws, writing the oracle, closing
gaps, reviewing. In Claude Code:

```
/plugin install go-oracles --marketplace mind-vm/go-oracles
```

Codex and other agents that read Agent Skills, and agents that only read
`AGENTS.md`: see [docs/agents.md](docs/agents.md).

## Example

```go
func TestOracle(t *testing.T) {
	oracle.Run(t, oracle.Property[m.History, m.Plan, oracle.Trace]{
		ID: "orders.lifecycle",
		Law: oracle.Law{
			Statement: "For every op sequence each result follows the lifecycle open → paid|cancelled; cancelled is final; other users' orders are not found.",
			Authority: "docs/api/orders.md#lifecycle",
			Limits:    []string{"no concurrency", "no pagination", "no webhooks"},
			Status:    oracle.Adopted,
		},
		Owns: []string{"example.com/app/internal/orders"},
		Histories: oracle.Histories[m.History]{
			Generated: genHistory(), // rapid generator
			Seeds:     []uint64{1, 2, 3},
			Constructed: map[string]oracle.Constructed[m.History]{
				"double-cancel": {
					History: m.Ops("create $o1 alice", "cancel $o1 alice", "cancel $o1 alice"),
					Enters:  []string{"orders.cancel.already-cancelled"},
				},
			},
		},
		States:  []string{"orders.cancel.already-cancelled"},
		Resolve: m.Resolve, // history → plan
		Model:   m.Model,   // plan → expected trace, no imports of production
		Driver:  driver,    // runs the plan against the real service, rec.Observe(...)
		Check: func(_ m.Plan, want oracle.Trace, tr oracle.Trace) oracle.Verdict {
			return oracle.DiffTrace(want, tr)
		},
		Calibrations: []oracle.Calibration[m.Plan]{{
			Name: "second cancel succeeds", Law: "orders.lifecycle", History: "double-cancel",
			Corrupt: oracle.ReplaceAt("op[2] cancel", m.Result{Code: "ok", Status: "cancelled"}),
		}},
	})
}
```

The full example is in [examples/orders](examples/orders); the smallest
complete one, explained line by line in the [guide](docs/guide.md), is
[examples/quickstart](examples/quickstart). `Run` registers
these subtests under the property's ID:

| Subtest | What runs |
|---|---|
| `seeds/<n>` | a rapid campaign per fixed seed, with shrinking |
| `random` | a rapid campaign with a random seed |
| `fixed/<name>` | each fixed regression history |
| `constructed/<name>` | each history built to enter declared states |
| `enumerated` | every history of a bounded space |
| `calibration/<name>` | the check must reject the named wrong answer |

A violation is reported with the shrunk history, the expected result, the
trace, a go-cmp diff, a replay line and a structured marker:

```
ORACLE_VIOLATION {"id":"orders.lifecycle","checkpoint":"op[2] cancel"}
history: [{Kind:create Order:$o3 As:alice} {Kind:cancel Order:$o3 As:alice} {Kind:cancel Order:$o3 As:alice}]
diff: (-want +got)
  oraclemodel.Result{
- 	Code:   "conflict",
+ 	Code:   "ok",
  ...
replay: go test -run '^TestOracle$/^orders\.lifecycle$/^seeds$/^1$' (the campaign is fixed by seed 1)
```

### Rules `Run` enforces

- A law names statement, authority and limits (ORC-001), and only an
  `adopted` law runs; `observed` and `open` laws are skipped and protect nothing.
- Observations are plain data: pointers, functions, channels and structs with
  unexported fields are rejected, and values are deep-copied when recorded.
  Production errors are observations (`ObserveErr`), not test failures, and
  so are production panics: `rec.Guard(checkpoint, f)` records a panic as
  `oracle.Panic`, and `httporacle` does this for in-process handlers.
- Every declared state is entered by a constructed history (ORC-015). Under
  `go test -tags oracleprobe`, this is verified: see [Reach](#reach).
- A calibration passes only if the check reports a violation. A corruption
  that changes nothing, or a calibration history that already fails, is an
  error.
- Driver panics, timeouts and non-data observations are oracle errors, which
  never carry the `ORACLE_VIOLATION` marker: only a law kills a mutant.

## HTTP routes

`oracle/httporacle` drives an `http.Handler` in process (or a base URL,
black-box) and records one `httporacle.Response{Status, Body, Headers}` per
request. Server-generated values are handled so the model never reads them
from production:

- **Symbolic references:** a plan names resources `$o1`. `BindRef`/`BindFrom`
  bind a symbol to the ID in a 2xx response; symbols in paths and JSON
  bodies are expanded, and bound IDs in responses are turned back into
  symbols (also inside strings such as `Location: /orders/$o1`).
- **Numeric IDs:** an ID that production returns as a JSON number is bound
  the same way and sent back as a number. A number in a response looks like
  any other number, so name the fields that hold IDs: `IDs` maps route
  patterns to JSON pointers (`"GET /orders": {"/orders/*/id"}`), like `Mask`.
  The value at `BindFrom` needs no entry.
- **Masking:** `Mask` maps a route pattern (`"*"`, `"GET /orders/*"`) to JSON
  pointers (`"/created_at"`, `"/orders/*/created_at"`) whose values become
  `httporacle.Masked`.
- **Tokens:** an ETag or a content hash cannot be predicted, but whether it
  changed can. `Tokens` maps route patterns to JSON pointers; each new value
  there is observed as `$token1`, `$token2`, … in order of appearance, a
  known one as the same symbol. `Do` returns the observed response, so a
  driver can send a token it read earlier, current or stale.
- **Headers:** `Request.Header` sends extra headers (`Idempotency-Key`).
- **Allowed sets:** `httporacle.AsMultiset("/orders")` puts the arrays at
  those pointers in a canonical order; applied to both traces in the check,
  it compares lists without a guaranteed order as multisets.
- **Calibrations:** `httporacle.SetStatusAt(checkpoint, status)`.
- `httporacle.JSON(v)` turns a typed value into the generic JSON form of an
  observed body, so a model can build expected bodies from structs.

```go
c := &httporacle.Client{
	Handler: httpapi.New(orders.NewService()),
	Auth:    func(r *http.Request, as string) { r.Header.Set("X-User", as) },
	Mask:    map[string][]string{"*": {"/created_at", "/orders/*/created_at"}},
	Headers: []string{"Location"},
}
c.Do(ctx, rec, "op[0] create", httporacle.Request{Method: "POST", Path: "/orders", As: "alice", BindRef: "$o1", BindFrom: "/id"})
c.Do(ctx, rec, "op[1] cancel", httporacle.Request{Method: "POST", Path: "/orders/$o1/cancel", As: "alice"})
```

The full HTTP oracle is in [examples/orders/httpapi](examples/orders/httpapi):
three seeded campaigns and a random one (400 histories) run in about 40 ms.

### Database isolation

Every history needs fresh state. `oracle/pgtemplate` clones a migrated
template database per history with `CREATE DATABASE … TEMPLATE` (any
`database/sql` Postgres driver):

```go
tpl := pgtemplate.New(adminDB, "app_template", dsnFor)
tpl.Prepare(ctx, migrate)          // once per test binary
dsn, drop, err := tpl.Clone(ctx)   // once per history
```

Measured clone plus drop on Postgres 17 in Docker (Apple silicon, small
schema): median 38 ms, min 23 ms, max 61 ms over 20 runs
(`TestCloneCost`). Its tests need `ORACLE_PG_DSN` and are skipped without it.

## Gap check

`oracle-gaps` mutates the code oracles own and reports every mutant that no
law rejects. A gap is closed only by a kill or by removing the code; there
are no equivalent mutants.

```sh
go install github.com/mind-vm/go-oracles/cmd/oracle-gaps@latest
oracle-gaps ./...          # in the module to check
```

1. **Discovery:** oracle test files (`*_oracle_test.go`) are parsed; each
   `oracle.Property` literal gives its `ID` and `Owns` (literals, read
   statically). `Owns` names packages or functions
   (`example.com/app/orders.(*Service).Cancel`).
2. **Baseline:** the owning tests run twice under `ORACLE_GAPS=1` (only the
   seeded, fixed, constructed and enumerated campaigns), the first time with
   coverage of the owned packages. An oracle that fails or flakes at
   baseline judges no mutant.
3. **Mutants** of owned functions: comparison, equality, logical and
   arithmetic operators, negated conditions, booleans, integer constants,
   removed calls and assignments, a removed lock with its deferred unlock,
   `return err` → `return nil`, and `http.Status*` constants. `probe.*`
   calls are never mutated.
4. **Runs:** each reached mutant runs the owning tests with
   `go test -overlay`, in parallel. Code the baseline never ran is
   `not-reached` without a run.
5. **Classification:** `killed` only by an `ORACLE_VIOLATION` of an owning
   oracle. Gaps are `not-reached`, `survived`, `crashed` (an oracle error or
   a crash of the test binary), `unregistered-kill` (a failure without an
   owning law) and `timeout`; `invalid` mutants do not compile and `blocked`
   ones have no healthy owner.
6. **Report:** `.oracle-gaps/summary.md` (each gap with its diff, location,
   owners and what to add), `results.json` and logs.

Flags: `-out`, `-jobs`, `-timeout`, `-only <ids>`, `-max-mutants`, `-list`,
`-fail-on-gaps`. Exit codes: 0 completed (gaps may be open), 1 gaps with
`-fail-on-gaps`, 2 refused, 3 internal error.

On the four example oracles, 94 mutants run in about a minute: 81 killed,
3 invalid, and 10 gaps the oracles cannot close yet. Eight are removed locks
in code whose laws judge one client at a time (their limits say so, see
[Concurrent histories](#concurrent-histories)), and two are the 500 branch
for unknown errors, which the service never returns. The payments oracle
kills every mutant of its code, removed locks included.

Not yet: an `extra-work` bound (a mutant that only gets slower), coverage per test
instead of per run, and mutant schemata.

## Reach

Production marks the states the laws depend on with `probe.Hit`:

```go
if o.Status == StatusCancelled {
	probe.Hit("orders.cancel.already-cancelled")
	return Order{}, ErrConflict
}
```

Without the build tag `oracleprobe`, `Hit` is an empty function the compiler
removes. Under `go test -tags oracleprobe ./...`, `oracle.Run` records the
probes each history hits and fails a constructed history that does not enter
the states it names in `Enters`; probes outside `States` and `Measured` are
logged. The gap check always builds with the tag and never mutates a probe.

## Concurrent histories

`oracle/linearize` judges what happens when requests overlap. A
`linearize.Plan` runs ops one after another (`Before`), then several clients
at once, each its own ops in order (`Clients`), then again one after another
(`After`). `linearize.Drive` runs the plan against a fresh system per attempt
and records one `Event` per op with its call and return time on a logical
clock. `linearize.Check` uses [porcupine](https://github.com/anishathalye/porcupine)
to search for an order of the ops that respects real time and in which the
sequential model gives every observed output; if there is none, the attempt
is not linearizable and the law is violated.

```go
Driver: func(ctx context.Context, p m.Plan, rec *oracle.Recorder) {
	linearize.Drive(ctx, rec, p, linearize.Options{Attempts: 10, Jitter: latency},
		func() linearize.Invoke[m.Op, m.Result] {
			svc := payments.NewService(newGateway())
			return func(ctx context.Context, op m.Op) m.Result { return result(svc.Pay(ctx, op.Key, op.Order, op.Amount)) }
		})
},
Check: func(_ m.Plan, spec m.Spec, tr oracle.Trace) oracle.Verdict {
	return linearize.Check(spec, tr)
},
Bounds: oracle.Bounds{Retries: 5},
```

The model is a `linearize.Model{Init, Step}`: the law as a sequential state
machine, written without the code. `Model` of the property returns it.

A race shows only in some interleavings, so:

- `Options.Attempts` runs the plan several times, `Options.Jitter` spreads
  the clients' requests, and the clients start behind a barrier.
- `Bounds.Retries` reruns a passing history during shrinking once the
  campaign has seen a failure, so rapid keeps a schedule-dependent failure
  and shrinks it instead of calling the test flaky.
- Every violation has the checkpoint `linearizable`, so the failure message is
  the same whichever interleaving showed it.
- An op that does not return within `Options.Timeout` (2 s by default) is
  recorded as `linearize.NoAnswer`, a panic as `oracle.Panic`; the check
  rejects both, so a deadlock is a violation, not a hanging test.

[examples/payments](examples/payments) is an idempotent payment endpoint in
front of a slow card gateway. Its law: a request repeated with the same key
returns the first result without a second charge, a paid order is rejected
for every other key, a declined charge leaves the order unpaid. Both
calibrations are races: the textbook check-then-charge implementation (as a
mutant driver) charges twice when the same key arrives during the charge.
Treating a pending charge as paid is found and shrunk to two clients:

```
observed (by call time, [call, return] on the logical clock):
  [  1,  4] client 1 pay k2 o2 5000 → declined
  [  2,  3] client 0 pay k1 o2 10 → already_paid
  [  5,  6] seq      charges → []
longest order the model explains (1 of 3 ops):
  client 1 pay k2 o2 5000 → declined
none of the ops that could come next matches the model (-want +got):
  client 0 pay k1 o2 10 → already_paid
      paymentsmodel.Result{
    - 	Code:     "ok",
    + 	Code:     "already_paid",
```

The gap check kills every mutant of the payment service, including removed
unlocks and a removed `close` (deadlocks, now `NoAnswer`). It found one real
gap on the way: the generator never drew the amount 1, so `amount <= 0` and
`amount <= 1` were indistinguishable. The five `remove-lock` gaps in
`examples/orders` remain: its critical sections do no I/O, so the window for
a race is a few instructions wide. That is the race detector's ground; the
orders laws name concurrency in their limits.

Black-box mode needs no extra code: `httporacle.Client{BaseURL: …}` drives a
running server instead of a handler, without probes and without the gap check.

## oraclelint

`oraclelint` (a go/analysis analyzer) enforces what review would otherwise
have to:

| Rule | Check |
|---|---|
| ORC-001 | `ID` and the law's statement, authority, limits and status are non-empty literals; IDs are unique in a package |
| Owns | a non-empty literal list of string literals, as the gap check reads it |
| ORC-002 | the model lives in its own package or a `model_*.go` file and imports no owned package, also transitively |
| Driver | the driver calls neither the model nor the check |
| Data | an observed value's static type has no pointers, functions, channels or unexported fields |
| ORC-003 | the test function that builds an oracle has a doc comment stating the law and its limits |
| ORC-015 | `probe.Hit` takes a constant name, and every state in `States` and `Measured` has a `probe.Hit` in owned code |

```sh
go install github.com/mind-vm/go-oracles/cmd/oraclelint@latest
oraclelint ./...
```

## Checklist and agent skill

[docs/oracle-checklist.md](docs/oracle-checklist.md) is the review rubric:
the ORC requirements of TanStack Oracles, written for Go, each with what
enforces it. [skills/go-oracles](skills/go-oracles) is the workflow for
coding agents (set up, explore, probe, propose laws, write, close gaps,
review) with an API reference by task; [docs/agents.md](docs/agents.md)
says how to install it in Claude Code, Codex and other agents.

## Roadmap

Done in v0.1: the core, HTTP routes, database isolation, the gap check,
reach probes, `oraclelint`, concurrent histories and the agent skill. The
decisions behind them are in [docs/design.md](docs/design.md), and changes
per version in [CHANGELOG.md](CHANGELOG.md).

Next:

- **Real-world pilot.** Run the method on a production route group and feed
  back what the API misses.
- **HTTP helper for concurrent histories.** An `Invoke` can call
  `httporacle.Client.Do` today, with `Refs` set before the clients start.
- **Faster gap check.** Mutant schemata, coverage per test, and the
  `extra-work` bound.

## Development

```sh
go vet ./...
go test -race ./...
go test -race -tags oracleprobe ./...
go run ./cmd/oraclelint ./examples/...   # the framework's own tests use fixture oracles
go run ./cmd/oracle-gaps ./examples/...  # gap check on the examples, about a minute

# with Postgres for oracle/pgtemplate
docker run -d --rm --name go-oracles-pg -e POSTGRES_PASSWORD=oracle -p 55432:5432 postgres:17-alpine
ORACLE_PG_DSN='postgres://postgres:oracle@localhost:55432/postgres?sslmode=disable' go test ./oracle/pgtemplate
```

## License and credits

MIT, see [LICENSE](LICENSE). The method, the terms and the ORC checklist come
from [TanStack Oracles](https://github.com/TanStack/oracles) (MIT,
© Tanner Linsley); this project is not affiliated with TanStack.
