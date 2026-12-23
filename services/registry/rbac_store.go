package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

// rbacStore is the data-access seam for RBAC (ADR-0030). The auth helper
// (requirePermission) and the role-management handlers depend on this
// interface, not on *pgxpool.Pool directly, so their decision logic can be
// unit-tested with a fake — no live Postgres. pgxRBACStore is the production
// implementation; the SQL here is moved verbatim from the former inline
// queries in rbac.go and rbac_http.go, so behaviour is unchanged and the W0
// RBAC E2E remains the safety net.
type rbacStore interface {
	// HasPermission returns true iff the given partner has the named permission
	// at the given scope within the given collective.
	HasPermission(ctx context.Context, collectiveID, partnerID, permission, scopeType, scopeID string) (bool, error)

	// ResolveRole maps a role slug to its role id within the collective. System
	// roles (collective_id NULL) take precedence over custom collective-scoped
	// roles with the same slug. Returns pgx.ErrNoRows when no role matches.
	ResolveRole(ctx context.Context, roleSlug, collectiveID string) (string, error)

	// AssignRole upserts a role assignment; idempotent via ON CONFLICT DO
	// NOTHING. grantedBy is an optional audit field ("" means unset).
	AssignRole(ctx context.Context, partnerID, roleID, scopeType, scopeID, collectiveID, grantedBy string) error

	// RevokeRole deletes the matching assignment(s) and returns the number of
	// rows removed.
	RevokeRole(ctx context.Context, partnerID, roleSlug, scopeType, scopeID, collectiveID string) (int64, error)

	// ListAssignments returns the partner's role assignments within the
	// collective, joined back to role slugs.
	ListAssignments(ctx context.Context, collectiveID, partnerID string) ([]RoleAssignment, error)

	// CollectiveAllowsNative reports whether the collective permits Native runtime
	// mode (ADR-0138): its EFFECTIVE workspace.owner role grants skill:set-native.
	// A collective-scoped workspace.owner role (the Sovereign-only override) wins
	// over the system role when present. Default (system role only) → granted.
	CollectiveAllowsNative(ctx context.Context, collectiveID string) (bool, error)

	// SetCollectiveNativeAllowed flips the collective cap (ADR-0138), pure RBAC.
	// allowed=false installs a collective-scoped workspace.owner role override that
	// does NOT grant skill:set-native (the lever); allowed=true removes the override
	// and restores the permissive system default. No policy table, no if-collective.
	SetCollectiveNativeAllowed(ctx context.Context, collectiveID string, allowed bool) error
}

// RoleAssignment is one row of a partner's role list: the role slug plus the
// scope it is held at.
type RoleAssignment struct {
	RoleSlug  string `json:"role_slug"`
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id"`
}

// pgxRBACStore is the Postgres-backed rbacStore.
type pgxRBACStore struct {
	pool *pgxpool.Pool
}

func (s pgxRBACStore) ListAssignments(ctx context.Context, collectiveID, partnerID string) ([]RoleAssignment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.slug, ra.scope_type, ra.scope_id
		FROM role_assignments ra
		JOIN roles r ON r.id = ra.role_id
		WHERE ra.collective_id = $1 AND ra.partner_id = $2
		ORDER BY r.slug, ra.scope_type, ra.scope_id
	`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RoleAssignment{}
	for rows.Next() {
		var a RoleAssignment
		if err := rows.Scan(&a.RoleSlug, &a.ScopeType, &a.ScopeID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s pgxRBACStore) HasPermission(
	ctx context.Context,
	collectiveID, partnerID, permission, scopeType, scopeID string,
) (bool, error) {
	if collectiveID == "" || partnerID == "" || permission == "" || scopeType == "" || scopeID == "" {
		return false, errors.New("HasPermission: all arguments required")
	}
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1
		  FROM role_assignments ra
		  -- A deactivated member keeps their roles but holds no permission.
		  JOIN partners          m  ON m.id       = ra.partner_id AND m.deactivated_at IS NULL
		  JOIN role_permissions rp ON rp.role_id = ra.role_id
		  JOIN permissions       p  ON p.id      = rp.permission_id
		  WHERE ra.partner_id    = $1
		    AND ra.collective_id = $2
		    AND ra.scope_type    = $3
		    AND ra.scope_id      = $4
		    AND p.slug           = $5
		)`,
		partnerID, collectiveID, scopeType, scopeID, permission,
	).Scan(&allowed)
	return allowed, err
}

func (s pgxRBACStore) CollectiveAllowsNative(ctx context.Context, collectiveID string) (bool, error) {
	if collectiveID == "" {
		return false, errors.New("CollectiveAllowsNative: collectiveID required")
	}
	// Pick the EFFECTIVE workspace.owner role for this collective: a collective-
	// scoped row (non-NULL collective_id) overrides the system row when present.
	// Then test whether that role grants skill:set-native.
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		WITH eff AS (
		  SELECT id FROM roles
		  WHERE slug = 'workspace.owner'
		    AND (collective_id IS NULL OR collective_id = $1)
		  ORDER BY collective_id DESC NULLS LAST
		  LIMIT 1
		)
		SELECT EXISTS (
		  SELECT 1
		  FROM eff
		  JOIN role_permissions rp ON rp.role_id = eff.id
		  JOIN permissions       p ON p.id       = rp.permission_id
		  WHERE p.slug = 'skill:set-native'
		)`,
		collectiveID,
	).Scan(&allowed)
	return allowed, err
}

func (s pgxRBACStore) SetCollectiveNativeAllowed(ctx context.Context, collectiveID string, allowed bool) error {
	if collectiveID == "" {
		return errors.New("SetCollectiveNativeAllowed: collectiveID required")
	}
	if allowed {
		// Remove the Sovereign-only override → fall back to the permissive system
		// workspace.owner role. Safe: no Partner is ever assigned the override role
		// (assignments resolve to the system role, NULLS FIRST), so no FK blocks it.
		_, err := s.pool.Exec(ctx,
			`DELETE FROM roles WHERE slug = 'workspace.owner' AND collective_id = $1`,
			collectiveID,
		)
		return err
	}
	// Install the override: a collective-scoped workspace.owner role with NO
	// skill:set-native grant. Its mere presence makes CollectiveAllowsNative false.
	_, err := s.pool.Exec(ctx, `
		INSERT INTO roles (slug, name, description, collective_id)
		VALUES ('workspace.owner', 'Workspace Owner (Sovereign-only)',
		        'Collective override (ADR-0138): Native skill mode disabled', $1)
		ON CONFLICT (collective_id, slug) DO NOTHING`,
		collectiveID,
	)
	return err
}

func (s pgxRBACStore) ResolveRole(ctx context.Context, roleSlug, collectiveID string) (string, error) {
	var roleID string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM roles
		WHERE slug = $1 AND (collective_id IS NULL OR collective_id = $2)
		ORDER BY collective_id NULLS FIRST
		LIMIT 1
	`, roleSlug, collectiveID).Scan(&roleID)
	return roleID, err
}

func (s pgxRBACStore) AssignRole(
	ctx context.Context,
	partnerID, roleID, scopeType, scopeID, collectiveID, grantedBy string,
) error {
	var gb any
	if grantedBy != "" {
		gb = grantedBy
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (partner_id, role_id, scope_type, scope_id) DO NOTHING
	`, partnerID, roleID, scopeType, scopeID, collectiveID, gb)
	return err
}

func (s pgxRBACStore) RevokeRole(
	ctx context.Context,
	partnerID, roleSlug, scopeType, scopeID, collectiveID string,
) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM role_assignments
		WHERE partner_id = $1
		  AND scope_type = $2
		  AND scope_id   = $3
		  AND collective_id = $4
		  AND role_id IN (
		    SELECT id FROM roles
		    WHERE slug = $5 AND (collective_id IS NULL OR collective_id = $4)
		  )
	`, partnerID, scopeType, scopeID, collectiveID, roleSlug)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
