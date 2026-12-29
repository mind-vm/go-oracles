// Package orders is the production side of the example oracle: an in-memory
// order service with the lifecycle open → paid | cancelled.
package orders

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mind-vm/go-oracles/oracle/probe"
)

var (
	ErrNotFound = errors.New("order not found")
	ErrConflict = errors.New("order state conflict")
)

type Status string

const (
	StatusOpen      Status = "open"
	StatusPaid      Status = "paid"
	StatusCancelled Status = "cancelled"
)

type Order struct {
	ID        string
	Owner     string
	Status    Status
	CreatedAt time.Time
}

// Service keeps orders in memory. Its IDs are generated, so a model cannot
// predict them.
type Service struct {
	mu     sync.Mutex
	next   int
	orders map[string]*Order
}

func NewService() *Service {
	return &Service{orders: map[string]*Order{}}
}

func (s *Service) Create(user string) Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	o := &Order{ID: fmt.Sprintf("ord_%04d", s.next), Owner: user, Status: StatusOpen, CreatedAt: time.Now().UTC()}
	s.orders[o.ID] = o
	return *o
}

// lookup hides orders of other users: they get ErrNotFound, never a hint
// that the order exists.
func (s *Service) lookup(user, id string) (*Order, error) {
	o, ok := s.orders[id]
	if !ok {
		return nil, ErrNotFound
	}
	if o.Owner != user {
		probe.Hit("orders.foreign.hidden")
		return nil, ErrNotFound
	}
	return o, nil
}

func (s *Service) Get(user, id string) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.lookup(user, id)
	if err != nil {
		return Order{}, err
	}
	return *o, nil
}

func (s *Service) Pay(user, id string) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.lookup(user, id)
	if err != nil {
		return Order{}, err
	}
	if o.Status != StatusOpen {
		probe.Hit("orders.pay.not-open")
		return Order{}, ErrConflict
	}
	o.Status = StatusPaid
	return *o, nil
}

func (s *Service) Cancel(user, id string) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.lookup(user, id)
	if err != nil {
		return Order{}, err
	}
	if o.Status == StatusCancelled {
		probe.Hit("orders.cancel.already-cancelled")
		return Order{}, ErrConflict
	}
	o.Status = StatusCancelled
	return *o, nil
}

// List returns the user's orders in no particular order.
func (s *Service) List(user string) []Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Order{}
	for _, o := range s.orders {
		if o.Owner != user {
			probe.Hit("orders.list.own-only")
			continue
		}
		out = append(out, *o)
	}
	return out
}
