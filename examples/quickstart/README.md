# Example: quickstart

The smallest complete oracle, explained step by step in
[docs/guide.md](../../docs/guide.md).

## Contract

This section is the authority of the law `wallet.never-negative`.

A wallet starts at zero.

- A deposit of a positive amount adds it.
- A withdrawal of a positive amount takes it out, unless the balance would
  go below zero. Then it is refused with `insufficient_funds`.
- A non-positive amount is refused with `invalid_amount`.
- A refused call changes nothing.
- Every answer carries the balance after the call, including a refusal.

Not covered: concurrent calls, overflow, currencies.

```sh
go test -tags oracleprobe ./examples/quickstart
oracle-gaps ./examples/quickstart
```
