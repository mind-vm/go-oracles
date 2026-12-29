package payments_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/mind-vm/go-oracles/examples/payments"
	m "github.com/mind-vm/go-oracles/examples/payments/paymentsmodel"
	"github.com/mind-vm/go-oracles/oracle"
	"github.com/mind-vm/go-oracles/oracle/linearize"
)

// runs is how the driver runs each plan: a race that needs two requests
// inside the gateway's latency shows in nearly every attempt; more attempts
// and a jitter of up to the gateway's latency catch the races that need a
// rarer order of requests.
var runs = linearize.Options{Attempts: 10, Jitter: latency}

// latency is the test gateway's time per charge.
const latency = 200 * time.Microsecond

// Law payments.idempotent-pay
//
// Concurrent payment requests behave as if they ran one at a time in an
// order that respects real time: a request repeated with the same key
// returns the first result and never charges again, even while the first is
// still running; a key used for another order or amount is rejected; a paid
// order is rejected for every other key; a declined charge leaves the order
// unpaid, so another key can pay it; a non-positive amount is rejected. The
// gateway sees exactly one charge per paid order.
//
// Authority: docs/fachkonzept.md, section 10, P4 exit criterion (example law).
// Limits: one process (in-memory state); the gateway only declines amounts
// above m.DeclineAbove and never times out; no refunds.
//
// Model: paymentsmodel.Expect is the sequential law; linearize.Check searches
// for an order of the observed requests that the model explains.
func TestOracle(t *testing.T) {
	oracle.Run(t, oracle.Property[m.History, m.Plan, m.Spec]{
		ID: "payments.idempotent-pay",
		Law: oracle.Law{
			Statement: "Concurrent pay requests are linearizable against the idempotency law: one charge per key and per paid order, repeats return the first result.",
			Authority: "docs/fachkonzept.md#10 (P4 exit criterion, example law)",
			Limits:    []string{"one process", "gateway only declines amounts above 999, never times out", "no refunds"},
			Status:    oracle.Adopted,
		},
		Owns: []string{"github.com/mind-vm/go-oracles/examples/payments"},
		Histories: oracle.Histories[m.History]{
			Generated: genHistory(),
			Seeds:     []uint64{1, 2, 3},
			Constructed: map[string]oracle.Constructed[m.History]{
				"same-key-at-once": {
					History: m.History{Clients: [][]m.Op{{pay("k1", "o1", 10)}, {pay("k1", "o1", 10)}}},
					Enters:  []string{"payments.key.replayed"},
				},
				"key-reused": {
					History: m.History{Before: []m.Op{pay("k1", "o1", 10)}, Clients: [][]m.Op{{pay("k1", "o2", 10)}, {pay("k1", "o1", 20)}}},
					Enters:  []string{"payments.key.reused"},
				},
				"two-keys-one-order": {
					History: m.History{Clients: [][]m.Op{{pay("k1", "o1", 10)}, {pay("k2", "o1", 10)}}},
					Enters:  []string{"payments.order.pending", "payments.order.paid"},
				},
				"declined-then-paid": {
					History: m.History{Before: []m.Op{pay("k1", "o1", 5000)}, Clients: [][]m.Op{{pay("k1", "o1", 5000)}, {pay("k2", "o1", 10)}}},
					Enters:  []string{"payments.charge.declined", "payments.key.replayed"},
				},
				"invalid-amount": {
					History: m.History{Before: []m.Op{pay("k1", "o1", 0), pay("k1", "o1", 10)}},
					Enters:  []string{"payments.amount.invalid"},
				},
			},
		},
		States: []string{
			"payments.amount.invalid", "payments.key.reused", "payments.key.replayed",
			"payments.order.paid", "payments.order.pending", "payments.charge.declined",
		},
		Resolve: m.Resolve,
		Model:   m.Expect,
		Driver:  drive(func(gw payments.Gateway) pays { return payments.NewService(gw) }),
		Check: func(_ m.Plan, spec m.Spec, tr oracle.Trace) oracle.Verdict {
			return linearize.Check(spec, tr)
		},
		// A shrunk history may fail in only some runs; retries keep it.
		Bounds: oracle.Bounds{Retries: 5},
		Calibrations: []oracle.Calibration[m.Plan]{
			{
				Name: "repeat charges again", Law: "payments.idempotent-pay", History: "same-key-at-once",
				Corrupt: linearize.SetOutput[m.Op]("a0 seq[0]", m.Result{Code: "ok", Charges: []string{"o1:10", "o1:10"}}),
			},
			{
				// A mutant driver: the textbook implementation that checks the
				// key, releases the lock for the slow charge and stores the
				// result afterwards.
				Name: "check then charge", Law: "payments.idempotent-pay", History: "same-key-at-once",
				Driver: drive(func(gw payments.Gateway) pays { return &checkThenCharge{gw: gw, keys: map[string]payments.Payment{}} }),
			},
		},
	})
}

func pay(key, order string, amount int) m.Op {
	return m.Op{Kind: "pay", Key: key, Order: order, Amount: amount}
}

func genHistory() *rapid.Generator[m.History] {
	op := rapid.Custom(func(t *rapid.T) m.Op {
		return pay(
			rapid.SampledFrom([]string{"k1", "k2", "k3"}).Draw(t, "key"),
			rapid.SampledFrom([]string{"o1", "o2"}).Draw(t, "order"),
			rapid.SampledFrom([]int{10, 20, 5000, 0, 1}).Draw(t, "amount"),
		)
	})
	return rapid.Custom(func(t *rapid.T) m.History {
		return m.History{
			Before:  rapid.SliceOfN(op, 0, 2).Draw(t, "before"),
			Clients: rapid.SliceOfN(rapid.SliceOfN(op, 1, 3), 2, 3).Draw(t, "clients"),
		}
	})
}

type pays interface {
	Pay(ctx context.Context, key, order string, amount int) (payments.Payment, error)
}

// drive returns a driver that runs the plan against a fresh service and
// gateway per attempt.
func drive(service func(payments.Gateway) pays) func(context.Context, m.Plan, *oracle.Recorder) {
	return func(ctx context.Context, p m.Plan, rec *oracle.Recorder) {
		linearize.Drive(ctx, rec, p, runs, func() linearize.Invoke[m.Op, m.Result] {
			gw := &gateway{latency: latency, charged: map[string]int{}}
			svc := service(gw)
			return func(ctx context.Context, op m.Op) m.Result {
				if op.Kind == "charges" {
					return m.Result{Code: "ok", Charges: gw.list()}
				}
				return result(svc.Pay(ctx, op.Key, op.Order, op.Amount))
			}
		})
	}
}

// result maps production's public answer to the observation.
func result(p payments.Payment, err error) m.Result {
	switch {
	case err == nil:
		return m.Result{Code: "ok", Order: p.Order, Amount: p.Amount, ChargeID: p.ChargeID}
	case errors.Is(err, payments.ErrInvalidAmount):
		return m.Result{Code: "invalid_amount"}
	case errors.Is(err, payments.ErrKeyReused):
		return m.Result{Code: "key_reused"}
	case errors.Is(err, payments.ErrAlreadyPaid):
		return m.Result{Code: "already_paid"}
	case errors.Is(err, payments.ErrDeclined):
		return m.Result{Code: "declined"}
	default:
		return m.Result{Code: "error: " + err.Error()}
	}
}

// gateway is the card gateway of the test world: it takes latency per
// charge, declines amounts above m.DeclineAbove and numbers the charges of
// each order.
type gateway struct {
	latency time.Duration

	mu      sync.Mutex
	charged map[string]int
	charges []string
}

func (g *gateway) Charge(_ context.Context, order string, amount int) (string, error) {
	time.Sleep(g.latency)
	g.mu.Lock()
	defer g.mu.Unlock()
	if amount > m.DeclineAbove {
		return "", errors.New("card declined")
	}
	g.charged[order]++
	g.charges = append(g.charges, fmt.Sprintf("%s:%d", order, amount))
	return fmt.Sprintf("ch_%s_%d", order, g.charged[order]), nil
}

func (g *gateway) list() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := slices.Clone(g.charges)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return out
}

// checkThenCharge is the calibration mutant: correct one request at a time,
// wrong when the same key arrives twice during the charge.
type checkThenCharge struct {
	gw   payments.Gateway
	mu   sync.Mutex
	keys map[string]payments.Payment
}

func (s *checkThenCharge) Pay(ctx context.Context, key, order string, amount int) (payments.Payment, error) {
	s.mu.Lock()
	if p, ok := s.keys[key]; ok {
		s.mu.Unlock()
		return p, nil
	}
	s.mu.Unlock()
	id, err := s.gw.Charge(ctx, order, amount)
	if err != nil {
		return payments.Payment{}, fmt.Errorf("%w: %v", payments.ErrDeclined, err)
	}
	p := payments.Payment{Key: key, Order: order, Amount: amount, ChargeID: id}
	s.mu.Lock()
	s.keys[key] = p
	s.mu.Unlock()
	return p, nil
}
