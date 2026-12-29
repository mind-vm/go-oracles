# go-oracles

Oracle-based testing for Go, following the method of
[TanStack Oracles](https://tanstack.com/oracles/latest).

> Status: **pre-alpha, phases P0 (core) and P1 (HTTP)**. The API will change.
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
  Production errors are observations (`ObserveErr`), not test failures.
- Every declared state is entered by a constructed history (ORC-015).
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

## Roadmap

From the phase plan in [docs/fachkonzept.md](docs/fachkonzept.md#10-phasenplan):

- **P0 Core** (done): `Property`, `Run`, `Recorder`, `Verdict`,
  calibrations, fixed, seeded, random, constructed and enumerated histories.
- **P1 HTTP** (done, pending a real route group): `httporacle` with symbolic
  references, masking, allowed sets; `pgtemplate` for database isolation.
- **P2 Gap check**: `cmd/oracle-gaps` with discovery, baseline, AST mutants
  of owned code, `go test -overlay` runner, classification and report.
- **P3 Hardening**: reach probes (`probe.Hit`, build tag `oracleprobe`),
  `oraclelint` (model independence, required fields), agent skills, mutant
  schemata.
- **P4 optional**: concurrent histories with linearizability checks,
  black-box mode.

Reach is not verified yet: until P3, constructed histories run like fixed ones
and only the declaration rules are checked.

## Development

```sh
go vet ./...
go test -race ./...

# with Postgres for oracle/pgtemplate
docker run -d --rm --name go-oracles-pg -e POSTGRES_PASSWORD=oracle -p 55432:5432 postgres:17-alpine
ORACLE_PG_DSN='postgres://postgres:oracle@localhost:55432/postgres?sslmode=disable' go test ./oracle/pgtemplate
```

## License and credits

MIT, see [LICENSE](LICENSE). The method, the terms and the ORC checklist come
from [TanStack Oracles](https://github.com/TanStack/oracles) (MIT,
© Tanner Linsley); this project is not affiliated with TanStack.
