# Changelog

## v0.2.0 (2026-12-29)

- **HTTP** (`oracle/httporacle`): `Request.Header` sends extra headers, such
  as `Idempotency-Key`. `Client.Tokens` observes opaque values that change or
  repeat, such as content hashes, as `$token1`, `$token2`, …. `Client.Do`
  returns the observed response, so a driver can send on what it read. A
  create that answers with an ID that already has a symbol, as an idempotent
  retry does, is observed with that symbol instead of an oracle error.
- **Gap check** (`cmd/oracle-gaps`): works in a `go.work` workspace; it took
  the first module of the workspace for the one to check.

## v0.1.0 (2026-12-29)

First public version. The API may still change in minor versions before
v1.

- **Core** (`oracle`): `Property` and `Run` with laws (statement,
  authority, limits, status), seeded, random, fixed, constructed and
  enumerated histories, shrinking through rapid, an independent model, a
  recording driver, the check, calibrations (corrupted trace or mutant
  driver), replay lines and the `ORACLE_VIOLATION` marker. Observations are
  plain data. Production errors and panics are observations.
- **HTTP** (`oracle/httporacle`): in-process or black-box client, symbolic
  references for server-generated IDs (strings or JSON numbers, `Client.IDs`),
  masking, multisets for unordered lists. In-process handlers get a request
  as `net/http` gives it to a server, with a non-nil body.
- **Database isolation** (`oracle/pgtemplate`): a Postgres database per
  history, cloned from a migrated template.
- **Reach** (`oracle/probe`): `probe.Hit` marks boundary states. Under
  `-tags oracleprobe`, constructed histories must enter the states they name.
- **Concurrency** (`oracle/linearize`): concurrent histories checked for
  linearizability with porcupine. Retries while shrinking
  (`Bounds.Retries`). Deadlocks are recorded as violations.
- **Gap check** (`cmd/oracle-gaps`): AST mutants of owned code run with
  `go test -overlay`. Only a law kills a mutant. The report comes as
  Markdown and JSON.
- **Lint** (`cmd/oraclelint`): literal laws and `Owns`, model independence,
  a driver that does not judge, plain-data observations, documented laws,
  probes for declared states.
- **Docs**: a step-by-step guide, the design, the ORC checklist, and the
  agent skill as a Claude Code plugin (also usable from Codex and other
  agents).
- **Examples**: quickstart (wallet), orders (service and HTTP), payments
  (concurrent idempotency).
