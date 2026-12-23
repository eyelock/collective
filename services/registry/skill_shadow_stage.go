// Shadow candidate staging — registry's half of S8b slice 3 (ADR-0181).
// Registry owns the fetch/validate/encrypt path (same as a fresh import,
// ADR-0152 §1/§2) and writes the result into skill_external_imports'
// candidate_* columns; gateway's dispatch job (services/gateway/
// skill_shadow_scan.go) picks up what's staged and runs the shield scan —
// registry never enqueues a River job itself.
package main

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

// candidateStager fetches a newly-drifted commit's full content and stages
// it (or, on a static-conformance failure, short-circuits straight to a
// resolved/flagged shadow verdict — no shield scan needed for content that
// can't even parse).
type candidateStager interface {
	StageCandidate(ctx context.Context, row driftDueRow, candidateCommit string) error
}

// registryCandidateStager is the production candidateStager.
type registryCandidateStager struct {
	store    shadowStageStore
	keyStore skills.KeyStore
}

// shadowStageStore is the staging store seam (ADR-0036: SQL covered by E2E).
type shadowStageStore interface {
	// StageCandidateContent writes a validated candidate's encrypted content
	// and flips candidate_state to 'staged', ready for gateway's dispatch.
	// candidateEvals (ADR-0181 §Slice 4) is nil when the source repo shipped
	// no usable evals/evals.json.
	StageCandidateContent(ctx context.Context, skillID string, frontmatter []byte, bodyCT, bodyIV []byte, candidateEvals json.RawMessage) error
	// StageStaticFailure records a static-conformance failure as a resolved,
	// flagged shadow verdict directly — no shield scan is meaningful for
	// content that doesn't even pass the same gate a fresh import would clear
	// (ADR-0152 §2's bar applies here too).
	StageStaticFailure(ctx context.Context, skillID, collectiveID, candidateCommit, findingSummary string) error
}

func (s registryCandidateStager) StageCandidate(ctx context.Context, row driftDueRow, candidateCommit string) error {
	fetched, err := fetchExternalSkill(ctx, row.SourceURL, candidateCommit, row.SkillPath)
	if err != nil {
		return err
	}

	name, res, _ := validateSkill(fetched.Name, fetched.Frontmatter, fetched.Body)
	if !res.OK() {
		return s.store.StageStaticFailure(ctx, row.SkillID, row.CollectiveID, candidateCommit, res.Summary())
	}
	_ = name // the candidate's corrected name is applied at promotion time, not staging

	wsUUID, err := uuid.Parse(row.WorkspaceID)
	if err != nil {
		return err
	}
	ct, iv, err := skills.Encrypt(ctx, wsUUID, fetched.Body, s.keyStore)
	if err != nil {
		return err
	}
	// Foreign eval-suite interop (ADR-0181 §Slice 4) — nil when the source
	// repo shipped no evals/evals.json, or one not in any recognized shape.
	evalsOutcome := resolveForeignEvals(fetched.EvalsJSON)
	return s.store.StageCandidateContent(ctx, row.SkillID, fetched.Frontmatter, ct, iv, evalsOutcome.ValidJSON)
}
