# Example: payments

An idempotent payment endpoint (`payments.go`) in front of a slow card
gateway, judged under concurrent requests with `oracle/linearize`. The model
is in `paymentsmodel/`.

## Contract

This section is the authority of the law `payments.idempotent-pay`.

`Pay(key, order, amount)` charges an order once.

- A request repeated with the same key and the same order and amount
  returns the first result and never charges again, even while the first
  request is still running.
- A key used again for another order or amount is rejected (`key_reused`).
- A paid order is rejected for every other key (`already_paid`).
- A declined charge is reported as `declined` and leaves the order unpaid,
  so another key can pay it.
- A non-positive amount is rejected (`invalid_amount`).
- The gateway sees exactly one charge per paid order.

Concurrent requests behave as if they ran one at a time, in an order that
respects real time.

Not covered: more than one process; gateway timeouts (the test gateway only
declines amounts above 999); refunds.

## Oracle

```sh
go test -tags oracleprobe ./examples/payments
oracle-gaps ./examples/payments
```

Both calibrations are races. One is the textbook check-then-charge
implementation, run as a mutant driver, which charges twice when the same key
arrives during the charge. The gap check kills every mutant of
`payments.go`, removed unlocks included (those deadlock, which the oracle
records as `linearize.NoAnswer`).
