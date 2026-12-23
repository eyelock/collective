// Package transitions owns the ADR-0074 slices 2-3 transition log seam —
// every dial-change on a collaboration is a recorded fact (when / which dial
// / the edge it moved along / who-or-what turned it). The read returns the
// edges touching a rung as `from` OR `to`, oldest-first, so a rung in the
// middle of a chain surfaces both its incoming and outgoing edge — that's
// how the lens stitches the chain into one collaboration. Writes happen
// inside the two deepening actions (review-open from an ask; consultancy-
// accept of a sourced engagement), system-recorded with the authenticated
// caller as actor — those actions live in the reviews/consultancy domains
// (not yet moved) and call RungSupersededError directly; see the package
// main forwarding wrapper (transitions_wrapper.go).
package transitions

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TransitionView is the read shape of one logged transition. ids are the
// caller-facing rung ids (an ask's outbox id; a review/consultancy uuid).
type TransitionView struct {
	ID         string `json:"id"`
	FromKind   string `json:"from_kind"`
	FromID     string `json:"from_id"`
	ToKind     string `json:"to_kind,omitempty"`
	ToID       string `json:"to_id,omitempty"`
	Dial       string `json:"dial"`
	FromValue  string `json:"from_value"`
	ToValue    string `json:"to_value"`
	ActorKind  string `json:"actor_kind"`
	ActorID    string `json:"actor_id,omitempty"`
	Reason     string `json:"reason,omitempty"`
	OccurredAt string `json:"occurred_at"`
}

// Insert carries the columns for recording one transition. ToKind/ToID are
// empty for an in-place dial flip (none in these slices — reserved). ActorID
// is empty for a system actor with no partner/agent.
type Insert struct {
	CollectiveID string
	FromKind     string
	FromID       string
	ToKind       string
	ToID         string
	Dial         string
	FromValue    string
	ToValue      string
	ActorKind    string
	ActorID      string
	Reason       string
}

// Store is the data-access seam for the transition log.
type Store interface {
	// Insert records one transition. Used inside the deepening actions, in the
	// same request as the rung write.
	Insert(ctx context.Context, t Insert) error
	// CountEdge returns how many transitions already exist for the exact edge
	// (collective, from kind+id, to kind+id, dial). The accept handler uses it to
	// stay idempotent: a re-accept must not double-write the depth transition.
	CountEdge(ctx context.Context, collectiveID, fromKind, fromID, toKind, toID, dial string) (int, error)
	// OutgoingEdge returns the first transition that LEAVES the rung (kind+id) and
	// lands somewhere (to set) — i.e. the dial turned out of this rung, so it's
	// superseded. ok=false when no such edge exists. The freeze gate keys on this:
	// a superseded rung takes no new work (the deepest rung wins).
	OutgoingEdge(ctx context.Context, collectiveID, kind, id string) (edge TransitionView, ok bool, err error)
	// ListTouching returns every transition touching the rung (kind+id) as `from`
	// OR `to`, oldest-first — the chain as seen from this rung.
	ListTouching(ctx context.Context, collectiveID, kind, id string) ([]TransitionView, error)
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) Insert(ctx context.Context, t Insert) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO collaboration_transitions
		  (collective_id, from_kind, from_id, to_kind, to_id, dial,
		   from_value, to_value, actor_kind, actor_id, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`,
		t.CollectiveID, t.FromKind, t.FromID,
		nullIfEmpty(t.ToKind), nullIfEmpty(t.ToID), t.Dial,
		t.FromValue, t.ToValue, t.ActorKind, nullUUIDIfEmpty(t.ActorID), t.Reason)
	return err
}

func (s PgxStore) CountEdge(ctx context.Context, collectiveID, fromKind, fromID, toKind, toID, dial string) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM collaboration_transitions
		WHERE collective_id = $1
		  AND from_kind = $2 AND from_id = $3
		  AND to_kind = $4 AND to_id = $5
		  AND dial = $6
	`, collectiveID, fromKind, fromID, toKind, toID, dial).Scan(&n)
	return n, err
}

func (s PgxStore) OutgoingEdge(ctx context.Context, collectiveID, kind, id string) (TransitionView, bool, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, from_kind, from_id, COALESCE(to_kind,''), COALESCE(to_id,''),
		       dial, from_value, to_value, actor_kind, COALESCE(actor_id::text,''),
		       reason, occurred_at
		FROM collaboration_transitions
		WHERE collective_id = $1
		  AND from_kind = $2 AND from_id = $3
		  AND to_id IS NOT NULL
		ORDER BY occurred_at
		LIMIT 1
	`, collectiveID, kind, id)
	if err != nil {
		return TransitionView{}, false, err
	}
	defer rows.Close()
	edges, err := scanTransitionViews(rows)
	if err != nil {
		return TransitionView{}, false, err
	}
	if len(edges) == 0 {
		return TransitionView{}, false, nil
	}
	return edges[0], true, nil
}

func (s PgxStore) ListTouching(ctx context.Context, collectiveID, kind, id string) ([]TransitionView, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, from_kind, from_id, COALESCE(to_kind,''), COALESCE(to_id,''),
		       dial, from_value, to_value, actor_kind, COALESCE(actor_id::text,''),
		       reason, occurred_at
		FROM collaboration_transitions
		WHERE collective_id = $1
		  AND ((from_kind = $2 AND from_id = $3) OR (to_kind = $2 AND to_id = $3))
		ORDER BY occurred_at
	`, collectiveID, kind, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTransitionViews(rows)
}

func scanTransitionViews(rows pgx.Rows) ([]TransitionView, error) {
	out := []TransitionView{}
	for rows.Next() {
		var v TransitionView
		var occurredAt time.Time
		if err := rows.Scan(
			&v.ID, &v.FromKind, &v.FromID, &v.ToKind, &v.ToID,
			&v.Dial, &v.FromValue, &v.ToValue, &v.ActorKind, &v.ActorID,
			&v.Reason, &occurredAt,
		); err != nil {
			return nil, err
		}
		v.OccurredAt = occurredAt.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

// nullIfEmpty maps "" → nil so the optional to_* columns store SQL NULL (the
// both-or-neither shape the lens read keys on).
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// nullUUIDIfEmpty maps "" → nil for the nullable actor_id UUID column (a system
// actor has no partner/agent id).
func nullUUIDIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
