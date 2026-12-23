// Package dateparam holds tiny, pure query-parameter parsing helpers shared
// across gateway handlers — extracted (ADR-0176) so a domain moving into its
// own package doesn't have to duplicate a five-line date parser owned by a
// domain that hasn't moved yet.
package dateparam

import "time"

// ParseSince accepts YYYY-MM-DD or RFC3339.
func ParseSince(v string) (time.Time, error) {
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, v)
}
