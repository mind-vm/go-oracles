package orders // want package:`probes\(orders.cancelled, orders.paid\)`

import "github.com/mind-vm/go-oracles/oracle/probe"

const stateCancelled = "orders.cancelled"

type Order struct {
	ID     string
	Status string
	secret string
}

func Cancel(o *Order, dynamic string) {
	probe.Hit(stateCancelled)
	probe.Hit("orders.paid")
	probe.Hit(dynamic) // want `probe.Hit needs a constant state name`
	o.Status = "cancelled"
}
