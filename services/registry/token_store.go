package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TokenRow is the public view of a partner_token (no hash, no plaintext value).
type TokenRow struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scope      string     `json:"scope"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

type tokenStore interface {
	// CreateToken inserts a new PAT row and returns the row + the plaintext token.
	// The plaintext is returned exactly once; only its sha256 hash is persisted.
	CreateToken(ctx context.Context, partnerID, name, scope, tokenHash string, expiresAt *time.Time) (TokenRow, error)

	// ListTokens returns all non-revoked tokens for the partner (newest first).
	ListTokens(ctx context.Context, partnerID string) ([]TokenRow, error)

	// RevokeToken deletes the token row. Returns the number of rows deleted
	// (0 = not found or not owned by this partner).
	RevokeToken(ctx context.Context, tokenID, partnerID string) (int64, error)

	// LookupToken finds a workspace token by its hash (never an evals:run one),
	// checks it is not expired and that
	// its owner is not deactivated (ADR-0144), updates last_used_at, and returns
	// the partner_id it belongs to.
	// Returns ("", nil) when no token matches all of that.
	LookupToken(ctx context.Context, tokenHash string) (partnerID string, err error)

	// LookupEvalsToken finds an evals:run token by its hash, checks that it has
	// an end date that is not passed and not more than 90 days after it was
	// made, and that its owner is not deactivated, and updates last_used_at.
	// Returns (nil, nil) when no token matches all of that.
	LookupEvalsToken(ctx context.Context, tokenHash string) (*evalsTokenOwner, error)
}

// evalsTokenOwner is a usable evals:run token and the member who made it.
type evalsTokenOwner struct {
	TokenID        string `json:"token_id"`
	TokenName      string `json:"token_name"`
	PartnerID      string `json:"partner_id"`
	Username       string `json:"username"`
	CollectiveID   string `json:"collective_id"`
	CollectiveSlug string `json:"collective_slug"`
}

type pgxTokenStore struct {
	pool *pgxpool.Pool
}

func (s pgxTokenStore) CreateToken(ctx context.Context, partnerID, name, scope, tokenHash string, expiresAt *time.Time) (TokenRow, error) {
	var row TokenRow
	err := s.pool.QueryRow(ctx, `
		INSERT INTO partner_tokens (partner_id, name, scope, token_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text, name, scope, created_at, last_used_at, expires_at`,
		partnerID, name, scope, tokenHash, expiresAt,
	).Scan(&row.ID, &row.Name, &row.Scope, &row.CreatedAt, &row.LastUsedAt, &row.ExpiresAt)
	return row, err
}

func (s pgxTokenStore) ListTokens(ctx context.Context, partnerID string) ([]TokenRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, name, scope, created_at, last_used_at, expires_at
		FROM partner_tokens
		WHERE partner_id = $1
		ORDER BY created_at DESC
		LIMIT 500`,
		partnerID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TokenRow
	for rows.Next() {
		var r TokenRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Scope, &r.CreatedAt, &r.LastUsedAt, &r.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("token list truncated at LIMIT cap",
			"partner_id", partnerID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxTokenStore) RevokeToken(ctx context.Context, tokenID, partnerID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM partner_tokens WHERE id = $1 AND partner_id = $2`,
		tokenID, partnerID,
	)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s pgxTokenStore) LookupToken(ctx context.Context, tokenHash string) (string, error) {
	var partnerID string
	err := s.pool.QueryRow(ctx, `
		UPDATE partner_tokens t
		SET last_used_at = now()
		FROM partners p
		WHERE t.token_hash = $1
		  AND t.scope <> $2
		  AND (t.expires_at IS NULL OR t.expires_at > now())
		  AND p.id = t.partner_id
		  AND p.deactivated_at IS NULL
		RETURNING t.partner_id::text`,
		tokenHash, scopeEvalsRun,
	).Scan(&partnerID)
	if err != nil {
		return "", nil // no usable token → caller treats as 401
	}
	return partnerID, nil
}

// The end date is checked again here because a registry from before scopes were
// checked, still serving during an upgrade, can make a token with this scope and
// no end date. The day over 90 allows for a difference between the service's
// clock and the database's.
func (s pgxTokenStore) LookupEvalsToken(ctx context.Context, tokenHash string) (*evalsTokenOwner, error) {
	var o evalsTokenOwner
	err := s.pool.QueryRow(ctx, `
		UPDATE partner_tokens t
		SET last_used_at = now()
		FROM partners p, collectives c
		WHERE t.token_hash = $1
		  AND t.scope = $2
		  AND t.expires_at > now()
		  AND t.expires_at <= t.created_at + interval '91 days'
		  AND p.id = t.partner_id
		  AND p.deactivated_at IS NULL
		  AND c.id = p.collective_id
		RETURNING t.id::text, t.name, p.id::text, p.username, c.id::text, c.slug`,
		tokenHash, scopeEvalsRun,
	).Scan(&o.TokenID, &o.TokenName, &o.PartnerID, &o.Username, &o.CollectiveID, &o.CollectiveSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}
