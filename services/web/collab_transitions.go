// ADR-0074 slices 2–3 — the transition-log read on the web side. The lens that
// stitches the deepen-in-place chain into one collaboration: an ask continued
// with the human, a review graduated to a paid consultancy. The web tier owns
// no new state — it reads the gateway's GET /v1/collab/{kind}/{id}/transitions
// (party-guarded; a non-party gets an empty list) and projects the edges into
// the detail affordances (provenance / forward / lineage).
package main

import (
	"context"
	"net/url"
)

// transitionEdge is one logged dial-change as the web tier reads it. ids are the
// caller-facing rung ids (an ask's outbox id; a review/consultancy uuid).
type transitionEdge struct {
	FromKind  string
	FromID    string
	ToKind    string
	ToID      string
	Dial      string
	FromValue string
	ToValue   string
}

// collabTransitions fetches the edges touching a rung (kind+id), oldest-first.
// Best-effort: a failed/denied read yields no edges (the affordances simply
// don't render), never an error — the detail page degrades gracefully.
func (s *server) collabTransitions(ctx context.Context, sess *session, kind, rawID string) []transitionEdge {
	resp, err := s.gatewayGetJSON(ctx, sess,
		"/v1/collab/"+url.PathEscape(kind)+"/"+url.PathEscape(rawID)+"/transitions")
	if err != nil {
		return nil
	}
	var out []transitionEdge
	for _, e := range listFromMap(resp, "transitions") {
		out = append(out, transitionEdge{
			FromKind:  str(e["from_kind"]),
			FromID:    str(e["from_id"]),
			ToKind:    str(e["to_kind"]),
			ToID:      str(e["to_id"]),
			Dial:      str(e["dial"]),
			FromValue: str(e["from_value"]),
			ToValue:   str(e["to_value"]),
		})
	}
	return out
}

// firstOutgoing returns the first edge that leaves the given rung (from == this
// rung) and lands somewhere (to is set) — i.e. this rung was superseded. nil
// when no such edge exists. Pure.
func firstOutgoing(edges []transitionEdge, kind, id string) *transitionEdge {
	for i := range edges {
		e := edges[i]
		if e.FromKind == kind && e.FromID == id && e.ToID != "" {
			return &e
		}
	}
	return nil
}

// firstIncoming returns the first edge that lands ON the given rung (to == this
// rung). nil when this rung is the start of its chain. Pure.
func firstIncoming(edges []transitionEdge, kind, id string) *transitionEdge {
	for i := range edges {
		e := edges[i]
		if e.ToKind == kind && e.ToID == id {
			return &e
		}
	}
	return nil
}
