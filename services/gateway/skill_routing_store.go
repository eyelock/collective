package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxSkillRoutingStore is the Postgres-backed skillRoutingStore (ADR-0036
// seam: SQL moved verbatim, E2E-covered, excluded from unit diff-coverage —
// the derivation logic it feeds, deriveRoutingTargets/agentRoutingTarget, is
// unit-tested with a fake).
type pgxSkillRoutingStore struct{ pool *pgxpool.Pool }

// routingCandidateRowsSQL joins every silver/gold skill_evals attempt for the
// given skills to its case count (skill_eval_cases) and the model
// catalogue's CURRENT enabled/retired state. Deliberately unfiltered on
// status/hash/case-count/model-state — deriveRoutingTargets gates on all of
// that in pure Go.
const routingCandidateRowsSQL = `
	SELECT se.skill_id::text, se.id::text, se.status, se.vendor, se.model, se.content_hash,
	       COALESCE((SELECT count(*) FROM skill_eval_cases sec WHERE sec.eval_id = se.id AND NOT sec.skipped), 0),
	       COALESCE(m.enabled, false), (m.retired_at IS NOT NULL)
	FROM skill_evals se
	LEFT JOIN llm_models m ON m.vendor = se.vendor AND m.model = se.model
	WHERE se.skill_id = ANY($1::uuid[])
	  AND se.collective_id = $2
	  AND se.kind IN ('silver', 'gold')
`

func (s pgxSkillRoutingStore) RoutingCandidateRows(ctx context.Context, skillIDs []string, collectiveID string) ([]skillEvalCandidateRow, error) {
	if len(skillIDs) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, routingCandidateRowsSQL, skillIDs, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []skillEvalCandidateRow
	for rows.Next() {
		var r skillEvalCandidateRow
		if err := rows.Scan(&r.SkillID, &r.EvalID, &r.Status, &r.Vendor, &r.Model, &r.ContentHash,
			&r.CaseCount, &r.ModelEnabled, &r.ModelRetired); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Blended $/MTok rate is a second round trip keyed on the exact
	// (vendor, model) pairs seen, reusing the same latest-effective-row rule
	// llm_dispatch_store.go / logger's insertLLMUsageSQL already price by
	// (ADR-0117 §3) — kept in its own query rather than a LATERAL join above
	// so the primary candidate query stays a single straightforward join.
	rates, err := s.priceRates(ctx, out)
	if err != nil {
		return nil, err
	}
	for i := range out {
		rate := rates[out[i].Vendor+"/"+out[i].Model]
		out[i].InputPerMTok = rate.input
		out[i].OutputPerMTok = rate.output
	}
	return out, nil
}

type blendedRate struct{ input, output float64 }

func (s pgxSkillRoutingStore) priceRates(ctx context.Context, rows []skillEvalCandidateRow) (map[string]blendedRate, error) {
	out := map[string]blendedRate{}
	seen := map[string]bool{}
	for _, r := range rows {
		key := r.Vendor + "/" + r.Model
		if seen[key] {
			continue
		}
		seen[key] = true
		var input, output float64
		err := s.pool.QueryRow(ctx, `
			SELECT input_per_mtok::float8, output_per_mtok::float8
			FROM llm_price_book
			WHERE vendor = $1 AND model = $2 AND effective_from <= now()
			ORDER BY effective_from DESC
			LIMIT 1
		`, r.Vendor, r.Model).Scan(&input, &output)
		if errors.Is(err, pgx.ErrNoRows) {
			// No price row → this candidate can never be "cheapest" against a
			// priced one; leave the rate at zero-value (handled by
			// deriveRoutingTargets treating it no differently from any other
			// candidate — an unpriced row is vanishingly rare given
			// llm_models requires a price-book row to be selectable, ADR-0119
			// §2) but never fail the whole derivation over one legitimate
			// no-row miss.
			continue
		}
		if err != nil {
			// A genuine query error (connection, syntax, etc.) must propagate
			// — silently zeroing the rate here would make deriveRoutingTargets
			// treat a DB hiccup as "artificially the cheapest candidate",
			// which is exactly the kind of unproven-model authorization this
			// whole gate exists to prevent.
			return nil, err
		}
		out[key] = blendedRate{input: input, output: output}
	}
	return out, nil
}

func (s pgxSkillRoutingStore) CurrentContentHashes(ctx context.Context, skillIDs []string, collectiveID string) (map[string]string, error) {
	out := map[string]string{}
	if len(skillIDs) == 0 {
		return out, nil
	}
	for _, id := range skillIDs {
		hash, found, err := fetchSkillContentHash(ctx, s.pool, id, collectiveID)
		if err != nil {
			return nil, err
		}
		if found {
			out[id] = hash
		}
	}
	return out, nil
}

func (s pgxSkillRoutingStore) MinCaseCount(ctx context.Context, collectiveID string) (int, error) {
	var minCases int
	err := s.pool.QueryRow(ctx,
		`SELECT min_case_count FROM collective_eval_settings WHERE collective_id = $1`,
		collectiveID,
	).Scan(&minCases)
	if err != nil {
		// No row (collective never configured Silver settings) → the platform
		// default floor of 0 (no minimum) — same "absent = platform defaults"
		// convention as CollectiveEvalSettings.
		return 0, nil
	}
	return minCases, nil
}

func (s pgxSkillRoutingStore) RoutingFidelities(ctx context.Context, skillIDs []string, collectiveID string) (map[string]string, error) {
	out := map[string]string{}
	if len(skillIDs) == 0 {
		return out, nil
	}
	// ADR-0014 tenant isolation: scoped by collective_id.
	rows, err := s.pool.Query(ctx, `SELECT id::text, routing_fidelity FROM skills WHERE id = ANY($1::uuid[]) AND collective_id = $2`, skillIDs, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, fidelity string
		if err := rows.Scan(&id, &fidelity); err != nil {
			return nil, err
		}
		out[id] = fidelity
	}
	return out, rows.Err()
}
