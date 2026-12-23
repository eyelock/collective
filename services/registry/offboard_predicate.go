package main

import "time"

// isDeactivated is THE single predicate for "this partner is currently frozen"
// (ADR-0144). Every freeze/hide surface — the member directory, agent lists,
// workspace/project member rosters, network edges, the costs caller picker,
// the Discover owner filter — decides visibility/annotation by calling this,
// never by re-deriving the nil-check inline. Keeping one predicate means a
// future policy change (e.g. a grace period before a partner is treated as
// deactivated) only has to change here.
func isDeactivated(deactivatedAt *time.Time) bool {
	return deactivatedAt != nil
}

// filterDeactivated drops rows the caller should not see. Discovery-surface
// rosters (workspace/project member lists, network edges) always SELECT
// deactivated_at so the JSON can carry it through for admin-facing badges;
// non-admin callers get the frozen rows stripped out here, in Go, using the
// one shared predicate above rather than a second SQL-level filter that could
// drift out of sync with the admin-visible path.
func filterDeactivated[T any](rows []T, deactivatedAt func(T) *time.Time, keepAll bool) []T {
	if keepAll {
		return rows
	}
	out := make([]T, 0, len(rows))
	for _, row := range rows {
		if !isDeactivated(deactivatedAt(row)) {
			out = append(out, row)
		}
	}
	return out
}
