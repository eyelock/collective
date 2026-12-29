// Handles held by deactivated members: a collective admin releases them.
//
//	GET  /v1/admin/external-identities               — held handles and past releases
//	POST /v1/admin/external-identities/{id}/release  — end one member's proof
//
// A deactivated member cannot remove their own link, so nobody else can prove the
// handle until an admin releases it. Both routes are gated by collective:admin,
// and reach only email proofs and proofs made through collective-owned
// integrations: a member's personal integration stays theirs. The ended row is the
// record of who released which handle, whose it was and when.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	errHandleNotFound     = errors.New("handle not found")
	errHandleHolderActive = errors.New("the member holding this handle is active")
)

// releasedHandlesLimit caps the past releases listed, newest first.
const releasedHandlesLimit = 100

// HeldHandle is a proof a deactivated member still holds.
type HeldHandle struct {
	ID              string    `json:"identity_id"`
	Username        string    `json:"username"`
	DisplayName     string    `json:"display_name"`
	Adapter         string    `json:"adapter"`
	Address         string    `json:"address"`
	IntegrationName string    `json:"integration_name,omitempty"`
	ProvenAt        time.Time `json:"proven_at"`
	DeactivatedAt   time.Time `json:"deactivated_at"`
}

// ReleasedHandle is one past release. Username is empty once the member has been
// removed, and ReleasedBy once the admin has.
type ReleasedHandle struct {
	ID              string    `json:"identity_id"`
	Username        string    `json:"username,omitempty"`
	Adapter         string    `json:"adapter"`
	Address         string    `json:"address"`
	IntegrationName string    `json:"integration_name,omitempty"`
	Reason          string    `json:"end_reason"`
	ReleasedBy      string    `json:"released_by,omitempty"`
	ReleasedAt      time.Time `json:"released_at"`
}

// An email proof records the sender that carried its code, which says nothing
// about the handle, so its integration is neither compared nor named.
func (s pgxChannelStore) ListHeldHandles(ctx context.Context, collectiveID string) ([]HeldHandle, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.id::text, p.username, p.display_name, e.adapter, e.address,
		       COALESCE(i.display_name, ''), e.proven_at, p.deactivated_at
		FROM external_identities e
		JOIN partners p ON p.id = e.partner_id AND p.collective_id = e.collective_id
		LEFT JOIN integrations i
		  ON i.id = e.integration_id AND i.collective_id = e.collective_id AND e.adapter <> 'email'
		WHERE e.collective_id = $1 AND e.proven_at IS NOT NULL AND e.ended_at IS NULL
		  AND p.deactivated_at IS NOT NULL
		  AND (e.adapter = 'email' OR i.owner_scope = 'collective')
		ORDER BY p.username, e.adapter, e.address, e.id
		LIMIT 500
	`, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HeldHandle{}
	for rows.Next() {
		var h HeldHandle
		if err := rows.Scan(&h.ID, &h.Username, &h.DisplayName, &h.Adapter, &h.Address, &h.IntegrationName, &h.ProvenAt, &h.DeactivatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("held handle list truncated at LIMIT cap",
			"collective_id", collectiveID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxChannelStore) ListReleasedHandles(ctx context.Context, collectiveID string) ([]ReleasedHandle, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.id::text, COALESCE(p.username, ''), e.adapter, e.address,
		       COALESCE(i.display_name, ''), e.end_reason, COALESCE(a.username, ''), e.ended_at
		FROM external_identities e
		LEFT JOIN partners p ON p.id = e.partner_id AND p.collective_id = e.collective_id
		LEFT JOIN partners a ON a.id = e.ended_by AND a.collective_id = e.collective_id
		LEFT JOIN integrations i
		  ON i.id = e.integration_id AND i.collective_id = e.collective_id AND e.adapter <> 'email'
		WHERE e.collective_id = $1 AND e.end_reason = 'released'
		ORDER BY e.ended_at DESC, e.id
		LIMIT $2
	`, collectiveID, releasedHandlesLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReleasedHandle{}
	for rows.Next() {
		var h ReleasedHandle
		if err := rows.Scan(&h.ID, &h.Username, &h.Adapter, &h.Address, &h.IntegrationName, &h.Reason, &h.ReleasedBy, &h.ReleasedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ReleaseHandle ends a deactivated member's proof and leaves them the same link,
// not proven, so it is still theirs to see if they come back. Releasing a handle
// already released changes nothing. errHandleNotFound when the collective holds
// no such proof within an admin's reach, errHandleHolderActive when the member
// can remove it themselves.
func (s pgxChannelStore) ReleaseHandle(ctx context.Context, identityID, collectiveID, adminID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		partnerID, endReason *string
		proven, ended, reach bool
	)
	err = tx.QueryRow(ctx, `
		SELECT e.partner_id::text, e.end_reason, e.proven_at IS NOT NULL, e.ended_at IS NOT NULL,
		       e.adapter = 'email' OR EXISTS (
		           SELECT 1 FROM integrations i
		           WHERE i.id = e.integration_id AND i.collective_id = e.collective_id
		             AND i.owner_scope = 'collective')
		FROM external_identities e
		WHERE e.id = $1 AND e.collective_id = $2
		FOR UPDATE
	`, identityID, collectiveID).Scan(&partnerID, &endReason, &proven, &ended, &reach)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return errHandleNotFound
	case err != nil:
		return err
	case ended && endReason != nil && *endReason == "released":
		return nil
	case ended || !proven || !reach || partnerID == nil:
		return errHandleNotFound
	}

	// Locked so a reactivation cannot land between the check and the release.
	var deactivated bool
	if err := tx.QueryRow(ctx, `
		SELECT deactivated_at IS NOT NULL FROM partners WHERE id = $1 AND collective_id = $2 FOR SHARE
	`, *partnerID, collectiveID).Scan(&deactivated); err != nil {
		return err
	}
	if !deactivated {
		return errHandleHolderActive
	}

	if _, err := tx.Exec(ctx, `
		UPDATE external_identities SET ended_at = now(), end_reason = 'released', ended_by = $2::uuid
		WHERE id = $1
	`, identityID, adminID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id)
		SELECT collective_id, partner_id, adapter, address, CASE WHEN adapter <> 'email' THEN integration_id END
		FROM external_identities WHERE id = $1
		ON CONFLICT (collective_id, partner_id, adapter, lower(address), integration_id) WHERE ended_at IS NULL
		DO NOTHING
	`, identityID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GET /v1/admin/external-identities
func (s *server) handleListHeldHandles(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	held, err := s.channels.ListHeldHandles(r.Context(), cid)
	if err != nil {
		s.logger.Error("list held handles failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	released, err := s.channels.ListReleasedHandles(r.Context(), cid)
	if err != nil {
		s.logger.Error("list released handles failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"held": held, "released": released})
}

// POST /v1/admin/external-identities/{id}/release
func (s *server) handleReleaseHandle(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	id := r.PathValue("id")
	err := errHandleNotFound
	if _, perr := uuid.Parse(id); perr == nil {
		err = s.channels.ReleaseHandle(r.Context(), id, cid, callerFromContext(r.Context()))
	}
	switch {
	case errors.Is(err, errHandleNotFound):
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "no handle with that id is held here"})
	case errors.Is(err, errHandleHolderActive):
		respondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "this member is active: they remove the link themselves"})
	case err != nil:
		s.logger.Error("release handle failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "release failed"})
	default:
		respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}
