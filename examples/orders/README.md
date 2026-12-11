# Example: orders

An in-memory order service (`orders.go`) with an HTTP API (`httpapi/`), and
two oracles that judge it: one through the service, one through the routes.
The model, `oraclemodel/`, imports neither.

## Contract

This section is the authority of both laws.

### Lifecycle

An order is created `open`. It can be paid while open, and cancelled while
open or paid. A cancelled order stays cancelled: a second cancel is a
conflict, and so is paying an order that is not open. Another user's order
does not exist for the caller: every access is "not found", never
"forbidden", so its existence is not revealed.

### HTTP

```
POST /orders              201 order, Location: /orders/{id}
GET  /orders              200 {"orders": [order…]}, in any order
GET  /orders/{id}         200 order | 404
POST /orders/{id}/pay     200 order | 404 | 409
POST /orders/{id}/cancel  200 order | 404 | 409
```

`GET /orders` lists exactly the caller's orders. An order is
`{"id", "owner", "status", "created_at"}`. `created_at` is
free. Errors are `{"error": "not_found" | "conflict"}`. Every response is
JSON. A request without a user (`X-User` header) is
`401 {"error": "unauthenticated"}` and changes nothing.

Not covered: concurrency, pagination, webhooks.

## Oracles

| Law | File | Drives |
|---|---|---|
| `orders.lifecycle` | `orders_oracle_test.go` | the service |
| `orders.http-lifecycle` | `httpapi/httpapi_oracle_test.go` | the routes, through `httporacle` |

```sh
go test -tags oracleprobe ./examples/orders/...
oracle-gaps ./examples/orders/...
```

The gap check leaves seven gaps. The five removed locks survive because the
laws judge one client at a time; their limits say so. The two others are the
500 branch for unknown errors, which the service never returns.
