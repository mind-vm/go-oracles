package oracles

import (
	"context"

	"example.com/app/badmodel"
	"example.com/app/orders"
	"example.com/app/ordersmodel"
	"github.com/mind-vm/go-oracles/oracle"
)

func check(p []string, want oracle.Trace, tr oracle.Trace) oracle.Verdict { return oracle.Verdict{} }

func driver(ctx context.Context, p []string, rec *oracle.Recorder) {}

func localDriverModel(p []string) oracle.Trace { return nil }

var law = oracle.Law{Statement: "s", Authority: "a", Limits: []string{"l"}, Status: oracle.Adopted}

// Law orders.good: cancelled orders stay cancelled.
// Limits: no concurrency.
func Good() {
	oracle.Run(nil, oracle.Property[[]string, []string, oracle.Trace]{
		ID:       "orders.good",
		Law:      oracle.Law{Statement: "s", Authority: "a", Limits: []string{"l"}, Status: oracle.Adopted},
		Owns:     []string{"example.com/app/orders"},
		Model:    ordersmodel.Model,
		Driver:   driver,
		Check:    check,
		States:   []string{"orders.cancelled"},
		Measured: []string{"orders.paid"},
	})
	oracle.Run(nil, oracle.Property[[]string, []string, oracle.Trace]{
		ID:     "orders.local-model",
		Law:    oracle.Law{Statement: "s", Authority: "a", Limits: []string{"l"}, Status: oracle.Adopted},
		Owns:   []string{"example.com/app/orders.Cancel"},
		Model:  localModel,
		Driver: driver,
		Check:  check,
	})
}

func NoDoc() { // want `NoDoc builds an oracle but its doc comment does not state the law and its limits`
	owns := []string{"example.com/app/orders"}
	oracle.Run(nil, oracle.Property[[]string, []string, oracle.Trace]{ // want `the property needs a constant, non-empty ID`
		Law:   law,              // want `the property needs a literal oracle.Law`
		Owns:  owns,             // want `Owns must be a non-empty literal list`
		Model: localDriverModel, // want `the model localDriverModel is declared next to the oracle`
		Check: check,
	})
}

// Law: bad ones. Limits: none.
func Bad() {
	oracle.Run(nil, oracle.Property[[]string, []string, oracle.Trace]{
		ID:    "orders.bad",
		Law:   oracle.Law{Statement: "", Authority: "a", Limits: []string{}}, // want `Law.Statement must be a non-empty constant string` `Law.Limits must list` `Law.Status must be set`
		Owns:  []string{"example.com/app/orders"},
		Model: ordersmodel.Model,
		Driver: func(ctx context.Context, p []string, rec *oracle.Recorder) {
			_ = ordersmodel.Model(p) // want `the driver calls the model`
			check(p, nil, nil)       // want `the driver calls the check`
			o := &orders.Order{}
			rec.Observe("ptr", o)             // want `observed value of type \*example.com/app/orders.Order is not data: \*example.com/app/orders.Order is a pointer`
			rec.Observe("hidden", *o)         // want `has the unexported field secret`
			rec.Observe("ok", []string{o.ID}) //
			rec.Observe("any", any(o))        //
			rec.Observe("fn", func() {})      // want `is a function`
		},
		Check:  check,
		States: []string{"orders.lost"}, // want `state "orders.lost" has no probe.Hit`
	})
	oracle.Run(nil, oracle.Property[[]string, []string, oracle.Trace]{
		ID:    "orders.bad", // want `oracle ID "orders.bad" is used twice in this package`
		Law:   oracle.Law{Statement: "s", Authority: "a", Limits: []string{"l"}, Status: oracle.Adopted},
		Owns:  []string{"example.com/app/orders"},
		Model: badmodel.Model, // want `the model package example.com/app/badmodel imports example.com/app/helper → example.com/app/orders, which this oracle owns`
	})
}

// Law: literal model. Limits: none.
func LiteralModel() {
	oracle.Run(nil, oracle.Property[[]string, []string, oracle.Trace]{
		ID:    "orders.literal",
		Law:   oracle.Law{Statement: "s", Authority: "a", Limits: []string{"l"}, Status: oracle.Adopted},
		Owns:  []string{"example.com/app/orders"},
		Model: func(p []string) oracle.Trace { return nil }, // want `the model is a function literal`
	})
}
