// Package payments is the production side of the concurrency example: an
// idempotent payment endpoint in front of a slow card gateway.
//
// Pay takes an idempotency key. Clients retry with the same key after a
// timeout, so two requests with one key can arrive at the same time, and so
// can two keys for one order. Both must end in one charge.
package payments

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/mind-vm/go-oracles/oracle/probe"
)

var (
	ErrInvalidAmount = errors.New("amount must be positive")
	ErrKeyReused     = errors.New("idempotency key reused for another request")
	ErrAlreadyPaid   = errors.New("order already paid")
	ErrDeclined      = errors.New("charge declined")
)

// Gateway charges a card. It is slow and lives outside the process.
type Gateway interface {
	Charge(ctx context.Context, order string, amount int) (chargeID string, err error)
}

// Payment is the result of a successful charge.
type Payment struct {
	Key      string
	Order    string
	Amount   int
	ChargeID string
}

type request struct {
	order  string
	amount int
}

// attempt is one key's payment. done is closed when the gateway has
// answered; pay and err are set before.
type attempt struct {
	req  request
	done chan struct{}
	pay  Payment
	err  error
}

func (a *attempt) finished() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

type Service struct {
	gw Gateway

	mu sync.Mutex
	// byKey holds every key that reached the gateway.
	byKey map[string]*attempt
	// byOrder holds the attempt that pays or is paying an order. A declined
	// attempt is removed, so the order can be paid with another key.
	byOrder map[string]*attempt
}

func NewService(gw Gateway) *Service {
	return &Service{gw: gw, byKey: map[string]*attempt{}, byOrder: map[string]*attempt{}}
}

// Pay charges amount for order once per key. A repeated request with the same
// key returns the first result, waiting for it if it is still running; the
// same key with another request is ErrKeyReused. An order that is paid is
// ErrAlreadyPaid for every other key; while another key's charge for the
// order is running, Pay waits for its outcome.
func (s *Service) Pay(ctx context.Context, key, order string, amount int) (Payment, error) {
	if amount <= 0 {
		probe.Hit("payments.amount.invalid")
		return Payment{}, ErrInvalidAmount
	}
	req := request{order: order, amount: amount}

	s.mu.Lock()
	for {
		if a, ok := s.byKey[key]; ok {
			s.mu.Unlock()
			if a.req != req {
				probe.Hit("payments.key.reused")
				return Payment{}, ErrKeyReused
			}
			probe.Hit("payments.key.replayed")
			<-a.done
			return a.pay, a.err
		}
		a, ok := s.byOrder[order]
		if !ok {
			break
		}
		if a.finished() {
			s.mu.Unlock()
			probe.Hit("payments.order.paid")
			return Payment{}, ErrAlreadyPaid
		}
		s.mu.Unlock()
		probe.Hit("payments.order.pending")
		<-a.done
		s.mu.Lock()
	}
	a := &attempt{req: req, done: make(chan struct{})}
	s.byKey[key] = a
	s.byOrder[order] = a
	s.mu.Unlock()

	id, err := s.gw.Charge(ctx, order, amount)

	s.mu.Lock()
	if err != nil {
		probe.Hit("payments.charge.declined")
		delete(s.byOrder, order)
		a.err = fmt.Errorf("%w: %v", ErrDeclined, err)
	} else {
		a.pay = Payment{Key: key, Order: order, Amount: amount, ChargeID: id}
	}
	close(a.done)
	s.mu.Unlock()
	return a.pay, a.err
}
