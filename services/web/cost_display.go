// cost_display.go — how a money figure reads when some of the calls behind it
// ran on a model with no price (ADR-0119 §2 amendment, collective #39).
package main

// noPriceSet reports whether a figure stands for nothing but unpriced calls:
// there were some, and nothing priced added to the true cost. Such a figure
// reads "no price set", never 0. Arguments are template values: struct fields
// or decoded JSON numbers.
func noPriceSet(trueCost, unpricedCalls any) bool {
	return floatFromAny(trueCost) == 0 && int64FromAny(unpricedCalls, 0) > 0
}
