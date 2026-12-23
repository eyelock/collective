// Package uncovered has statements and no tests, so line coverage is 0% —
// below any threshold the coverage sensor could reasonably declare. If
// --calibrate ever reports this fixture as passing, the sensor has stopped
// measuring.
package uncovered

// Classify returns a label for n. Nothing exercises it.
func Classify(n int) string {
	switch {
	case n < 0:
		return "negative"
	case n == 0:
		return "zero"
	default:
		return "positive"
	}
}
