# Oracle checklist (Go)

The review rubric for go-oracles. IDs and titles follow the
[TanStack Oracles checklist](https://github.com/TanStack/oracles/blob/main/packages/oracles/docs/oracle-checklist.md)
so findings mean the same in both projects; the text is our own, written for
Go. "Enforced by" names what fails when a requirement is broken; "review" means
only a reviewer catches it.

A review of a new or changed oracle records each requirement as met, not
applicable (with the reason), or open.

| ID | Requirement | Enforced by |
|---|---|---|
| ORC-001 | **Contract authority and limits.** Every law states what it promises (`Law.Statement`), where the promise comes from (`Law.Authority`: a contract section or a named decision with a date) and what it does not establish (`Law.Limits`). Production output is evidence, never authority. Only an `adopted` law runs. | `oracle.Run` (non-empty fields, status), `oraclelint` (literal law) |
| ORC-002 | **Independent judgment.** The model derives expected results from the plan alone, without the code it judges. It lives in its own package or a `model_*.go` file and imports no owned package. The driver calls the real entry point. | `oraclelint` (imports, placement), review (the model is not a copy of production logic) |
| ORC-003 | **Distinguishable responsibilities.** The oracle reads as a literate program: a doc comment states the law, its authority and limits, and how the model works. Model, history grammar, driver and check stay separate, and only the check reports a violation. | `oraclelint` (doc comment, driver calls neither model nor check), types (`Driver` returns nothing) |
| ORC-004 | **History grammar.** The generator can produce every history the law speaks about. Narrowing the generator is a contract change: name the histories it removes in the limits. | review, `oracle-gaps` (`not-reached`) |
| ORC-005 | **Production path and observation.** The driver goes through the entry point the contract names and records the promised fact at the checkpoint where it is owed. Observations are plain data. Production errors and panics are observations (`ObserveErr`, `Guard`), not test failures. | `Recorder` (data check, deep copy), `oraclelint` (static data check), review |
| ORC-006 | **Checker calibration.** Each law has at least one calibration: a plausible wrong answer (a corrupted trace or a mutant driver) that the check must reject. A surviving mutant is a gap. | `oracle.Run` (calibration subtests), `oracle-gaps` |
| ORC-007 | **Fixed and random campaigns, direct replay.** The same property runs under fixed seeds and a random seed; every failure prints a replay line. Use `oracle.Run`, not a bare `rapid.Check`, in oracle files. | `oracle.Run`, review |
| ORC-008 | **Stateful-model minimality.** Adding, removing, merging or splitting model state needs a history that tells the states apart. | review |
| ORC-009 | **Vocabulary mapping.** Where the model joins or splits production concepts (symbols for IDs, codes for errors), the oracle says how they map. | review |
| ORC-010 | **Failure fidelity and cleanup.** A failure reports the first violated law and checkpoint; shrinking keeps them. Drivers release what they open (servers, databases) even on failure. | `oracle.Run` (stable failure headline for rapid; `Bounds.Retries` for failures that depend on scheduling), `linearize.Check` (one checkpoint for every interleaving), review |
| ORC-011 | **Independent second formulation.** When a reviewer names a fault that model and production could share, add a second formulation that would catch it, or record why not. | review |
| ORC-012 | **Review evidence.** A claim that an oracle is new, repaired or fully reviewed records the outcome of every requirement here and the `oracle-gaps` result. | review |
| ORC-013 | **Distinguishing witness for a boundary.** A law about a threshold or range has a history at the boundary and one next to it that a wrong boundary would answer differently. | review, `oracle-gaps` (comparison mutants) |
| ORC-014 | **Controlled premises.** When a fake supplies a premise the law depends on (a clock, a payment provider), name it, and point to a witness with the real provider or list the claim in the limits. | review |
| ORC-015 | **Declared reach.** The property declares the states its laws depend on (`States`), each marked by `probe.Hit` in owned code, and a constructed history enters each one. A fixed history is a regression, not reach. | `oracle.Run` under `-tags oracleprobe`, `oraclelint` (every state has a probe) |
| ORC-016 | **Law-only oracle files.** `*_oracle_test.go` files hold oracles only; example-based unit tests live elsewhere, and regressions are fixed histories of the same property. | review |

The gap check adds one rule of its own, **no exits**: there are no equivalent
mutants. A gap is closed by a kill or by removing the code; a gap that cannot
be closed either way is a framework bug to report.
