package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// channelStore is the data-access seam for notification routing (ADR-0030,
// ADR-0122). It owns two split primitives: delivery routes (outbound — "reach me
// there", carrying a carrier integration) and identity links (inbound —
// "recognise me as this"). Handlers depend on this interface, not on
// *pgxpool.Pool, so ownership/validation branches stay unit-testable; the SQL
// layer itself is E2E-owned (ADR-0036).
type channelStore interface {
	// --- delivery routes (outbound) ---

	// CreateRoute upserts a route; re-adding re-enables it and updates the carrier.
	CreateRoute(ctx context.Context, collectiveID, partnerID, adapter, integrationID, address string) (string, error)
	ListRoutes(ctx context.Context, collectiveID, partnerID string) ([]DeliveryRoute, error)
	SetRouteEnabled(ctx context.Context, routeID, collectiveID, partnerID string, enabled bool) (int64, error)
	DeleteRoute(ctx context.Context, routeID, collectiveID, partnerID string) (int64, error)
	// LoadOwnedRoute loads a route the caller owns. hasCarrier is false when the
	// route has no integration (unsendable). pgx.ErrNoRows if absent / not theirs.
	LoadOwnedRoute(ctx context.Context, routeID, collectiveID, partnerID string) (adapter, address string, enabled, hasCarrier bool, err error)
	// InsertTestNotification writes a synthetic notification + its single
	// delivery row for one route, atomically. Returns the notification id.
	InsertTestNotification(ctx context.Context, collectiveID, partnerID, routeID string) (string, error)

	// --- carrier selection (ADR-0122: own ∪ collective-offered) ---

	// ListCarriers returns the integrations the partner may use as a carrier for
	// adapter: their own instances plus the collective-offered ones.
	ListCarriers(ctx context.Context, collectiveID, partnerID, adapter string) ([]Carrier, error)
	// CarrierValid reports whether integrationID is a valid carrier for the
	// partner on adapter (exists, same collective, matching adapter, own-or-collective).
	CarrierValid(ctx context.Context, collectiveID, partnerID, adapter, integrationID string) (bool, error)

	// --- identity links (inbound) ---

	// CreateIdentity records the caller's claim to an external handle, not yet
	// proven. integrationID is empty for email. Making the same link again, letter
	// case ignored, answers the existing one. Other members' claims to the handle
	// do not matter: it is proof that decides whose it is.
	CreateIdentity(ctx context.Context, collectiveID, partnerID, adapter, address, integrationID string) (string, error)
	ListIdentities(ctx context.Context, collectiveID, partnerID string) ([]IdentityLink, error)
	// DeleteIdentity removes one of the caller's links: an unproven one is
	// deleted, a proven one is ended, which frees the handle and keeps the record.
	DeleteIdentity(ctx context.Context, identityID, collectiveID, partnerID string) (int64, error)

	// --- admin oversight ---

	// ListCollectiveRoutes returns every delivery route in the collective with the
	// owning Partner's username + carrier name + a delivery-health rollup.
	ListCollectiveRoutes(ctx context.Context, collectiveID string) ([]CollectiveRoute, error)
	// ListHeldHandles and ListReleasedHandles are the handles deactivated members
	// still hold, and the ones an admin has released. ReleaseHandle releases one.
	ListHeldHandles(ctx context.Context, collectiveID string) ([]HeldHandle, error)
	ListReleasedHandles(ctx context.Context, collectiveID string) ([]ReleasedHandle, error)
	ReleaseHandle(ctx context.Context, identityID, collectiveID, adminID string) error
}

// DeliveryRoute is one outbound route, with the carrier integration resolved to
// a name for display (no UUIDs in the UI — ADR standing rule).
type DeliveryRoute struct {
	ID          string    `json:"route_id"`
	Adapter     string    `json:"adapter"`
	Address     string    `json:"address"`
	CarrierID   string    `json:"carrier_id,omitempty"`
	CarrierName string    `json:"carrier_name"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

// IdentityLink is a member's claim to an external handle, tied to the
// integration it lives in (ADR-0135), resolved to a name for display (no UUIDs
// in the UI). An email link names no integration.
type IdentityLink struct {
	ID              string    `json:"identity_id"`
	Adapter         string    `json:"adapter"`
	Address         string    `json:"address"`
	IntegrationID   string    `json:"integration_id,omitempty"`
	IntegrationName string    `json:"integration_name,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	// State is one of the identity states below. Only a proven link credits the
	// member with what arrives from the handle.
	State    string     `json:"state"`
	ProvenAt *time.Time `json:"proven_at,omitempty"`
}

// The states a link is listed in. Waiting: a code or line has been given out and
// can still be used. Held: the member showed control of the handle, but another
// member has already proven it.
const (
	identityProven    = "proven"
	identityNotProven = "not_proven"
	identityWaiting   = "waiting"
	identityHeld      = "held"
)

// identityProofTries is how many wrong codes end a code.
const identityProofTries = 5

// Carrier is one integration offered as a route carrier, by name.
type Carrier struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Scope string `json:"scope"` // "partner" | "collective"
}

// CollectiveRoute is one delivery route plus a delivery-health rollup, for the
// collective-wide admin oversight table.
type CollectiveRoute struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Adapter   string `json:"adapter"`
	Address   string `json:"address"`
	Carrier   string `json:"carrier"`
	Enabled   bool   `json:"enabled"`
	Delivered int64  `json:"delivered"`
	Failed    int64  `json:"failed"`
	Pending   int64  `json:"pending"`
}

// pgxChannelStore is the Postgres-backed channelStore.
type pgxChannelStore struct {
	pool *pgxpool.Pool
}

func (s pgxChannelStore) CreateRoute(ctx context.Context, collectiveID, partnerID, adapter, integrationID, address string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO delivery_routes (collective_id, recipient_kind, recipient_id, adapter, integration_id, address)
		VALUES ($1, 'partner', $2, $3, $4::uuid, $5)
		ON CONFLICT (collective_id, recipient_kind, recipient_id, adapter, address)
		DO UPDATE SET enabled = true, integration_id = EXCLUDED.integration_id
		RETURNING id::text
	`, collectiveID, partnerID, adapter, integrationID, address).Scan(&id)
	return id, err
}

func (s pgxChannelStore) ListRoutes(ctx context.Context, collectiveID, partnerID string) ([]DeliveryRoute, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT dr.id::text, dr.adapter, dr.address, COALESCE(dr.integration_id::text, ''),
		       COALESCE(i.display_name, ''), dr.enabled, dr.created_at
		FROM delivery_routes dr
		LEFT JOIN integrations i ON i.id = dr.integration_id
		WHERE dr.collective_id = $1 AND dr.recipient_kind = 'partner' AND dr.recipient_id = $2
		ORDER BY dr.adapter, dr.address
		LIMIT 500
	`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeliveryRoute{}
	for rows.Next() {
		var r DeliveryRoute
		if err := rows.Scan(&r.ID, &r.Adapter, &r.Address, &r.CarrierID, &r.CarrierName, &r.Enabled, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("delivery route list truncated at LIMIT cap",
			"collective_id", collectiveID, "partner_id", partnerID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxChannelStore) SetRouteEnabled(ctx context.Context, routeID, collectiveID, partnerID string, enabled bool) (int64, error) {
	ct, err := s.pool.Exec(ctx, `
		UPDATE delivery_routes SET enabled = $1
		WHERE id = $2 AND collective_id = $3 AND recipient_kind = 'partner' AND recipient_id = $4
	`, enabled, routeID, collectiveID, partnerID)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

func (s pgxChannelStore) DeleteRoute(ctx context.Context, routeID, collectiveID, partnerID string) (int64, error) {
	ct, err := s.pool.Exec(ctx, `
		DELETE FROM delivery_routes
		WHERE id = $1 AND collective_id = $2 AND recipient_kind = 'partner' AND recipient_id = $3
	`, routeID, collectiveID, partnerID)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

func (s pgxChannelStore) LoadOwnedRoute(ctx context.Context, routeID, collectiveID, partnerID string) (adapter, address string, enabled, hasCarrier bool, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT adapter, address, enabled, integration_id IS NOT NULL
		FROM delivery_routes
		WHERE id = $1 AND collective_id = $2 AND recipient_kind = 'partner' AND recipient_id = $3
	`, routeID, collectiveID, partnerID).Scan(&adapter, &address, &enabled, &hasCarrier)
	return
}

func (s pgxChannelStore) InsertTestNotification(ctx context.Context, collectiveID, partnerID, routeID string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var notifID string
	err = tx.QueryRow(ctx, `
		INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
		VALUES ($1, 'partner', $2, 'channel_test', gen_random_uuid(), 'Test notification from Collective')
		RETURNING id::text
	`, collectiveID, partnerID).Scan(&notifID)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO channel_deliveries (notification_id, route_id, status)
		VALUES ($1, $2, 'pending')
	`, notifID, routeID)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return notifID, nil
}

func (s pgxChannelStore) ListCarriers(ctx context.Context, collectiveID, partnerID, adapter string) ([]Carrier, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, display_name, owner_scope
		FROM integrations
		WHERE collective_id = $1 AND kind = $2
		  AND (owner_scope = 'collective' OR partner_id = $3::uuid)
		ORDER BY display_name
		LIMIT 500
	`, collectiveID, adapter, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Carrier{}
	for rows.Next() {
		var c Carrier
		if err := rows.Scan(&c.ID, &c.Name, &c.Scope); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("carrier list truncated at LIMIT cap",
			"collective_id", collectiveID, "partner_id", partnerID, "adapter", adapter, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxChannelStore) CarrierValid(ctx context.Context, collectiveID, partnerID, adapter, integrationID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM integrations
			WHERE id = $4::uuid AND collective_id = $1 AND kind = $2
			  AND (owner_scope = 'collective' OR partner_id = $3::uuid)
		)
	`, collectiveID, adapter, partnerID, integrationID).Scan(&ok)
	return ok, err
}

func (s pgxChannelStore) CreateIdentity(ctx context.Context, collectiveID, partnerID, adapter, address, integrationID string) (string, error) {
	var integ any
	if integrationID != "" {
		integ = integrationID
	}
	// An email link is the same link whatever sender its proof recorded. The
	// conflict clause answers the existing row when two requests race.
	var id string
	err := s.pool.QueryRow(ctx, `
		WITH mine AS (
			SELECT id FROM external_identities
			WHERE collective_id = $1 AND partner_id = $2::uuid AND adapter = $3
			  AND lower(address) = lower($4) AND ended_at IS NULL
			  AND (adapter = 'email' OR integration_id = $5::uuid)
			ORDER BY proven_at, created_at, id
			LIMIT 1
		), made AS (
			INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id)
			SELECT $1::uuid, $2::uuid, $3, $4, $5::uuid
			WHERE NOT EXISTS (SELECT 1 FROM mine)
			ON CONFLICT (collective_id, partner_id, adapter, lower(address), integration_id) WHERE ended_at IS NULL
			DO UPDATE SET address = external_identities.address
			RETURNING id
		)
		SELECT id::text FROM mine UNION ALL SELECT id::text FROM made
	`, collectiveID, partnerID, adapter, address, integ).Scan(&id)
	return id, err
}

func (s pgxChannelStore) ListIdentities(ctx context.Context, collectiveID, partnerID string) ([]IdentityLink, error) {
	// An email proof records the sender that carried its code; the link itself
	// names no integration. The newest code or line decides waiting and held.
	rows, err := s.pool.Query(ctx, `
		SELECT e.id::text, e.adapter, e.address,
		       COALESCE(i.id::text, CASE WHEN e.adapter <> 'email' THEN e.integration_id::text END, ''),
		       COALESCE(i.display_name, ''),
		       e.created_at, e.proven_at,
		       CASE
		         WHEN e.proven_at IS NOT NULL THEN $3::text
		         WHEN c.outcome = 'held' THEN $4::text
		         WHEN c.outcome IS NULL AND c.expires_at > now() AND c.attempts < $7 THEN $5::text
		         ELSE $6::text
		       END
		FROM external_identities e
		LEFT JOIN integrations i
		  ON i.id = e.integration_id AND i.collective_id = e.collective_id AND e.adapter <> 'email'
		LEFT JOIN LATERAL (
			SELECT outcome, expires_at, attempts FROM external_identity_challenges
			WHERE collective_id = e.collective_id AND partner_id = e.partner_id AND identity_id = e.id
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		) c ON true
		WHERE e.collective_id = $1 AND e.partner_id = $2 AND e.ended_at IS NULL
		ORDER BY e.adapter, e.address, e.created_at
		LIMIT 500
	`, collectiveID, partnerID, identityProven, identityHeld, identityWaiting, identityNotProven, identityProofTries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IdentityLink{}
	for rows.Next() {
		var l IdentityLink
		if err := rows.Scan(&l.ID, &l.Adapter, &l.Address, &l.IntegrationID, &l.IntegrationName, &l.CreatedAt, &l.ProvenAt, &l.State); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("identity link list truncated at LIMIT cap",
			"collective_id", collectiveID, "partner_id", partnerID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxChannelStore) DeleteIdentity(ctx context.Context, identityID, collectiveID, partnerID string) (int64, error) {
	var affected int64
	err := s.pool.QueryRow(ctx, `
		WITH ended AS (
			UPDATE external_identities SET ended_at = now(), end_reason = 'unlinked', ended_by = $3::uuid
			WHERE id = $1 AND collective_id = $2 AND partner_id = $3::uuid
			  AND proven_at IS NOT NULL AND ended_at IS NULL
			RETURNING id
		), deleted AS (
			DELETE FROM external_identities
			WHERE id = $1 AND collective_id = $2 AND partner_id = $3::uuid AND proven_at IS NULL
			RETURNING id
		)
		SELECT (SELECT count(*) FROM ended) + (SELECT count(*) FROM deleted)
	`, identityID, collectiveID, partnerID).Scan(&affected)
	return affected, err
}

func (s pgxChannelStore) ListCollectiveRoutes(ctx context.Context, collectiveID string) ([]CollectiveRoute, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT dr.id::text, p.username, dr.adapter, dr.address,
		       COALESCE(i.display_name, ''), dr.enabled,
		       COUNT(d.id) FILTER (WHERE d.status = 'ok'),
		       COUNT(d.id) FILTER (WHERE d.status = 'permanent_failure'),
		       COUNT(d.id) FILTER (WHERE d.status IN ('pending','retry'))
		FROM delivery_routes dr
		JOIN partners p ON p.id = dr.recipient_id AND dr.recipient_kind = 'partner'
		LEFT JOIN integrations i ON i.id = dr.integration_id
		LEFT JOIN channel_deliveries d ON d.route_id = dr.id
		WHERE dr.collective_id = $1
		GROUP BY dr.id, p.username, dr.adapter, dr.address, i.display_name, dr.enabled
		ORDER BY p.username, dr.adapter
	`, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectiveRoute{}
	for rows.Next() {
		var c CollectiveRoute
		if err := rows.Scan(&c.ID, &c.Username, &c.Adapter, &c.Address, &c.Carrier, &c.Enabled, &c.Delivered, &c.Failed, &c.Pending); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
