package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxRoutingCandidateStore is the Postgres-backed routingCandidateStore.
type pgxRoutingCandidateStore struct{ pool *pgxpool.Pool }

// CandidateUniverse lists every (skill, collective) with an authored eval
// suite enabled on at least one agent — see the interface doc for the
// documented over-count approximation this feeds.
func (s pgxRoutingCandidateStore) CandidateUniverse(ctx context.Context) ([]routingSkillRef, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.id::text, s.collective_id::text, jsonb_array_length(COALESCE(v.evals_json->'evals', '[]'::jsonb))
		FROM skills s
		-- The live version's suite (ADR-0186): routing proves what agents run.
		JOIN skill_versions v ON v.id = s.live_version_id
		WHERE v.evals_json IS NOT NULL
		  AND EXISTS (SELECT 1 FROM agent_skills ags WHERE ags.skill_id = s.id AND ags.enabled)
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []routingSkillRef
	for rows.Next() {
		var r routingSkillRef
		if err := rows.Scan(&r.SkillID, &r.CollectiveID, &r.NCases); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s pgxRoutingCandidateStore) WindowStats(ctx context.Context, skillID, collectiveID string, since time.Time) (int64, float64, error) {
	var calls int64
	var cost float64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(u.computed_cost), 0)::float8
		FROM llm_usage u
		JOIN agent_skills ags ON ags.agent_id = u.agent_id AND ags.enabled
		WHERE ags.skill_id = $1 AND u.collective_id = $2 AND u.source = 'gateway' AND u.occurred_at >= $3
	`, skillID, collectiveID, since).Scan(&calls, &cost)
	if err != nil {
		return 0, 0, err
	}
	return calls, cost, nil
}

func (s pgxRoutingCandidateStore) CurrentServingModel(ctx context.Context, skillID, collectiveID string, since time.Time) (string, string, float64, bool, error) {
	var vendor, model string
	var rate float64
	err := s.pool.QueryRow(ctx, `
		SELECT u.vendor, u.model,
		       MAX(COALESCE(pb.input_per_mtok, 0) + COALESCE(pb.output_per_mtok, 0))::float8 AS rate
		FROM llm_usage u
		JOIN agent_skills ags ON ags.agent_id = u.agent_id AND ags.enabled
		LEFT JOIN LATERAL (
			SELECT input_per_mtok, output_per_mtok FROM llm_price_book
			WHERE vendor = u.vendor AND model = u.model AND effective_from <= now()
			ORDER BY effective_from DESC LIMIT 1
		) pb ON true
		WHERE ags.skill_id = $1 AND u.collective_id = $2 AND u.source = 'gateway' AND u.occurred_at >= $3
		GROUP BY u.vendor, u.model
		ORDER BY rate DESC NULLS LAST
		LIMIT 1
	`, skillID, collectiveID, since).Scan(&vendor, &model, &rate)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", "", 0, false, nil
		}
		return "", "", 0, false, err
	}
	return vendor, model, rate, true, nil
}

func (s pgxRoutingCandidateStore) EvalCostHistory(ctx context.Context, skillID, collectiveID string) (int64, float64, error) {
	var count int64
	var avg float64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(AVG(computed_cost), 0)::float8
		FROM llm_usage
		WHERE skill_id = $1 AND collective_id = $2 AND source = 'eval'
	`, skillID, collectiveID).Scan(&count, &avg)
	if err != nil {
		return 0, 0, err
	}
	return count, avg, nil
}

const candidateRowCols = `
	id::text, skill_id::text, collective_id::text, window_calls, window_cost::float8,
	current_vendor, current_model, cheapest_vendor, cheapest_model, cheapest_price_ratio,
	projected_monthly_saving::float8, sweep_cost_est::float8, candidate_models,
	status, sweep_runs_total, sweep_runs_done,
	COALESCE(proven_eval_id::text, ''), COALESCE(proven_vendor, ''), COALESCE(proven_model, ''),
	dismissed_until, COALESCE(accepted_by::text, ''), accepted_at
`

func scanCandidateRow(row pgx.Row) (routingCandidateRow, error) {
	var r routingCandidateRow
	var modelsJSON []byte
	if err := row.Scan(
		&r.ID, &r.SkillID, &r.CollectiveID, &r.WindowCalls, &r.WindowCost,
		&r.CurrentVendor, &r.CurrentModel, &r.CheapestVendor, &r.CheapestModel, &r.CheapestPriceRatio,
		&r.ProjectedMonthlySaving, &r.SweepCostEst, &modelsJSON,
		&r.Status, &r.SweepRunsTotal, &r.SweepRunsDone,
		&r.ProvenEvalID, &r.ProvenVendor, &r.ProvenModel,
		&r.DismissedUntil, &r.AcceptedBy, &r.AcceptedAt,
	); err != nil {
		return routingCandidateRow{}, err
	}
	if len(modelsJSON) > 0 {
		_ = json.Unmarshal(modelsJSON, &r.CandidateModels)
	}
	return r, nil
}

func (s pgxRoutingCandidateStore) GetCandidate(ctx context.Context, skillID, collectiveID string) (routingCandidateRow, bool, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+candidateRowCols+` FROM skill_routing_candidates WHERE skill_id = $1 AND collective_id = $2`, skillID, collectiveID)
	r, err := scanCandidateRow(row)
	if err != nil {
		if err == pgx.ErrNoRows {
			return routingCandidateRow{}, false, nil
		}
		return routingCandidateRow{}, false, err
	}
	return r, true, nil
}

// UpsertCandidate inserts or refreshes the computed stats, leaving status
// untouched on conflict (the ON CONFLICT clause never writes status —
// transitions are the caller's separate, explicit calls).
func (s pgxRoutingCandidateStore) UpsertCandidate(ctx context.Context, row routingCandidateRow) (string, error) {
	modelsJSON, err := json.Marshal(row.CandidateModels)
	if err != nil {
		return "", err
	}
	var id string
	err = s.pool.QueryRow(ctx, `
		INSERT INTO skill_routing_candidates (
			skill_id, collective_id, window_calls, window_cost,
			current_vendor, current_model, cheapest_vendor, cheapest_model, cheapest_price_ratio,
			projected_monthly_saving, sweep_cost_est, candidate_models, status, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'queued', now())
		ON CONFLICT (skill_id, collective_id) DO UPDATE SET
			window_calls = $3, window_cost = $4,
			current_vendor = $5, current_model = $6, cheapest_vendor = $7, cheapest_model = $8,
			cheapest_price_ratio = $9, projected_monthly_saving = $10, sweep_cost_est = $11,
			candidate_models = $12, updated_at = now()
		RETURNING id::text
	`, row.SkillID, row.CollectiveID, row.WindowCalls, row.WindowCost,
		row.CurrentVendor, row.CurrentModel, row.CheapestVendor, row.CheapestModel, row.CheapestPriceRatio,
		row.ProjectedMonthlySaving, row.SweepCostEst, modelsJSON,
	).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s pgxRoutingCandidateStore) SetStatus(ctx context.Context, candidateID, status string, dismissedUntil *time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_routing_candidates SET status = $2, dismissed_until = $3, updated_at = now() WHERE id = $1
	`, candidateID, status, dismissedUntil)
	return err
}

func (s pgxRoutingCandidateStore) StartSweep(ctx context.Context, candidateID string, runsTotal int) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_routing_candidates
		SET status = 'sweeping', sweep_started_at = now(), sweep_runs_total = $2, sweep_runs_done = 0, updated_at = now()
		WHERE id = $1
	`, candidateID, runsTotal)
	return err
}

func (s pgxRoutingCandidateStore) RecordSweepRunDone(ctx context.Context, candidateID string) (int, int, error) {
	var done, total int
	err := s.pool.QueryRow(ctx, `
		UPDATE skill_routing_candidates SET sweep_runs_done = sweep_runs_done + 1, updated_at = now()
		WHERE id = $1
		RETURNING sweep_runs_done, sweep_runs_total
	`, candidateID).Scan(&done, &total)
	if err != nil {
		return 0, 0, err
	}
	return done, total, nil
}

func (s pgxRoutingCandidateStore) MarkProven(ctx context.Context, candidateID, evalID, vendor, model string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_routing_candidates
		SET status = 'proven', proven_eval_id = $2, proven_vendor = $3, proven_model = $4, updated_at = now()
		WHERE id = $1
	`, candidateID, evalID, vendor, model)
	return err
}

func (s pgxRoutingCandidateStore) SweepSpentCents(ctx context.Context, skillID string, since time.Time) (int, error) {
	var cents int
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(computed_cost) * 100, 0)::int FROM llm_usage
		WHERE skill_id = $1 AND source = 'eval' AND occurred_at >= $2
	`, skillID, since).Scan(&cents)
	if err != nil {
		return 0, err
	}
	return cents, nil
}

func (s pgxRoutingCandidateStore) RoutingSweepSettings(ctx context.Context, collectiveID string) (string, int, bool, error) {
	var bearer string
	var cap int
	err := s.pool.QueryRow(ctx, `
		SELECT routing_sweep_bearer, routing_sweep_cap_cents FROM collective_eval_settings WHERE collective_id = $1
	`, collectiveID).Scan(&bearer, &cap)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "platform", routingSweepCapDefaultCents, false, nil
		}
		return "", 0, false, err
	}
	return bearer, cap, true, nil
}

func (s pgxRoutingCandidateStore) AcceptSweep(ctx context.Context, candidateID, acceptedBy string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_routing_candidates SET accepted_by = $2, accepted_at = now(), updated_at = now() WHERE id = $1
	`, candidateID, acceptedBy)
	return err
}

// AcceptDial writes the dial flip + candidate acceptance atomically (§4 — no
// partial state between skills.routing_fidelity and the candidate row).
func (s pgxRoutingCandidateStore) AcceptDial(ctx context.Context, skillID, candidateID, acceptedBy, evalID, vendor, model string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE skills SET routing_fidelity = 'pre_classify', routing_accepted_by = $2, routing_accepted_at = now(), routing_eval_id = $3
		WHERE id = $1
	`, skillID, acceptedBy, evalID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE skill_routing_candidates
		SET status = 'accepted', accepted_by = $2, accepted_at = now(), proven_vendor = $3, proven_model = $4, updated_at = now()
		WHERE id = $1
	`, candidateID, acceptedBy, vendor, model); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RevertDial writes the staleness reversion (§4 — visible, not a silent
// dark dial): Static + cleared consent columns, in the same transaction the
// caller uses to flip the candidate back to 'stale'.
func (s pgxRoutingCandidateStore) RevertDial(ctx context.Context, skillID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skills SET routing_fidelity = 'static', routing_accepted_by = NULL, routing_accepted_at = NULL, routing_eval_id = NULL
		WHERE id = $1
	`, skillID)
	return err
}

func (s pgxRoutingCandidateStore) SkillRoutingState(ctx context.Context, skillID, collectiveID string) (string, string, string, string, string, bool, error) {
	var workspaceID, fidelity, acceptedVendor, acceptedModel, evalID string
	err := s.pool.QueryRow(ctx, `
		SELECT s.workspace_id::text, s.routing_fidelity,
		       COALESCE(se.vendor, ''), COALESCE(se.model, ''), COALESCE(s.routing_eval_id::text, '')
		FROM skills s
		LEFT JOIN skill_evals se ON se.id = s.routing_eval_id
		WHERE s.id = $1 AND s.collective_id = $2
	`, skillID, collectiveID).Scan(&workspaceID, &fidelity, &acceptedVendor, &acceptedModel, &evalID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", "", "", "", "", false, nil
		}
		return "", "", "", "", "", false, err
	}
	return workspaceID, fidelity, acceptedVendor, acceptedModel, evalID, true, nil
}

func (s pgxRoutingCandidateStore) WorkspaceOwnerScope(ctx context.Context, workspaceID, collectiveID string) (string, error) {
	var scope string
	err := s.pool.QueryRow(ctx,
		`SELECT owner_scope FROM workspaces WHERE id = $1 AND collective_id = $2`,
		workspaceID, collectiveID).Scan(&scope)
	return scope, err
}

func (s pgxRoutingCandidateStore) WorkspaceOwnerPartner(ctx context.Context, workspaceID string) (string, bool, error) {
	var partnerID string
	err := s.pool.QueryRow(ctx, `
		SELECT ra.partner_id::text FROM role_assignments ra
		JOIN roles r ON r.id = ra.role_id
		WHERE ra.scope_type = 'workspace' AND ra.scope_id = $1 AND r.slug = 'workspace.owner'
		LIMIT 1
	`, workspaceID).Scan(&partnerID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", false, nil
		}
		return "", false, err
	}
	return partnerID, true, nil
}

// NotifyPartner mirrors skill_gold_store.go's pgxGoldStore.NotifyPartner
// exactly (ADR-0122 fan-out) — see that file's comment for the rationale on
// why this is duplicated rather than shared.
func (s pgxRoutingCandidateStore) NotifyPartner(ctx context.Context, collectiveID, partnerID, notificationType, preview string) error {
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
	_, err = tx.Exec(ctx, `
		INSERT INTO channel_deliveries (notification_id, route_id, status)
		SELECT $1, dr.id, 'pending'
		FROM delivery_routes dr
		WHERE dr.collective_id = $2 AND dr.recipient_kind = 'partner' AND dr.recipient_id = $3
		  AND dr.enabled = true AND dr.integration_id IS NOT NULL
		ON CONFLICT (notification_id, route_id) DO NOTHING`,
		notifID, collectiveID, partnerID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
