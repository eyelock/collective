package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxGoldStore is the Postgres-backed goldStore (ADR-0146). SQL covered by
// E2E, excluded from unit diff-coverage (ADR-0036).
type pgxGoldStore struct{ pool *pgxpool.Pool }

func (s pgxGoldStore) HasPassingSilver(ctx context.Context, skillID, collectiveID string) (bool, error) {
	var ok bool
	// Gold monitors what agents run, so only a pass on the live version's own
	// content counts — not a draft's, nor an earlier version's (ADR-0186 §5).
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM skill_evals e
			JOIN skills sk ON sk.id = e.skill_id
			JOIN skill_versions v ON v.id = sk.live_version_id
			WHERE e.skill_id = $1 AND e.collective_id = $2 AND e.kind = 'silver' AND e.status = 'passed'
			  AND e.content_hash = v.content_hash
		)`,
		skillID, collectiveID,
	).Scan(&ok)
	return ok, err
}

func (s pgxGoldStore) GetEnrollment(ctx context.Context, skillID, collectiveID string) (goldEnrollment, []goldTarget, bool, error) {
	var e goldEnrollment
	var enrolledAt time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT skill_id::text, enrolled_by::text, cadence_days, spend_cap_cents, paused, enrolled_at
		FROM skill_gold_enrollment WHERE skill_id = $1 AND collective_id = $2`,
		skillID, collectiveID,
	).Scan(&e.SkillID, &e.EnrolledBy, &e.CadenceDays, &e.SpendCapCents, &e.Paused, &enrolledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return goldEnrollment{}, nil, false, nil
	}
	if err != nil {
		return goldEnrollment{}, nil, false, err
	}
	e.EnrolledAt = enrolledAt.UTC().Format(time.RFC3339)

	rows, err := s.pool.Query(ctx, `
		SELECT t.id::text, t.vendor, t.model, t.next_check_at,
		       COALESCE((SELECT status FROM skill_evals se
		                 WHERE se.skill_id = $1 AND se.kind = 'gold' AND se.vendor = t.vendor AND se.model = t.model
		                   AND se.status IN ('passed', 'failed')
		                 ORDER BY se.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT (se.benchmark->'run_summary'->'with_skill'->>'pass_rate')::float8 FROM skill_evals se
		                 WHERE se.skill_id = $1 AND se.kind = 'gold' AND se.vendor = t.vendor AND se.model = t.model
		                   AND se.status IN ('passed', 'failed')
		                 ORDER BY se.created_at DESC LIMIT 1), 0),
		       COALESCE((SELECT se.detail LIKE 'regressed:%' FROM skill_evals se
		                 WHERE se.skill_id = $1 AND se.kind = 'gold' AND se.vendor = t.vendor AND se.model = t.model
		                   AND se.status IN ('passed', 'failed')
		                 ORDER BY se.created_at DESC LIMIT 1), false)
		FROM skill_gold_targets t
		WHERE t.skill_id = $1
		ORDER BY t.added_at`,
		skillID,
	)
	if err != nil {
		return e, nil, true, err
	}
	defer rows.Close()
	var targets []goldTarget
	for rows.Next() {
		var t goldTarget
		var nextCheck time.Time
		if err := rows.Scan(&t.ID, &t.Vendor, &t.Model, &nextCheck, &t.LastStatus, &t.LastPassRate, &t.Regressed); err != nil {
			return e, nil, true, err
		}
		t.NextCheckAt = nextCheck.UTC().Format(time.RFC3339)
		targets = append(targets, t)
	}
	return e, targets, true, rows.Err()
}

func (s pgxGoldStore) Enroll(ctx context.Context, skillID, collectiveID, enrolledBy string, cadenceDays, spendCapCents int, targets []goldTargetInput) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		INSERT INTO skill_gold_enrollment (skill_id, collective_id, enrolled_by, cadence_days, spend_cap_cents)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (skill_id) DO UPDATE SET cadence_days = $4, spend_cap_cents = $5, paused = false
		WHERE skill_gold_enrollment.enrolled_by = $3`,
		skillID, collectiveID, enrolledBy, cadenceDays, spendCapCents,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errGoldNotEnroller
	}
	for _, t := range targets {
		_, err = tx.Exec(ctx, `
			INSERT INTO skill_gold_targets (skill_id, vendor, model)
			VALUES ($1, $2, $3)
			ON CONFLICT (skill_id, vendor, model) DO NOTHING`,
			skillID, t.Vendor, t.Model,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s pgxGoldStore) PatchEnrollment(ctx context.Context, skillID, collectiveID string, patch goldPatchRequest, raiser string) error {
	// The condition is part of the update, so a reduction is judged against the
	// values it replaces, not against values read earlier.
	tag, err := s.pool.Exec(ctx, `
		UPDATE skill_gold_enrollment SET
		  paused = COALESCE($3, paused),
		  cadence_days = COALESCE($4, cadence_days),
		  spend_cap_cents = COALESCE($5, spend_cap_cents)
		WHERE skill_id = $1 AND collective_id = $2
		  AND (enrolled_by::text = $6 OR (
		        ($3::boolean IS NOT FALSE OR NOT paused)
		    AND ($4::int IS NULL OR $4::int >= cadence_days)
		    AND ($5::int IS NULL OR $5::int <= spend_cap_cents)))`,
		skillID, collectiveID, patch.Paused, patch.CadenceDays, patch.SpendCapCents, raiser,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errGoldNotEnroller
	}
	return nil
}

func (s pgxGoldStore) Unenroll(ctx context.Context, skillID, collectiveID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM skill_gold_enrollment WHERE skill_id = $1 AND collective_id = $2`, skillID, collectiveID)
	return err
}

func (s pgxGoldStore) AddTarget(ctx context.Context, skillID, collectiveID, vendor, model, enroller string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO skill_gold_targets (skill_id, vendor, model)
		SELECT skill_id, $2, $3 FROM skill_gold_enrollment WHERE skill_id = $1 AND collective_id = $4 AND enrolled_by::text = $5
		ON CONFLICT (skill_id, vendor, model) DO UPDATE SET vendor = EXCLUDED.vendor
		RETURNING id::text`,
		skillID, vendor, model, collectiveID, enroller,
	).Scan(&id)
	return id, err
}

func (s pgxGoldStore) RemoveTarget(ctx context.Context, skillID, collectiveID, targetID string) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM skill_gold_targets t USING skill_gold_enrollment e
		WHERE t.id = $1 AND t.skill_id = $2 AND t.skill_id = e.skill_id AND e.collective_id = $3`,
		targetID, skillID, collectiveID,
	)
	return err
}

func (s pgxGoldStore) GetTarget(ctx context.Context, skillID, collectiveID, targetID string) (dueTarget, bool, error) {
	var d dueTarget
	err := s.pool.QueryRow(ctx, `
		SELECT t.id::text, t.skill_id::text, e.collective_id::text, e.enrolled_by::text,
		       t.vendor, t.model, e.cadence_days, e.spend_cap_cents, t.last_content_hash
		FROM skill_gold_targets t
		JOIN skill_gold_enrollment e ON e.skill_id = t.skill_id
		WHERE t.id = $1 AND t.skill_id = $2 AND e.collective_id = $3`,
		targetID, skillID, collectiveID,
	).Scan(&d.TargetID, &d.SkillID, &d.CollectiveID, &d.EnrolledBy,
		&d.Vendor, &d.Model, &d.CadenceDays, &d.SpendCapCents, &d.LastHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return dueTarget{}, false, nil
	}
	if err != nil {
		return dueTarget{}, false, err
	}
	return d, true, nil
}

func (s pgxGoldStore) ModelExists(ctx context.Context, vendor, model string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM llm_models WHERE vendor = $1 AND model = $2 AND enabled = true)`,
		vendor, model,
	).Scan(&ok)
	return ok, err
}

func (s pgxGoldStore) DueTargets(ctx context.Context, now time.Time) ([]dueTarget, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.id::text, t.skill_id::text, sk.name, e.collective_id::text, e.enrolled_by::text,
		       t.vendor, t.model, e.cadence_days, e.spend_cap_cents, t.last_content_hash
		FROM skill_gold_targets t
		JOIN skill_gold_enrollment e ON e.skill_id = t.skill_id
		JOIN skills sk ON sk.id = t.skill_id
		WHERE NOT e.paused AND t.next_check_at <= $1
		ORDER BY t.next_check_at`,
		now,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dueTarget
	for rows.Next() {
		var d dueTarget
		if err := rows.Scan(&d.TargetID, &d.SkillID, &d.SkillName, &d.CollectiveID, &d.EnrolledBy,
			&d.Vendor, &d.Model, &d.CadenceDays, &d.SpendCapCents, &d.LastHash); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s pgxGoldStore) SkillContentHash(ctx context.Context, skillID, collectiveID string) (string, bool, error) {
	return fetchSkillContentHash(ctx, s.pool, skillID, collectiveID)
}

// fetchSkillContentHash returns the content hash of the skill's LIVE version
// (ADR-0186): the plaintext identity computed when that version was frozen.
// Gold and routing use it — both concern what agents run. Bronze, Silver and security
// scans stamp the hash of the version they froze for the run instead.
func fetchSkillContentHash(ctx context.Context, pool *pgxpool.Pool, skillID, collectiveID string) (string, bool, error) {
	var hash string
	err := pool.QueryRow(ctx, `
		SELECT v.content_hash
		FROM skills s JOIN skill_versions v ON v.id = s.live_version_id
		WHERE s.id = $1 AND s.collective_id = $2`,
		skillID, collectiveID,
	).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return hash, true, nil
}

func (s pgxGoldStore) MarkTargetSkipped(ctx context.Context, targetID, skillID, collectiveID, vendor, model, hash string, cadenceDays int) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `
		UPDATE skill_gold_targets SET next_check_at = now() + make_interval(days => $2) WHERE id = $1`,
		targetID, cadenceDays,
	)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO skill_evals (skill_id, collective_id, kind, status, detail, vendor, model, content_hash, skill_version_id)
		VALUES ($1, $2, 'gold', 'skipped', 'unchanged since last run', $3, $4, $5,
		        (SELECT v.id FROM skill_versions v WHERE v.skill_id = $1 AND v.content_hash = $5 ORDER BY v.seq DESC LIMIT 1))`,
		skillID, collectiveID, vendor, model, hash,
	)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s pgxGoldStore) MarkTargetRun(ctx context.Context, targetID, newHash string, cadenceDays int) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_gold_targets
		SET last_content_hash = $2, next_check_at = now() + make_interval(days => $3)
		WHERE id = $1`,
		targetID, newHash, cadenceDays,
	)
	return err
}

func (s pgxGoldStore) RetryTargetLater(ctx context.Context, targetID string, after time.Duration) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_gold_targets SET next_check_at = now() + make_interval(secs => $2) WHERE id = $1`,
		targetID, after.Seconds(),
	)
	return err
}

func (s pgxGoldStore) GoldSpendCents(ctx context.Context, skillID string, since time.Time) (int, error) {
	var cents float64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(computed_cost) * 100, 0) FROM llm_usage
		WHERE skill_id = $1 AND eval_kind = 'gold' AND occurred_at > $2`,
		skillID, since,
	).Scan(&cents)
	return int(cents), err
}

func (s pgxGoldStore) PreviousGoldPassRate(ctx context.Context, skillID, vendor, model, currentRunID string) (float64, string, string, bool, error) {
	var rate float64
	var status, detail string
	err := s.pool.QueryRow(ctx, `
		SELECT status, COALESCE((benchmark->'run_summary'->'with_skill'->>'pass_rate')::float8, 0), COALESCE(detail, '')
		FROM skill_evals
		WHERE skill_id = $1 AND kind = 'gold' AND vendor = $2 AND model = $3 AND status IN ('passed', 'failed') AND id <> $4
		ORDER BY created_at DESC LIMIT 1`,
		skillID, vendor, model, currentRunID,
	).Scan(&status, &rate, &detail)
	if errors.Is(err, pgx.ErrNoRows) {
		// First real run for this target — fall back to the skill's last
		// passing Silver row, any model (ADR-0146 §5).
		err2 := s.pool.QueryRow(ctx, `
			SELECT status, COALESCE((benchmark->'run_summary'->'with_skill'->>'pass_rate')::float8, 0)
			FROM skill_evals
			WHERE skill_id = $1 AND kind = 'silver' AND status = 'passed'
			ORDER BY created_at DESC LIMIT 1`,
			skillID,
		).Scan(&status, &rate)
		if errors.Is(err2, pgx.ErrNoRows) {
			return 0, "", "", false, nil
		}
		if err2 != nil {
			return 0, "", "", false, err2
		}
		return rate, status, "", true, nil
	}
	if err != nil {
		return 0, "", "", false, err
	}
	return rate, status, detail, true, nil
}

func (s pgxGoldStore) MarkRunRegressed(ctx context.Context, runID, marker string) error {
	_, err := s.pool.Exec(ctx, `UPDATE skill_evals SET detail = $2 WHERE id = $1`, runID, marker)
	return err
}

func (s pgxGoldStore) NotifyPartner(ctx context.Context, collectiveID, partnerID, notificationType, preview string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var notifID string
	err = tx.QueryRow(ctx, `
		INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
		VALUES ($1, 'partner', $2, $3, gen_random_uuid(), $4)
		RETURNING id::text`,
		collectiveID, partnerID, notificationType, preview,
	).Scan(&notifID)
	if err != nil {
		return err
	}
	// Fan out to every enabled, carrier-bound route (mirrors the notifier's
	// fanOutChannelDeliveries, ADR-0122 — the notifier's own drainDeliveries
	// loop polls channel_deliveries regardless of which service inserted it).
	_, err = tx.Exec(ctx, `
		INSERT INTO channel_deliveries (notification_id, route_id, status)
		SELECT $1, dr.id, 'pending'
		FROM delivery_routes dr
		WHERE dr.collective_id = $2 AND dr.recipient_kind = 'partner' AND dr.recipient_id = $3
		  AND dr.enabled = true AND dr.integration_id IS NOT NULL
		ON CONFLICT (notification_id, route_id) DO NOTHING`,
		notifID, collectiveID, partnerID,
	)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s pgxGoldStore) HasPermission(ctx context.Context, collectiveID, partnerID, permission, scopeType, scopeID string) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1
		  FROM role_assignments ra
		  JOIN partners         m  ON m.id       = ra.partner_id AND m.deactivated_at IS NULL
		  JOIN role_permissions rp ON rp.role_id = ra.role_id
		  JOIN permissions      p  ON p.id       = rp.permission_id
		  WHERE ra.partner_id = $1 AND ra.collective_id = $2
		    AND ra.scope_type = $3 AND ra.scope_id = $4 AND p.slug = $5
		)`,
		partnerID, collectiveID, scopeType, scopeID, permission,
	).Scan(&allowed)
	return allowed, err
}
