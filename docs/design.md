# Design

Why go-oracles is built the way it is. Use the [guide](guide.md) to learn to
write oracles and the [README](../README.md) as the reference. This document
covers the goals, the decisions behind them and the known limits.

## Goals

go-oracles gives Go code a test method in which coding agents and developers:

1. state **promised behavior as laws**, each with a statement, an authority
   and its limits;
2. judge **the real implementation against an independent model**, on
   generated histories that shrink to a minimal failure;
3. **test the test itself**: calibrations show that known wrong answers are
   rejected, and reach shows that the critical states are actually entered;
4. **find gaps systematically**: the gap check mutates the code an oracle
   owns, and every mutant that no law rejects is a gap to close.

The main use case is **stateful HTTP routes**: CRUD with status
transitions, auth, billing, quotas, idempotency. Plain domain services are
the second.

### Non-goals

- **A 1:1 port of `@tanstack/oracles`.** The method, the terms and the ORC
  checklist IDs are taken over. The API is idiomatic Go.
- **A gap check for systems in other languages.** Black-box mode
  (`httporacle.Client.BaseURL`) judges any HTTP server, but without probes
  and without mutants.
- **Formal verification, UI or browser testing.**

### Existing Go tools

| Tool | Covers | Missing for this method |
|---|---|---|
| [rapid](https://github.com/flyingmutant/rapid) | property-based testing, state machines, shrinking | laws, calibration, reach, gap check |
| [gremlins](https://github.com/go-gremlins/gremlins), go-mutesting | mutation testing | any test failure counts as a kill, not only a law violation; no ownership |
| [porcupine](https://github.com/anishathalye/porcupine) | linearizability checking | generation, the model workflow |
| `testing/fuzz` | coverage-guided fuzzing | model comparison, stateful histories |

go-oracles builds on rapid for generation and shrinking and on porcupine
for linearizability. It adds the law, calibration, reach, the gap check and
the agent workflow.

## Terms

Terms come from the TanStack Oracles glossary, one term per concept.

| Term | Meaning |
|---|---|
| **Law** | a promised behavior, stated so that one could predict an observation without reading the code |
| **Authority** | where the law comes from: a contract section or a decision (who, when). Production output is evidence, never authority |
| **Limits** | what the law explicitly does not establish |
| **Status** | `adopted` (authority confirmed), `observed` (production does it, nobody decided), `open` (a question for the owner). Only `adopted` laws run |
| **History** | a starting state and a sequence of actions |
| **Plan** | the concrete actions from `Resolve(history)`; never contains expected results |
| **Model** | a pure function from plan to expected result, independent of the code |
| **Driver** | runs the plan against the real entry point and records observations; returns nothing, so it cannot judge |
| **Observation, trace** | a recorded public fact (plain data) at a checkpoint; the trace is the ordered list |
| **Check** | compares trace and model; only the check reports a violation |
| **Allowed set** | the answers a contract leaves free, such as an unordered list |
| **Calibration** | a named wrong answer (a corrupted trace or a mutant driver) that a law must reject |
| **Reach** | declared states that a constructed history must provably enter (through probes) |
| **Owns** | the production packages or functions an oracle answers for; the gap check mutates only these |
| **Kill, survivor, gap** | a mutant a law rejects; one no law rejects; a survivor is a gap |

**No exits.** There are no "equivalent mutants". A survivor means a missing
history, observation or law, or dead code. A gap closes only by a kill or by
removing the code. Where neither is possible, the law's limits must say why.

## Architecture

```
oracle/              core: Property, Law, Run, Recorder, Verdict, Calibration
oracle/httporacle/   HTTP driver: symbolic references, masking, allowed sets
oracle/pgtemplate/   a fresh Postgres database per history
oracle/probe/        reach probes, empty without the build tag oracleprobe
oracle/linearize/    concurrent histories, linearizability via porcupine
cmd/oracle-gaps/     gap check (internal/gaps): discovery, mutants, report
cmd/oraclelint/      static rules (analysis/oraclelint)
skills/go-oracles/   the agent workflow and API reference
```

Flow per history:

```
generator (rapid) → history → Resolve → plan
                                         ├─► Model(plan)        → expected
                                         └─► Driver(plan, rec)  → trace
                                 Check(plan, expected, trace)   → verdict
                                 violation → rapid shrinks the history → replay line
```

## Decisions

### Our own plan type instead of `rapid.StateMachine`

A history is a plain value (`[]Op` or a struct) drawn by a rapid generator.
The plan and the model stay explicit and printable, and a history can be
replayed, constructed by hand or enumerated. `rapid.StateMachine` would hide
the plan inside method calls.

### The driver returns nothing

`Driver` has no return value and gets only a `Recorder`, so it cannot judge.
The recorder accepts plain data only. Pointers, functions, channels and
unexported fields are rejected, and values are deep-copied, so an
observation cannot alias production state. Production errors and panics are
observations (`ObserveErr`, `Guard`), not test failures.

### Model independence is enforced, not just reviewed

In TanStack Oracles, model independence is a review item. In Go,
`oraclelint` checks it. The model lives in its own package or a `model_*.go`
file, and it must not import owned packages, transitively. The driver must
not call the model or the check. The law must be literal and documented in
place.

### A kill needs a law

The gap check counts a mutant as killed only when an owning oracle reports
`ORACLE_VIOLATION`. A crash, a timeout or a failure without the marker is a
gap of its own kind (`crashed`, `timeout`, `unregistered-kill`). Otherwise a
panic in a test helper would count as protection.

### Mutants run through `go test -overlay`

Each mutant is an overlay file. That needs no copy of the repository and
runs in parallel, at the cost of one compile per mutant. Coverage of a
baseline run skips code no history reaches. On the examples, 94 mutants run
in about a minute. Mutant schemata (all mutants in one binary, chosen by an
environment variable) are deferred until that is too slow.

### A database per history from a template

Every history needs fresh state, or it flakes and shrinks badly.
`pgtemplate` clones a migrated template with `CREATE DATABASE … TEMPLATE`.
We measured a median of 38 ms per clone and drop on Postgres 17. That is
fast enough for hundreds of histories and keeps real SQL semantics.
Transaction rollback would be faster, but only works where handlers accept
an injected transaction. In-memory fakes fit pure domain logic.

### Server-generated values never reach the model

IDs, timestamps and ETags are unpredictable, and the model must not read
them from production. A plan names resources by symbols (`$o1`), the HTTP
client binds them to real IDs and maps the IDs in responses back to
symbols. Inside a string, only a whole ID is replaced, never a part of a
longer word or number. A JSON number becomes a symbol only in the fields
`Client.IDs` names (and at `BindFrom`), because a count can equal an ID by
chance. Values the contract leaves free are masked, and unordered lists
are compared as multisets.

### Concurrency: linearizability with retries

A concurrent law is checked by porcupine against a sequential model. Every
attempt runs on a fresh system: clients start behind a barrier, with random
jitter, and the plan runs several times. A race shows only in some
interleavings, so rapid would call it flaky while shrinking.
`Bounds.Retries` reruns a passing candidate once the campaign has seen a
failure. Every violation has the same checkpoint, `linearizable`, so the
failure message stays stable. An op that never returns is recorded as
`NoAnswer`, which makes a deadlock a violation and not a hanging test.

Removed locks in critical sections without I/O usually survive: the window
for a race is a few instructions wide. That is the race detector's ground,
and laws over such code name concurrency in their limits.

## Agent workflow

The skill in `skills/go-oracles` takes an agent through these steps:

1. set up
2. explore
3. probe
4. propose laws
5. write the oracle
6. close gaps
7. review against the checklist

Two rules hold throughout: expectations come from the authority, never from
production output; and humans adopt laws. When a law goes red, the agent
shows the failure, and a human decides whether production or the law is
wrong.

## Known limits

| Limit | Effect | Mitigation |
|---|---|---|
| The model copies production logic | the oracle confirms bugs | `oraclelint` import rules, mandatory calibrations, review of models |
| Gap check cost (one compile per mutant) | slow on large owned code | coverage filter, `-only`, small `Owns` per route group, schemata later |
| Many survivors on a large `Owns` | frustration | cut `Owns` per route group, close gaps incrementally |
| Laws without real authority | tests cement accidental behavior | `observed` and `open` laws do not run; authority is required |
| Narrow races | `remove-lock` survives without I/O in the critical section | race detector; limits name concurrency |

## Sources

- TanStack Oracles: https://tanstack.com/oracles/latest and
  https://github.com/TanStack/oracles (glossary, `oracle-checklist.md`, gap
  check and replay reference); introduction:
  https://tanstack.com/blog/introducing-tanstack-oracles
- rapid: https://github.com/flyingmutant/rapid
- porcupine: https://github.com/anishathalye/porcupine
- gremlins: https://github.com/go-gremlins/gremlins
