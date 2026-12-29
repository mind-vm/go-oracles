// Package wallet is the production code of the quickstart oracle
// (docs/guide.md): a wallet that never goes below zero.
package wallet

import (
	"errors"
	"sync"

	"github.com/mind-vm/go-oracles/oracle/probe"
)

var (
	ErrInvalidAmount     = errors.New("amount must be positive")
	ErrInsufficientFunds = errors.New("insufficient funds")
)

// Wallet holds a balance in cents.
type Wallet struct {
	mu      sync.Mutex
	balance int
}

func New() *Wallet { return &Wallet{} }

// Deposit adds amount and returns the balance after the call; a refused
// deposit returns the unchanged balance.
func (w *Wallet) Deposit(amount int) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if amount <= 0 {
		probe.Hit("wallet.amount.invalid")
		return w.balance, ErrInvalidAmount
	}
	w.balance += amount
	return w.balance, nil
}

// Withdraw takes amount out and returns the balance after the call. It
// refuses to go below zero; a refused withdrawal returns the unchanged
// balance.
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

// Balance returns the current balance.
func (w *Wallet) Balance() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.balance
}
