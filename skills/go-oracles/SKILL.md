---
name: go-oracles
description: Oracle testing for Go with go-oracles. Use when setting up go-oracles in a module, writing or changing an oracle (oracle.Property, *_oracle_test.go), closing gaps from oracle-gaps, reviewing an oracle, or finding which Go code deserves one.
---

# go-oracles

An oracle judges real code against a **law** through an independent **model**.
[reference.md](reference.md) is the API by task: property skeleton, recorder,
verdicts, calibrations, probes, HTTP, concurrency, commands. Read it before
writing oracle code. The terms and a worked example are in the guide,
https://github.com/mind-vm/go-oracles/blob/main/docs/guide.md, and exact
signatures are in `go doc github.com/mind-vm/go-oracles/oracle/...`. The
review rubric is the **checklist**,
https://github.com/mind-vm/go-oracles/blob/main/docs/oracle-checklist.md.

Two rules hold in every step:

- **Expectations come from the authority.** A law's expected results come from
  the contract or a human's decision, never from what production returns. When
  a law goes **red**, show the red trace, then decide: production is wrong, or
  the law is a question for its owner.
- **Humans adopt laws.** Write every law you propose with
  `Status: oracle.Open` (a question) or `oracle.Observed` (production does it,
  nobody decided). A human sets `oracle.Adopted`.

## 0. Set up

In the target module, check `go.mod` for `github.com/mind-vm/go-oracles`.
If it is missing, run `go get github.com/mind-vm/go-oracles@latest`. Make
`oraclelint` and `oracle-gaps` runnable, either with `go install
github.com/mind-vm/go-oracles/cmd/{oraclelint,oracle-gaps}@latest` or as
`go run github.com/mind-vm/go-oracles/cmd/<tool>@<version>`.

Done when `oracle-gaps -list ./...` runs in the module.

## 1. Explore

Find candidates: stateful routes and services where a wrong answer costs
money, access or data (status transitions, auth, billing, quotas,
idempotency). Run `oracle-gaps -list ./...` in the module; its unowned
packages are the map of code no oracle judges yet.

Done when you have a short list of candidates, each with the entry point an
oracle would drive and the contract text or owner that could be its
authority.

## 2. Probe

Write throwaway scripts against the real entry point (`httptest` for routes)
to learn its constraints: which inputs it rejects, which values the server
generates, where order is free, which states exist.

Done when you can name, for each candidate, the server-generated values
(they become symbols or masks), the unordered lists (they become
`httporacle.AsMultiset`) and the boundary states (they become `States`).

## 3. Propose laws

For each candidate, write laws as "For every … " sentences, each with an
authority candidate, rival readings and open questions. Hand them to the
human.

Done when every law has an authority the human confirmed, or is marked open
with its question.

## 4. Write the oracle

One `*_oracle_test.go` file per oracle, holding only oracles:

1. A doc comment on the test function: law, authority, limits, and how the
   model works.
2. The model in its own package or a `model_*.go` file, importing nothing it
   judges.
3. A generator for histories; `Resolve` when plan rules apply; a driver that
   calls the real entry point and only records observations
   (`rec.Observe`, `rec.ObserveErr`, `rec.Guard`, `httporacle.Client.Do`);
   a check built from `oracle.DiffTrace` or `oracle.Differs`.
4. `probe.Hit("<state>")` in production at each boundary state, the state in
   `States`, and a constructed history that enters it.
5. At least one calibration per law: a corrupted trace or a mutant driver.

Done when all of these pass:

```sh
go test -tags oracleprobe ./...   # reach verified
oraclelint ./...                  # static rules
```

## 5. Close gaps

Run `oracle-gaps ./<packages>` and read `.oracle-gaps/summary.md`. For each
gap, in order of the report:

- `not-reached`: add a constructed history that enters the code.
- `survived`: find the observation that would show the difference and add
  it, or the history that exposes it, or the law that owes it.
- `crashed`, `unregistered-kill`: make the failure an observation the law
  judges (`rec.Guard`, `rec.ObserveErr`).
- `timeout`: bound the work or add a law that owes progress.

Every gap ends in a kill or in removing the code. Where closing a gap needs a
contract decision, it goes to the human with the mutant's diff; where it
needs a capability the oracle lacks, the law's limits name it. A survived
`remove-lock`, or any law about retries, idempotency or two users acting at
once, calls for concurrent histories: a second property with
`oracle/linearize` (see the README section "Concurrent histories").

Done when `oracle-gaps` reports no gaps, or every remaining gap is named in a
law's limits or handed to the human.

## 6. Review

Apply every requirement of the checklist to the oracle and
record each as met, not applicable (with the reason) or open, together with
the last `oracle-gaps` counts.

Done when every ORC requirement has an outcome.
