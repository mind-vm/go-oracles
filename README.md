# go-oracles

Oracle-based testing for Go, following the method of
[TanStack Oracles](https://tanstack.com/oracles/latest).

> Status: **pre-alpha, phases P0–P3** (core, HTTP, gap check, hardening). The API will change.
> Requires Go 1.25.

An oracle states a promised behavior as a **law** (statement, authority,
limits), generates **histories** with [rapid](https://github.com/flyingmutant/rapid),
derives the expected result from an **independent model**, runs the **real
implementation** through a **driver** that only records **observations**, and
lets the **check** alone decide whether the trace violates the law.
**Calibrations** prove that the check rejects known wrong answers. Later
phases add **reach** probes and a **gap check** that mutates the code an
oracle owns: every mutant no law rejects is a gap.

This is not a 1:1 port of `@tanstack/oracles`. The method, the terms and the
ORC checklist IDs are taken over; the API is idiomatic Go. The design is in
[docs/fachkonzept.md](docs/fachkonzept.md) (German).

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

The full example is in [examples/orders](examples/orders). `Run` registers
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
- **Masking:** `Mask` maps a route pattern (`"*"`, `"GET /orders/*"`) to JSON
  pointers (`"/created_at"`, `"/orders/*/created_at"`) whose values become
  `httporacle.Masked`.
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

On the examples, 58 mutants run in about 12 seconds: 50 killed, 1 invalid,
and 7 gaps the oracles cannot close yet: five removed locks (the histories
are sequential; the laws' limits say so) and the 500 branch for unknown
errors, which the service never returns.

Not in v1: the `extra-work` bound (`Bounds.WorkRatio`), coverage per test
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
enforces it. [skills/go-oracles/SKILL.md](skills/go-oracles/SKILL.md) is the
workflow for coding agents (explore, probe, propose laws, write, close gaps,
review); copy the folder into `.claude/skills/` of a project to use it.

## Roadmap

From the phase plan in [docs/fachkonzept.md](docs/fachkonzept.md#10-phasenplan):

- **P0 Core** (done): `Property`, `Run`, `Recorder`, `Verdict`,
  calibrations, fixed, seeded, random, constructed and enumerated histories.
- **P1 HTTP** (done, pending a real route group): `httporacle` with symbolic
  references, masking, allowed sets; `pgtemplate` for database isolation.
- **P2 Gap check** (done, v1): `cmd/oracle-gaps` with discovery, baseline,
  AST mutants of owned code, `go test -overlay` runner, classification and
  report.
- **P3 Hardening** (done): reach probes (`probe.Hit`, build tag
  `oracleprobe`), `oraclelint`, the checklist and the agent skill. Mutant
  schemata are left for when the overlay runner gets too slow.
- **P4 optional**: concurrent histories with linearizability checks,
  black-box mode.

## Development

```sh
go vet ./...
go test -race ./...
go test -race -tags oracleprobe ./...
go run ./cmd/oraclelint ./examples/...   # the framework's own tests use fixture oracles

# with Postgres for oracle/pgtemplate
docker run -d --rm --name go-oracles-pg -e POSTGRES_PASSWORD=oracle -p 55432:5432 postgres:17-alpine
ORACLE_PG_DSN='postgres://postgres:oracle@localhost:55432/postgres?sslmode=disable' go test ./oracle/pgtemplate
```

## License and credits

MIT, see [LICENSE](LICENSE). The method, the terms and the ORC checklist come
from [TanStack Oracles](https://github.com/TanStack/oracles) (MIT,
© Tanner Linsley); this project is not affiliated with TanStack.
