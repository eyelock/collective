package identityproof

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// ErrTooMany is returned when a member or a handle has had its share of new
// codes and lines for the hour.
var ErrTooMany = errors.New("too many codes or lines asked for")

// Link is a member's own claim to a handle.
type Link struct {
	Adapter       string
	Address       string
	IntegrationID string // "" when the link names none
	Username      string // the member's
	Proven        bool
}

// Challenge is one code or line to give out.
type Challenge struct {
	CollectiveID string
	PartnerID    string
	IdentityID   string
	Adapter      string
	Address      string
	Method       string
	Code         string
}

// Outcome is what a code came to.
type Outcome int

const (
	// Gone: no code is waiting. It was used, replaced, ran out of time or tries,
	// or was never asked for.
	Gone Outcome = iota
	Wrong
	Proven
	// Held: the code was right, and another member has already proven the handle.
	Held
)

// Store is the data-access seam for proofs.
type Store interface {
	// Link returns the member's own link, found=false for any other.
	Link(ctx context.Context, collectiveID, partnerID, identityID string) (link Link, found bool, err error)
	// NotificationSender returns the collective's notification sender, "" when
	// none is set.
	NotificationSender(ctx context.Context, collectiveID string) (string, error)
	// Issue records a new code or line, which cancels the link's earlier one.
	Issue(ctx context.Context, c Challenge) (challengeID string, expiresAt time.Time, err error)
	// Cancel ends a code that could not be sent. It still counts to the limits.
	Cancel(ctx context.Context, collectiveID, challengeID string) error
	// Confirm checks a code. An email proof records senderID, the sender that
	// carried it; other links keep the integration they name and pass "".
	Confirm(ctx context.Context, collectiveID, partnerID, identityID, code, senderID string) (Outcome, error)
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct{ Pool *pgxpool.Pool }

func (s PgxStore) Link(ctx context.Context, collectiveID, partnerID, identityID string) (Link, bool, error) {
	var l Link
	err := s.Pool.QueryRow(ctx, `
		SELECT e.adapter, e.address, COALESCE(e.integration_id::text, ''), p.username, e.proven_at IS NOT NULL
		FROM external_identities e
		JOIN partners p ON p.id = e.partner_id AND p.collective_id = e.collective_id
		WHERE e.collective_id = $1 AND e.partner_id = $2::uuid AND e.id = $3::uuid AND e.ended_at IS NULL
	`, collectiveID, partnerID, identityID).Scan(&l.Adapter, &l.Address, &l.IntegrationID, &l.Username, &l.Proven)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, false, nil
	}
	if err != nil {
		return Link{}, false, err
	}
	return l, true, nil
}

func (s PgxStore) NotificationSender(ctx context.Context, collectiveID string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text FROM integrations
		WHERE collective_id = $1 AND kind = 'email' AND owner_scope = 'collective'
		  AND meta->>'is_notification_sender' = 'true'
		LIMIT 1
	`, collectiveID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s PgxStore) Issue(ctx context.Context, c Challenge) (string, time.Time, error) {
	var expires time.Time
	id := uuid.NewString()
	ttl := codeTTL
	if c.Method == MethodComment {
		ttl = lineTTL
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// The member first, then the handle, so that requests at the same moment
		// are counted one after another.
		for _, key := range []string{
			"identity-proof:member:" + c.CollectiveID + ":" + c.PartnerID,
			"identity-proof:handle:" + c.CollectiveID + ":" + c.Adapter + ":" + c.Address,
		} {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(lower($1), 0))`, key); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM external_identity_challenges
			WHERE collective_id = $1 AND created_at < now() - interval '1 day'
		`, c.CollectiveID); err != nil {
			return err
		}
		var byMember, forHandle int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE partner_id = $2::uuid),
			       count(*) FILTER (WHERE adapter = $3 AND lower(address) = lower($4))
			FROM external_identity_challenges
			WHERE collective_id = $1 AND created_at > clock_timestamp() - interval '1 hour'
		`, c.CollectiveID, c.PartnerID, c.Adapter, c.Address).Scan(&byMember, &forHandle); err != nil {
			return err
		}
		if byMember >= startsPerMember || forHandle >= startsPerHandle {
			return ErrTooMany
		}
		if _, err := tx.Exec(ctx, `
			UPDATE external_identity_challenges SET expires_at = created_at
			WHERE collective_id = $1 AND identity_id = $2::uuid AND outcome IS NULL
		`, c.CollectiveID, c.IdentityID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO external_identity_challenges
			  (id, collective_id, partner_id, identity_id, adapter, address, method, code_hash, created_at, expires_at)
			SELECT $1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, t.at, t.at + make_interval(secs => $9)
			FROM (SELECT clock_timestamp() AS at) t
			RETURNING expires_at
		`, id, c.CollectiveID, c.PartnerID, c.IdentityID, c.Adapter, c.Address, c.Method,
			hashCode(id, c.Code), ttl.Seconds()).Scan(&expires)
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return id, expires, nil
}

func (s PgxStore) Cancel(ctx context.Context, collectiveID, challengeID string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE external_identity_challenges SET expires_at = created_at
		WHERE collective_id = $1 AND id = $2::uuid AND outcome IS NULL
	`, collectiveID, challengeID)
	return err
}

func (s PgxStore) Confirm(ctx context.Context, collectiveID, partnerID, identityID, code, senderID string) (Outcome, error) {
	outcome := Gone
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var id, hash string
		var live bool
		err := tx.QueryRow(ctx, `
			SELECT id::text, code_hash,
			       outcome IS NULL AND expires_at > clock_timestamp() AND attempts < $4
			FROM external_identity_challenges
			WHERE collective_id = $1 AND partner_id = $2::uuid AND identity_id = $3::uuid AND method = 'code'
			ORDER BY created_at DESC, id DESC
			LIMIT 1
			FOR UPDATE
		`, collectiveID, partnerID, identityID, maxTries).Scan(&id, &hash, &live)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !live) {
			return nil
		}
		if err != nil {
			return err
		}
		if !sameHash(hash, hashCode(id, code)) {
			outcome = Wrong
			_, err = tx.Exec(ctx, `
				UPDATE external_identity_challenges SET attempts = attempts + 1
				WHERE collective_id = $1 AND id = $2::uuid
			`, collectiveID, id)
			return err
		}
		outcome, err = prove(ctx, tx, collectiveID, partnerID, identityID, id, senderID)
		return err
	})
	if err != nil {
		return Gone, err
	}
	return outcome, nil
}

// prove marks the link proven, unless another member holds the handle. The
// unique indexes decide, so of two members proving at once one is told it is
// held.
func prove(ctx context.Context, tx pgx.Tx, collectiveID, partnerID, identityID, challengeID, senderID string) (Outcome, error) {
	outcome, result := Proven, "proven"
	err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		tag, err := sp.Exec(ctx, `
			UPDATE external_identities
			SET proven_at = clock_timestamp(), integration_id = COALESCE(NULLIF($4, '')::uuid, integration_id)
			WHERE collective_id = $1 AND id = $2::uuid AND partner_id = $3::uuid
			  AND proven_at IS NULL AND ended_at IS NULL
		`, collectiveID, identityID, partnerID, senderID)
		if err == nil && tag.RowsAffected() == 0 {
			outcome = Gone
		}
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.ConstraintName == "external_identities_held_handle_key" ||
		pgErr.ConstraintName == "external_identities_held_email_key") {
		outcome, result, err = Held, "held", nil
	}
	if err != nil || outcome == Gone {
		return Gone, err
	}
	_, err = tx.Exec(ctx, `
		UPDATE external_identity_challenges SET outcome = $3
		WHERE collective_id = $1 AND id = $2::uuid
	`, collectiveID, challengeID, result)
	return outcome, err
}

// ProveByComment proves a link when a new comment is its line: written by the
// claimed handle, delivered by the claimed integration, and still in time.
// matched means the comment was a line, which is not to be posted into
// Collective, whether it proved the link or another member already holds the
// handle. adapter is the integration's kind, "github" or "jira".
func (s PgxStore) ProveByComment(ctx context.Context, collectiveID, adapter, sender, body string, via inbound.Via) (bool, error) {
	code, ok := codeInLine(adapter, body)
	if !ok || sender == "" || via.IntegrationID == "" {
		return false, nil
	}
	matched := false
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.id::text, c.identity_id::text, c.partner_id::text, c.code_hash, c.outcome IS NOT NULL, p.username
			FROM external_identity_challenges c
			JOIN external_identities e
			  ON e.id = c.identity_id AND e.collective_id = c.collective_id AND e.partner_id = c.partner_id
			JOIN partners p ON p.id = c.partner_id AND p.deactivated_at IS NULL
			WHERE c.collective_id = $1 AND c.method = 'comment' AND c.adapter = $2 AND lower(c.address) = lower($3)
			  AND e.integration_id = $4::uuid AND e.ended_at IS NULL AND c.expires_at > clock_timestamp()
			ORDER BY c.created_at DESC
			FOR UPDATE OF c
		`, collectiveID, adapter, sender, via.IntegrationID)
		if err != nil {
			return err
		}
		type line struct {
			id, identityID, partnerID, hash, username string
			used                                      bool
		}
		lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (line, error) {
			var l line
			err := row.Scan(&l.id, &l.identityID, &l.partnerID, &l.hash, &l.used, &l.username)
			return l, err
		})
		if err != nil {
			return err
		}
		for _, l := range lines {
			// A personal integration reaches only its owner's handle.
			if !via.Origin().MayMap(l.partnerID) || !sameHash(l.hash, hashCode(l.id, code)) ||
				!isLine(adapter, body, l.username, code) {
				continue
			}
			matched = true
			// A line already used is one delivered again.
			if l.used {
				return nil
			}
			_, err := prove(ctx, tx, collectiveID, l.partnerID, l.identityID, l.id, "")
			return err
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return matched, nil
}
