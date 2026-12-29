# Guide: writing your first oracle

This guide builds a complete oracle step by step, runs it, reads a
violation, and closes the gaps the gap check finds. The code is
[examples/quickstart](../examples/quickstart): a wallet whose balance never
goes below zero. Every snippet below is taken from there and runs in CI.

Reference for the parts this guide only touches: the [README](../README.md)
(HTTP, reach, gap check, concurrency, oraclelint),
`go doc github.com/mind-vm/go-oracles/oracle` and its subpackages, and the
review rubric [oracle-checklist.md](oracle-checklist.md). Coding agents
start at [agents.md](agents.md).

## 0. Install

```sh
go get github.com/mind-vm/go-oracles@latest
go install github.com/mind-vm/go-oracles/cmd/oracle-gaps@latest
go install github.com/mind-vm/go-oracles/cmd/oraclelint@latest
```

Go 1.25 or newer. The library pulls in
[rapid](https://github.com/flyingmutant/rapid) (histories and shrinking),
[go-cmp](https://github.com/google/go-cmp) (diffs) and
[porcupine](https://github.com/anishathalye/porcupine) (linearizability).

## 1. The terms in one table

| Term | In go-oracles | What it is |
|---|---|---|
| Law | `oracle.Law{Statement, Authority, Limits, Status}` | a promise, where it comes from, and what it does not cover |
| History | your type `H` | a sequence of actions a user could take |
| Plan | your type `P`, `Resolve func(H) P` | the history with plan rules applied (often the same type) |
| Model | `Model func(P) E` | the expected result, derived from the plan alone, without the production code |
| Driver | `Driver func(ctx, P, *oracle.Recorder)` | runs the plan against the real code and only **records** observations |
| Check | `Check func(P, E, oracle.Trace) oracle.Verdict` | the only judge: compares expectation and trace |
| Calibration | `oracle.Calibration` | a known wrong answer the check must reject |
| State, probe | `States`, `probe.Hit` | boundary states the law depends on, marked in production |
| Gap | `oracle-gaps` | a mutant of owned code that no law rejects |

The split is the point: the driver cannot judge (it returns nothing), the
model cannot peek (it must not import the code it judges), and only the check
reports a violation.

## 2. The code under test

```go
// examples/quickstart/wallet.go (excerpt)
func (w *Wallet) Withdraw(amount int) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if amount <= 0 {
		probe.Hit("wallet.amount.invalid")
		return w.balance, ErrInvalidAmount
	}
	if amount > w.balance {
		probe.Hit("wallet.withdraw.insufficient")
		return w.balance, ErrInsufficientFunds
	}
	w.balance -= amount
	return w.balance, nil
}
```

`probe.Hit` marks a boundary state. Without the build tag `oracleprobe` it
compiles to nothing.

## 3. State the law

Write the promise as a "For every …" sentence that a reader could use to
predict an answer without reading the code. Name its **authority** (the
contract section or the decision, with who and when) and its **limits**.

```go
Law: oracle.Law{
	Statement: "For every op sequence the balance moves by exactly each positive amount, never goes below zero, refused ops change nothing, and every answer carries the balance.",
	Authority: "examples/quickstart/README.md#contract",
	Limits:    []string{"one client at a time", "no overflow", "no currencies"},
	Status:    oracle.Adopted,
},
```

Only an `oracle.Adopted` law runs. A law you propose but nobody decided is
`oracle.Open` (a question) or `oracle.Observed` (production does it); both
are skipped and protect nothing. Production output is evidence, never
authority: when production and the law disagree, a human decides which one
is wrong.

Put the law, its authority, its limits and how the model works in the doc
comment of the test function as well; `oraclelint` requires it (ORC-003).

## 4. Write the model

The model lives in its own package or in a `model_*.go` file and imports
nothing it judges (ORC-002). It is the law as a small program, written from
the statement:

```go
// examples/quickstart/model_wallet_test.go
type Op struct {
	Kind   string // deposit | withdraw | balance
	Amount int    // unused by balance
}

type Result struct {
	Code    string // ok | invalid_amount | insufficient_funds
	Balance int
}

func checkpoint(i int, op Op) string { return fmt.Sprintf("op[%d] %s", i, op.Kind) }

func model(p []Op) oracle.Trace {
	balance := 0
	var out oracle.Trace
	for i, op := range p {
		var r Result
		switch {
		case op.Kind == "balance":
			r = Result{Code: "ok", Balance: balance}
		case op.Amount <= 0:
			r = Result{Code: "invalid_amount", Balance: balance}
		case op.Kind == "deposit":
			balance += op.Amount
			r = Result{Code: "ok", Balance: balance}
		case op.Amount > balance:
			r = Result{Code: "insufficient_funds", Balance: balance}
		default:
			balance -= op.Amount
			r = Result{Code: "ok", Balance: balance}
		}
		out = append(out, oracle.Observation{Checkpoint: checkpoint(i, op), Value: r})
	}
	return out
}
```

A **checkpoint** names where the contract owes a fact (`op[1] withdraw`).
Model and driver must use the same names; the violation report points at
them.

Observations are plain data: no pointers, functions, channels or unexported
fields. Map production's answer to a small result type that says what the
contract promises (here a code and a balance), not to production's internal
structs.

## 5. Generate histories

```go
func genHistory() *rapid.Generator[[]Op] {
	op := rapid.Custom(func(t *rapid.T) Op {
		return Op{
			Kind:   rapid.SampledFrom([]string{"deposit", "withdraw", "balance"}).Draw(t, "kind"),
			Amount: rapid.IntRange(-1, 5).Draw(t, "amount"),
		}
	})
	return rapid.SliceOfN(op, 1, 20)
}
```

Keep the value space small. Small amounts make the boundaries (zero, exactly
the balance, one more) likely, and rapid shrinks a failure to the shortest
history. The generator must be able to produce every history the law speaks
about (ORC-004); what it leaves out belongs in the limits.

## 6. Write the driver

The driver runs the plan against a **fresh** system and records one
observation per op. It returns nothing.

```go
func drive(_ context.Context, p []Op, rec *oracle.Recorder) {
	w := wallet.New()
	for i, op := range p {
		var balance int
		var err error
		switch op.Kind {
		case "deposit":
			balance, err = w.Deposit(op.Amount)
		case "withdraw":
			balance, err = w.Withdraw(op.Amount)
		case "balance":
			balance = w.Balance()
		}
		rec.Observe(checkpoint(i, op), result(balance, err))
	}
}
```

Errors are answers, not test failures: map them to a code (`result` in the
example), or record them with `rec.ObserveErr`. If production can panic,
wrap the call in `rec.Guard(checkpoint, func() { … })`, which records the
panic as `oracle.Panic`.

## 7. Assemble the property

```go
func TestOracle(t *testing.T) {
	oracle.Run(t, oracle.Property[[]Op, []Op, oracle.Trace]{
		ID:   "wallet.never-negative",
		Law:  oracle.Law{ /* step 3 */ },
		Owns: []string{"github.com/mind-vm/go-oracles/examples/quickstart"},
		Histories: oracle.Histories[[]Op]{
			Generated: genHistory(),
			Seeds:     []uint64{1, 2, 3},
			Constructed: map[string]oracle.Constructed[[]Op]{
				"overdraw": {
					History: []Op{{"deposit", 5}, {"withdraw", 6}, {"balance", 0}},
					Enters:  []string{"wallet.withdraw.insufficient"},
				},
				"zero-amount": {
					History: []Op{{"deposit", 3}, {"deposit", 0}, {"withdraw", -1}},
					Enters:  []string{"wallet.amount.invalid"},
				},
			},
		},
		States: []string{"wallet.withdraw.insufficient", "wallet.amount.invalid"},
		Model:  model,
		Driver: drive,
		Check: func(_ []Op, want oracle.Trace, tr oracle.Trace) oracle.Verdict {
			return oracle.DiffTrace(want, tr)
		},
		Calibrations: []oracle.Calibration[[]Op]{{
			Name: "overdraw succeeds", Law: "wallet.never-negative", History: "overdraw",
			Corrupt: oracle.ReplaceAt("op[1] withdraw", Result{Code: "ok", Balance: -1}),
		}},
	})
}
```

- **`Owns`** names the packages (or functions such as
  `example.com/app/wallet.(*Wallet).Withdraw`) this oracle judges. The gap
  check mutates only these.
- **`Constructed`** histories are written by hand to enter each declared
  state; `Enters` says which. Every state in `States` needs one (ORC-015).
- **`Check`**: `oracle.DiffTrace` compares two traces in order;
  `oracle.Differs(checkpoint, want, got)` compares single values when you
  build the verdict yourself.
- **Calibrations** prove the check is not blind. `Corrupt` falsifies the
  real trace of a named history (`oracle.ReplaceAt`,
  `httporacle.SetStatusAt`, `linearize.SetOutput`); `Driver` instead runs a
  mutant driver, such as production configured wrongly. A calibration the
  check does not reject fails the test.

Put the test in a file named `*_oracle_test.go`. The gap check finds oracles
by that name, and the file should hold only oracles.

## 8. Run it

```sh
go test ./examples/quickstart                      # all campaigns
go test -tags oracleprobe ./examples/quickstart    # also proves reach
oraclelint ./examples/quickstart                   # static rules
```

`oracle.Run` creates these subtests:

```
TestOracle/wallet.never-negative/seeds/1        a rapid campaign per seed, with shrinking
TestOracle/wallet.never-negative/random         a campaign with a random seed
TestOracle/wallet.never-negative/constructed/…  each constructed history
TestOracle/wallet.never-negative/calibration/…  each calibration must be rejected
```

Without `-tags oracleprobe` you see "reach is not verified". With the tag,
each constructed history must hit the probes it names in `Enters`. Run both
in CI.

## 9. Read a violation

Change `amount > w.balance` to `amount >= w.balance` and run the test again.
rapid finds the bug and shrinks it to the shortest history:

```
ORACLE_VIOLATION {"id":"wallet.never-negative","checkpoint":"op[1] withdraw"}
law "wallet.never-negative" violated at "op[1] withdraw": For every op sequence …
replay: go test -run '^TestOracle$/^wallet\.never-negative$/^seeds$/^1$' (the campaign is fixed by seed 1)
history: [{Kind:deposit Amount:3} {Kind:withdraw Amount:3}]
trace:
  op[0] deposit: {Code:ok Balance:3}
  op[1] withdraw: {Code:insufficient_funds Balance:3}
diff: (-want +got)
  wallet_test.Result{
- 	Code:    "ok",
+ 	Code:    "insufficient_funds",
- 	Balance: 0,
+ 	Balance: 3,
  }
```

Read it top down. Which law broke, and where (`op[1] withdraw`). The
shrunk history: deposit 3, withdraw exactly 3. What production answered.
How it differs from the model. The replay line reruns exactly that
campaign.

Then decide. Either production is wrong (fix it), or the law is wrong (a
question for the law's owner, not a quiet edit of the model). rapid stores
the failing input under `testdata/rapid/` and replays it first on the next
run. Delete that folder once the bug is fixed, or add the history to
`Histories.Fixed` as a named regression.

## 10. Close gaps

A passing oracle can still miss bugs. `oracle-gaps` mutates the code in
`Owns` and runs the owning oracle against each mutant. A mutant no law
rejects is a **gap**.

```sh
oracle-gaps ./examples/quickstart
# report: .oracle-gaps/summary.md
```

The first version of the wallet refused invalid amounts with
`return 0, ErrInvalidAmount`, and the driver mapped that error to
`Result{Code: "invalid_amount"}` without a balance. The gap check reported:

```
gap survived wallet.go:29 (constant) return 0, ErrInvalidAmount → return 1, ErrInvalidAmount
gap survived wallet.go:42 (constant) return 0, ErrInvalidAmount → return 1, ErrInvalidAmount
```

Nothing observed the number returned with the error, so any number passed.
There are two honest ways to close such a gap. Either a law owes the value,
or the code goes. The contract decision here was "every answer carries the
balance after the op". That decision changed the law, the model, the
driver's `result`, and production, which now returns `w.balance`. Both
mutants are killed now.

Read the gap kinds like this:

| Kind | Meaning | Close it with |
|---|---|---|
| `not-reached` | no history runs this code | a constructed history that enters it |
| `survived` | the code runs, no law tells the difference | an observation, a history, or a law that owes it; or remove the code |
| `crashed`, `unregistered-kill` | the mutant broke the test, not a law | make the failure an observation (`rec.Guard`, `rec.ObserveErr`) |
| `timeout` | the mutant hangs | bound the work, or a law that owes progress |
| `invalid` | the mutant does not compile | nothing, it is not a gap |

There are no "equivalent mutants". Where you cannot close a gap, the law's
limits must name why. The wallet keeps three gaps: removing a `mu.Lock()`
survives, because every history runs one call at a time. Its limits say
"one client at a time". Laws about concurrent calls use `oracle/linearize`;
see [examples/payments](../examples/payments) and the README section
"Concurrent histories".

## 11. Put it in CI

```yaml
- run: go test -race ./...
- run: go test -race -tags oracleprobe ./...
- run: go run github.com/mind-vm/go-oracles/cmd/oraclelint@latest ./...
# optional, slower: fail the build on open gaps
- run: go run github.com/mind-vm/go-oracles/cmd/oracle-gaps@latest -fail-on-gaps ./...
```

The gap check costs one `go test` run per mutant, in parallel (`-jobs`).
Pin the version with `@vX.Y.Z` instead of `@latest` in CI, or add the tools
to your module with Go's `tool` directive.

## 12. Next steps

- **HTTP routes:** `oracle/httporacle` drives an `http.Handler` (or a base
  URL) and handles server-generated IDs with symbols (`$o1`), masks and
  multisets. Example: [examples/orders/httpapi](../examples/orders/httpapi).
- **A real database per history:** `oracle/pgtemplate`.
- **Concurrent requests, idempotency, retries:** `oracle/linearize`.
  Example: [examples/payments](../examples/payments).
- **Many histories of a small space:** `Histories.Enumerated` runs all of
  them, without shrinking.

## Troubleshooting

| Symptom | Cause |
|---|---|
| The oracle is skipped | the law's `Status` is not `oracle.Adopted` |
| "failed after 0 tests" | rapid replays an old failfile from `testdata/rapid/`; delete it once the bug is fixed |
| an ID in a response shows as a number, not as `$o1` | production returns numeric IDs: name the field in `httporacle.Client.IDs` |
| rapid says "flaky test" | the failure depends on scheduling or shared state: give each history a fresh system; for concurrency set `Bounds.Retries` |
| "observation … is not plain data" | the recorded value holds a pointer, func, channel or unexported field; record a small result struct |
| a constructed history "does not enter" a state | under `-tags oracleprobe` its `probe.Hit` never fired: fix the history or the probe |
| the gap check reports `blocked` | the owning oracle fails or flakes at baseline; make it pass twice in a row first |
