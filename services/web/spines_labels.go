// spines_labels.go — display names/icons for the four spine domains
// (ADR-0180). The icons are the SAME literal glyphs the dashboard's spine
// filter chips use (templates/home.html) — not lookalikes chosen separately.
package main

// spineLabel is the canonical display name for a spine key. Falls back to the
// raw key for anything unrecognized rather than hiding it.
func spineLabel(spine string) string {
	switch spine {
	case "discuss":
		return "Discuss"
	case "tasks":
		return "Tasks"
	case "store":
		return "Store"
	case "schedule":
		return "Schedule"
	default:
		return spine
	}
}

// spineIcon is the same emoji the dashboard's "spine:" filter chips render.
func spineIcon(spine string) string {
	switch spine {
	case "discuss":
		return "💬"
	case "tasks":
		return "☑"
	case "store":
		return "🗃"
	case "schedule":
		return "📅"
	default:
		return ""
	}
}

// rowHasSpine reports whether a credential row's enabled_spines includes the
// given spine — the Go-callable counterpart to the "spineEnabled" template
// func (main.go), used where filtering happens in a handler rather than a
// template (filterBySpine, the Discuss/Tasks/Schedule tabs' read-only view).
func rowHasSpine(row map[string]any, spine string) bool {
	spines, _ := row["enabled_spines"].([]any)
	for _, s := range spines {
		if str, _ := s.(string); str == spine {
			return true
		}
	}
	return false
}

// filterBySpine keeps the credential rows enabled for one spine — backs the
// Discuss/Tasks/Schedule tabs' "which of your credentials can back this"
// read-only view (ADR-0180 S4). Those spines have no separate binding-list
// endpoint to aggregate (Discuss/Tasks bindings are scoped per-forum/per-
// ticket; Schedule has no binding object at all — the credential IS the
// connection), so this filters the same rows the Credentials tab already has.
func filterBySpine(rows []map[string]any, spine string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		if rowHasSpine(r, spine) {
			out = append(out, r)
		}
	}
	return out
}
