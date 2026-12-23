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

	// CreateIdentity links an inbound address to the caller. Idempotent for the
	// caller's own address; pgx.ErrNoRows when the address is already another
	// recipient's (the unique (collective, adapter, address) is the guard).
	CreateIdentity(ctx context.Context, collectiveID, partnerID, adapter, address, integrationID string) (string, error)
	ListIdentities(ctx context.Context, collectiveID, partnerID string) ([]IdentityLink, error)
	DeleteIdentity(ctx context.Context, identityID, collectiveID, partnerID string) (int64, error)

	// --- admin oversight ---

	// ListCollectiveRoutes returns every delivery route in the collective with the
	// owning Partner's username + carrier name + a delivery-health rollup.
	ListCollectiveRoutes(ctx context.Context, collectiveID string) ([]CollectiveRoute, error)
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

// IdentityLink is one inbound attribution mapping, tied to the integration it
// lives in (ADR-0135) — resolved to a name for display (no UUIDs in the UI).
type IdentityLink struct {
	ID              string    `json:"identity_id"`
	Adapter         string    `json:"adapter"`
	Address         string    `json:"address"`
	IntegrationID   string    `json:"integration_id,omitempty"`
	IntegrationName string    `json:"integration_name,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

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
	// One identity row per (member, adapter, address, integration) — ADR-0135 §4.
	// The same address links independently to each integration on a workspace.
	// The conditional DO UPDATE returns the row only when it is already theirs, so
	// claiming another member's address on that integration yields no row
	// (pgx.ErrNoRows) → the handler returns 409. Re-linking your own is idempotent.
	var integ any
	if integrationID != "" {
		integ = integrationID
	}
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO identity_links (collective_id, recipient_kind, recipient_id, adapter, address, integration_id)
		VALUES ($1, 'partner', $2, $3, $4, $5)
		ON CONFLICT (collective_id, adapter, address, integration_id)
		DO UPDATE SET recipient_id = $2 WHERE identity_links.recipient_id = $2
		RETURNING id::text
	`, collectiveID, partnerID, adapter, address, integ).Scan(&id)
	return id, err
}

func (s pgxChannelStore) ListIdentities(ctx context.Context, collectiveID, partnerID string) ([]IdentityLink, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT il.id::text, il.adapter, il.address,
		       COALESCE(il.integration_id::text, ''), COALESCE(i.display_name, ''),
		       il.created_at
		FROM identity_links il
		LEFT JOIN integrations i ON i.id = il.integration_id
		WHERE il.collective_id = $1 AND il.recipient_kind = 'partner' AND il.recipient_id = $2
		ORDER BY il.adapter, il.address
		LIMIT 500
	`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IdentityLink{}
	for rows.Next() {
		var l IdentityLink
		if err := rows.Scan(&l.ID, &l.Adapter, &l.Address, &l.IntegrationID, &l.IntegrationName, &l.CreatedAt); err != nil {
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
	ct, err := s.pool.Exec(ctx, `
		DELETE FROM identity_links
		WHERE id = $1 AND collective_id = $2 AND recipient_kind = 'partner' AND recipient_id = $3
	`, identityID, collectiveID, partnerID)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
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
