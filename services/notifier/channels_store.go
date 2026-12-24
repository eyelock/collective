// fanOutChannelDeliveries + drainDeliveries — the notifier's delivery
// orchestration (ADR-0030, ADR-0122). The notifier owns the channel_deliveries
// queue, retries, and status, but holds NO credentials: it asks the gateway to
// send (POST /v1/internal/deliver), which decrypts the route's integration and
// runs the adapter. The adapter framework lives in adapters/channels.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/libs/auth"
)

const maxDeliveryAttempts = 5

// deliverAudience is the call-token audience for the gateway's outbound-delivery
// endpoint. Must match the gateway's internalDeliverAudience (ADR-0122).
const deliverAudience = "collective:internal/deliver"

var deliverHTTP = &http.Client{Timeout: 10 * time.Second}

// fanOutChannelDeliveries inserts one channel_deliveries row per enabled,
// carrier-bound delivery route of the notification's recipient. Idempotent.
// Called inside the notifier's transaction after the notification INSERT. Joins
// on the polymorphic recipient (kind,id), not partner_id (ADR-0122); routes
// without a carrier (integration_id NULL) are unsendable and skipped. Nothing
// is queued for a deactivated member (ADR-0144): the notification is kept and
// so are their routes, so reactivation restores delivery.
func fanOutChannelDeliveries(ctx context.Context, tx pgx.Tx, collectiveID, recipientKind, recipientID, notificationType, subjectID string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO channel_deliveries (notification_id, route_id, status)
		SELECT n.id, dr.id, 'pending'
		FROM notifications n
		JOIN delivery_routes dr
		  ON dr.collective_id  = n.collective_id
		 AND dr.recipient_kind = n.recipient_kind
		 AND dr.recipient_id   = n.recipient_id
		 AND dr.enabled = true
		 AND dr.integration_id IS NOT NULL
		WHERE n.collective_id  = $1
		  AND n.recipient_kind = $2
		  AND n.recipient_id   = $3
		  AND n.notification_type = $4
		  AND n.subject_id = $5
		  AND NOT EXISTS (
		    SELECT 1 FROM partners p
		    WHERE n.recipient_kind = 'partner' AND p.id = n.recipient_id AND p.deactivated_at IS NOT NULL
		  )
		ON CONFLICT (notification_id, route_id) DO NOTHING
	`, collectiveID, recipientKind, recipientID, notificationType, subjectID)
	return err
}

// deliverPayload is the body POSTed to the gateway's deliver endpoint. It names
// the carrier integration; the gateway decrypts it and runs the adapter.
type deliverPayload struct {
	CollectiveID   string `json:"collective_id"`
	IntegrationID  string `json:"integration_id"`
	Adapter        string `json:"adapter"`
	Address        string `json:"address"`
	Type           string `json:"type"`
	SubjectID      string `json:"subject_id"`
	Preview        string `json:"preview"`
	RecipientName  string `json:"recipient_name"`
	CollectiveSlug string `json:"collective_slug"`
	DeepLink       string `json:"deep_link"`
	RecipientID    string `json:"recipient_id"`
}

// dispatchDelivery asks the gateway to send one notification over one route and
// returns the adapter verdict (channels.Status*). Transport/HTTP failures are
// transient → StatusRetry; a 200 carries the gateway's classified verdict.
func dispatchDelivery(ctx context.Context, gatewayURL string, signer *auth.Signer, p deliverPayload) (string, error) {
	tok, err := signer.Mint(auth.CallTokenClaims{CollectiveID: p.CollectiveID}, deliverAudience, 0)
	if err != nil {
		return channels.StatusRetry, err
	}
	body, _ := json.Marshal(p)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gatewayURL+"/v1/internal/deliver", bytes.NewReader(body))
	if err != nil {
		return channels.StatusRetry, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := deliverHTTP.Do(req)
	if err != nil {
		return channels.StatusRetry, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return channels.StatusRetry, errors.New("gateway deliver " + resp.Status + ": " + string(b))
	}
	var out struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return channels.StatusRetry, err
	}
	if out.Error != "" {
		return out.Status, errors.New(out.Error)
	}
	return out.Status, nil
}

// closeForDeactivatedMember closes a queued delivery unsent when its recipient
// is deactivated now, or was deactivated after it was queued: a reactivation
// must not send it late, even if the notifier was not running in between. It
// reports whether it closed the delivery.
func closeForDeactivatedMember(ctx context.Context, pool *pgxpool.Pool, deliveryID string) (bool, error) {
	tag, err := pool.Exec(ctx, `
		UPDATE channel_deliveries cd
		SET status = 'permanent_failure', last_error = 'not sent: recipient was deactivated', updated_at = now()
		FROM notifications n
		WHERE cd.id = $1 AND n.id = cd.notification_id AND n.recipient_kind = 'partner'
		  AND (
		    EXISTS (SELECT 1 FROM partners p WHERE p.id = n.recipient_id AND p.deactivated_at IS NOT NULL)
		    OR EXISTS (
		      SELECT 1 FROM member_status_changes m
		      WHERE m.target_partner = n.recipient_id AND m.action = 'deactivated' AND m.occurred_at >= cd.created_at
		    )
		  )
	`, deliveryID)
	return tag.RowsAffected() > 0, err
}

// drainDeliveries pulls up to N pending|retry rows, asks the gateway to send
// each, and records the verdict. A deactivated member is sent nothing: their
// deliveries are closed instead, checked one at a time just before the send. The
// notifier never touches credentials or
// constructs adapters — the gateway does, behind /v1/internal/deliver.
func drainDeliveries(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, gatewayURL string, signer *auth.Signer) (int, error) {
	rows, err := pool.Query(ctx, `
		SELECT cd.id::text, dr.adapter, dr.address, COALESCE(dr.integration_id::text, ''),
		       n.collective_id::text, n.notification_type, COALESCE(n.subject_id::text, ''), COALESCE(n.preview, ''),
		       COALESCE(p.username, ''), col.slug, COALESCE(p.id::text, '')
		FROM channel_deliveries cd
		JOIN delivery_routes dr ON dr.id  = cd.route_id
		JOIN notifications n     ON n.id  = cd.notification_id
		LEFT JOIN partners p     ON p.id  = n.recipient_id AND n.recipient_kind = 'partner'
		JOIN collectives col     ON col.id = n.collective_id
		WHERE cd.status IN ('pending','retry')
		ORDER BY cd.created_at
		LIMIT 100
	`)
	if err != nil {
		return 0, err
	}
	type deliveryRow struct {
		deliveryID string
		p          deliverPayload
	}
	var batch []deliveryRow
	for rows.Next() {
		var d deliveryRow
		if err := rows.Scan(&d.deliveryID, &d.p.Adapter, &d.p.Address, &d.p.IntegrationID,
			&d.p.CollectiveID, &d.p.Type, &d.p.SubjectID, &d.p.Preview,
			&d.p.RecipientName, &d.p.CollectiveSlug, &d.p.RecipientID); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, d)
	}
	rows.Close()
	if len(batch) == 0 {
		return 0, nil
	}

	webBase := getenv("WEB_PUBLIC_URL", "http://localhost:7500")

	processed := 0
	for _, d := range batch {
		closed, err := closeForDeactivatedMember(ctx, pool, d.deliveryID)
		if err != nil {
			return processed, err
		}
		if closed {
			processed++
			continue
		}
		d.p.DeepLink = channels.DeepLink(webBase, d.p.Type, d.p.SubjectID)

		var status string
		var derr error
		if d.p.IntegrationID == "" {
			// Route lost its carrier after the delivery was queued — unsendable.
			status, derr = channels.StatusPermanentFailure, errors.New("route has no carrier integration")
		} else {
			status, derr = dispatchDelivery(ctx, gatewayURL, signer, d.p)
		}

		var lastErr string
		if derr != nil {
			lastErr = derr.Error()
		}

		switch status {
		case channels.StatusOK:
			_, _ = pool.Exec(ctx, `
				UPDATE channel_deliveries
				SET status = 'ok', delivered_at = now(), updated_at = now(),
				    attempts = attempts + 1, last_error = NULL
				WHERE id = $1
			`, d.deliveryID)
		case channels.StatusRetry:
			_, _ = pool.Exec(ctx, `
				UPDATE channel_deliveries
				SET status = CASE WHEN attempts + 1 >= $1 THEN 'permanent_failure' ELSE 'retry' END,
				    attempts = attempts + 1, last_error = $2, updated_at = now()
				WHERE id = $3
			`, maxDeliveryAttempts, lastErr, d.deliveryID)
		default:
			// permanent_failure (or any unrecognised verdict) — stop trying.
			_, _ = pool.Exec(ctx, `
				UPDATE channel_deliveries
				SET status = 'permanent_failure', attempts = attempts + 1,
				    last_error = $1, updated_at = now()
				WHERE id = $2
			`, lastErr, d.deliveryID)
		}
		processed++
		if derr != nil {
			logger.Info("channel delivery attempt", "adapter", d.p.Adapter, "address", d.p.Address, "status", status, "err", lastErr)
		}
	}
	return processed, nil
}
