package helper

import "example.com/app/orders"

func Status(o orders.Order) string { return o.Status }
