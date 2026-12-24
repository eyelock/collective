// Package platformmodeladmin owns the platform-wide model-admin role
// (ADR-0150): who may mutate the LLM catalogue (retire/un-retire/set-
// replacement), and self-service grant/revoke once bootstrapped — plus the
// append-only audit trail for platform-scoped mutations (ADR-0164).
//
// RequireAdmin/AuditAction are called from llm_config.go's catalogue-mutation
// handlers (a different domain, not moved here) in addition to this
// package's own grant/revoke handlers — services/gateway keeps a thin
// forwarding wrapper so those call sites don't change.
package platformmodeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/auth"
)

// Account is one partner in one collective — what a grant belongs to. The same
// username in two collectives is two accounts.
type Account struct {
	CollectiveID string `json:"collective_id"`
	Collective   string `json:"collective"` // slug
	PartnerID    string `json:"partner_id"`
	Username     string `json:"username"`
}

// PlatformModelAdmin is one grant — the account that can mutate the LLM
// catalogue, and who granted it.
type PlatformModelAdmin struct {
	Account
	GrantedAt time.Time `json:"granted_at"`
	GrantedBy string    `json:"granted_by"`
	// DeactivatedAt is set while the account is deactivated: it keeps the
	// grant but does not hold the role.
	DeactivatedAt *time.Time `json:"deactivated_at,omitempty"`
}

// ErrLastActiveAdmin refuses a revoke that would leave nobody holding the role.
var ErrLastActiveAdmin = errors.New("last active platform model admin")

// AuditEntry is one audited platform-model action — who did what, when, and
// an ADR-0019-style before/after JSONB snapshot of the change.
type AuditEntry struct {
	Actor     string          `json:"actor"`
	Action    string          `json:"action"`
	Target    string          `json:"target"`
	Before    json.RawMessage `json:"before_state"`
	After     json.RawMessage `json:"after_state"`
	CreatedAt time.Time       `json:"created_at"`
}

// Store is the narrow seam (ADR-0030) for the platform model-admin role — a
// single-purpose gate, not a general RBAC extension.
type Store interface {
	// IsPlatformModelAdmin reports whether the account partnerID in the
	// collective collectiveSlug holds the role. An empty value must always
	// report false — never treat "no claim" as a match. A deactivated account
	// keeps its grant but does not hold the role.
	IsPlatformModelAdmin(ctx context.Context, collectiveSlug, partnerID string) (bool, error)
	// ListPlatformModelAdmins returns every current grant, oldest first.
	ListPlatformModelAdmins(ctx context.Context) ([]PlatformModelAdmin, error)
	// FindAccount resolves a username within one collective to its account.
	// The bool is false when that collective has no such partner.
	FindAccount(ctx context.Context, collectiveSlug, username string) (Account, bool, error)
	// GrantPlatformModelAdmin upserts a grant. Idempotent — granting an
	// existing admin again is a no-op, not an error.
	GrantPlatformModelAdmin(ctx context.Context, collectiveID, partnerID, grantedBy string) error
	// RevokePlatformModelAdmin removes a grant. It returns ErrLastActiveAdmin,
	// removing nothing, for the only holder who is not deactivated.
	RevokePlatformModelAdmin(ctx context.Context, collectiveID, partnerID string) error
}

// AuditStore is the narrow seam for the audit trail — a single append + a
// bounded read, nothing else.
type AuditStore interface {
	// RecordPlatformModelAudit appends one audit row. Best-effort at the call
	// site (a write failure is logged, never blocks the already-applied
	// mutation) — the caller owns that policy, the store just inserts.
	RecordPlatformModelAudit(ctx context.Context, e AuditEntry) error
	// ListPlatformModelAudit returns the most-recent rows, newest first,
	// capped at limit (<=0 falls back to a sane default).
	ListPlatformModelAudit(ctx context.Context, limit int) ([]AuditEntry, error)
}

// PgxStore is the Postgres-backed Store + AuditStore.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) IsPlatformModelAdmin(ctx context.Context, collectiveSlug, partnerID string) (bool, error) {
	if collectiveSlug == "" || partnerID == "" {
		return false, nil
	}
	var exists bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM platform_model_admins a
			JOIN collectives c ON c.id = a.collective_id
			JOIN partners p ON p.collective_id = a.collective_id AND p.id = a.partner_id
			WHERE c.slug = $1 AND a.partner_id::text = $2 AND p.deactivated_at IS NULL
		)
	`, collectiveSlug, partnerID).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

func (s PgxStore) ListPlatformModelAdmins(ctx context.Context) ([]PlatformModelAdmin, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT a.collective_id::text, c.slug, a.partner_id::text, p.username, a.granted_at, a.granted_by, p.deactivated_at
		FROM platform_model_admins a
		JOIN collectives c ON c.id = a.collective_id
		JOIN partners p ON p.collective_id = a.collective_id AND p.id = a.partner_id
		ORDER BY a.granted_at
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlatformModelAdmin{}
	for rows.Next() {
		var a PlatformModelAdmin
		if err := rows.Scan(&a.CollectiveID, &a.Collective, &a.PartnerID, &a.Username, &a.GrantedAt, &a.GrantedBy, &a.DeactivatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s PgxStore) FindAccount(ctx context.Context, collectiveSlug, username string) (Account, bool, error) {
	a := Account{Collective: collectiveSlug, Username: username}
	err := s.Pool.QueryRow(ctx, `
		SELECT c.id::text, p.id::text
		FROM partners p
		JOIN collectives c ON c.id = p.collective_id
		WHERE c.slug = $1 AND p.username = $2
	`, collectiveSlug, username).Scan(&a.CollectiveID, &a.PartnerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	return a, true, nil
}

func (s PgxStore) GrantPlatformModelAdmin(ctx context.Context, collectiveID, partnerID, grantedBy string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO platform_model_admins (collective_id, partner_id, granted_by)
		VALUES ($1, $2, $3)
		ON CONFLICT (collective_id, partner_id) DO NOTHING
	`, collectiveID, partnerID, grantedBy)
	return err
}

func (s PgxStore) RevokePlatformModelAdmin(ctx context.Context, collectiveID, partnerID string) error {
	// An id that is not a UUID names no grant.
	cid, errC := uuid.Parse(collectiveID)
	pid, errP := uuid.Parse(partnerID)
	if errC != nil || errP != nil {
		return nil
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, auth.PlatformModelAdminLockSQL); err != nil {
		return err
	}
	last, err := auth.IsLastActivePlatformModelAdmin(ctx, tx.QueryRow, cid.String(), pid.String())
	if err != nil {
		return err
	}
	if last {
		return ErrLastActiveAdmin
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM platform_model_admins WHERE collective_id = $1::uuid AND partner_id = $2::uuid`,
		cid.String(), pid.String()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) RecordPlatformModelAudit(ctx context.Context, e AuditEntry) error {
	before := e.Before
	if len(before) == 0 {
		before = json.RawMessage(`{}`)
	}
	after := e.After
	if len(after) == 0 {
		after = json.RawMessage(`{}`)
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO platform_model_audit (actor, action, target, before_state, after_state)
		VALUES ($1, $2, $3, $4, $5)
	`, e.Actor, e.Action, e.Target, []byte(before), []byte(after))
	return err
}

func (s PgxStore) ListPlatformModelAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT actor, action, target, before_state, after_state, created_at
		FROM platform_model_audit
		ORDER BY created_at DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var before, after []byte
		if err := rows.Scan(&e.Actor, &e.Action, &e.Target, &before, &after, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Before = json.RawMessage(before)
		e.After = json.RawMessage(after)
		out = append(out, e)
	}
	return out, rows.Err()
}
