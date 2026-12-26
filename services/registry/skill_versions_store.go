package main

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillversions"
)

// skillVersionStore is the editor's view of a skill's versions (ADR-0186):
// which version is live, whether the working copy has changes that are not,
// the version list, the switch log, and the switch itself.
type skillVersionStore interface {
	// SkillVersionState compares the working copy against live and the draft.
	SkillVersionState(ctx context.Context, skillID string) (skillVersionState, error)
	// DraftLifecycle is the grade + shield the working copy's content has
	// earned so far — only evidence for exactly this content counts.
	DraftLifecycle(ctx context.Context, skillID, collectiveID, workingHash string) (SkillLifecycle, error)
	// ListSkillVersions returns versions newest first.
	ListSkillVersions(ctx context.Context, skillID string, limit, offset int) ([]skillVersionRow, error)
	// ListSkillLiveHistory returns the switch log newest first.
	ListSkillLiveHistory(ctx context.Context, skillID string, limit, offset int) ([]skillTransitionRow, error)
	// MakeSkillLive points live at versionID, or — when versionID is "" —
	// freezes the working copy and makes that live.
	MakeSkillLive(ctx context.Context, skillID, versionID, actorID, reason string) (makeLiveResult, error)
}

type skillVersionState struct {
	CollectiveID  string
	LiveVersionID string
	LiveSeq       int
	// DraftVersionID/DraftSeq name the version frozen from the working copy,
	// when one holds its current content; empty when the edits are untested.
	DraftVersionID string
	DraftSeq       int
	// Unpublished is true when the working copy differs from live.
	Unpublished bool
	WorkingHash string
}

type skillVersionRow struct {
	ID              string    `json:"id"`
	Seq             int       `json:"seq"`
	Name            string    `json:"name"`
	ParentVersionID *string   `json:"parent_version_id"`
	CreatedBy       *string   `json:"created_by"`
	CreatedAt       time.Time `json:"created_at"`
	Note            string    `json:"note"`
	IsLive          bool      `json:"is_live"`
	IsDraft         bool      `json:"is_draft"`
	// Grade is the highest Bronze/Silver rung passed by this version's content.
	Grade string `json:"grade"`
}

type skillTransitionRow struct {
	FromVersionID *string   `json:"from_version_id"`
	FromSeq       *int      `json:"from_seq"`
	ToVersionID   string    `json:"to_version_id"`
	ToSeq         int       `json:"to_seq"`
	ActorKind     string    `json:"actor_kind"`
	ActorID       *string   `json:"actor_id"`
	ActorUsername *string   `json:"actor_username"`
	Reason        string    `json:"reason"`
	OccurredAt    time.Time `json:"occurred_at"`
}

type makeLiveResult struct {
	LiveVersionID     string `json:"live_version_id"`
	LiveSeq           int    `json:"live_seq"`
	PreviousVersionID string `json:"previous_version_id"`
	Changed           bool   `json:"changed"`
}

type pgxSkillVersionStore struct {
	pool     *pgxpool.Pool
	keyStore skills.KeyStore
}

func (s pgxSkillVersionStore) SkillVersionState(ctx context.Context, skillID string) (skillVersionState, error) {
	var (
		st                                 skillVersionState
		workspaceID, name                  string
		frontmatter, evals, bodyCT, bodyIV []byte
		liveHash, liveName                 string
		draftID, draftHash, draftName      *string
		draftSeq                           *int
	)
	err := s.pool.QueryRow(ctx, `
		SELECT s.collective_id::text, s.workspace_id::text, s.name,
		       COALESCE(s.frontmatter, '{}'), s.body_encrypted, s.body_iv, s.evals_json,
		       lv.id::text, lv.seq, lv.content_hash, lv.name,
		       dv.id::text, dv.seq, dv.content_hash, dv.name
		FROM skills s
		JOIN skill_versions lv ON lv.id = s.live_version_id
		LEFT JOIN skill_versions dv ON dv.id = s.draft_version_id
		WHERE s.id = $1`,
		skillID,
	).Scan(&st.CollectiveID, &workspaceID, &name, &frontmatter, &bodyCT, &bodyIV, &evals,
		&st.LiveVersionID, &st.LiveSeq, &liveHash, &liveName,
		&draftID, &draftSeq, &draftHash, &draftName)
	if err != nil {
		return st, err
	}
	wsID, err := uuid.Parse(workspaceID)
	if err != nil {
		return st, err
	}
	body, err := skills.Decrypt(ctx, wsID, bodyCT, bodyIV, s.keyStore)
	if err != nil {
		return st, err
	}
	if st.WorkingHash, err = skills.ContentHash(body, frontmatter, evals); err != nil {
		return st, err
	}
	st.Unpublished = st.WorkingHash != liveHash || name != liveName
	if st.Unpublished && draftID != nil && *draftHash == st.WorkingHash && *draftName == name {
		st.DraftVersionID, st.DraftSeq = *draftID, *draftSeq
	}
	return st, nil
}

func (s pgxSkillVersionStore) DraftLifecycle(ctx context.Context, skillID, collectiveID, workingHash string) (SkillLifecycle, error) {
	return pgxPluginStore(s).lifecycleFor(ctx, skillID, collectiveID, workingHash, false)
}

func (s pgxSkillVersionStore) ListSkillVersions(ctx context.Context, skillID string, limit, offset int) ([]skillVersionRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT v.id::text, v.seq, v.name, v.parent_version_id::text, v.created_by::text, v.created_at,
		       COALESCE(v.note, ''),
		       v.id = s.live_version_id, v.id IS NOT DISTINCT FROM s.draft_version_id,
		       COALESCE((
		           SELECT e.kind FROM skill_evals e
		           WHERE e.skill_id = v.skill_id AND e.content_hash = v.content_hash
		             AND e.status = 'passed' AND e.kind IN ('silver', 'bronze')
		           ORDER BY CASE e.kind WHEN 'silver' THEN 2 ELSE 1 END DESC
		           LIMIT 1), '')
		FROM skill_versions v
		JOIN skills s ON s.id = v.skill_id
		WHERE v.skill_id = $1
		ORDER BY v.seq DESC
		LIMIT $2 OFFSET $3`,
		skillID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []skillVersionRow{}
	for rows.Next() {
		var v skillVersionRow
		if err := rows.Scan(&v.ID, &v.Seq, &v.Name, &v.ParentVersionID, &v.CreatedBy, &v.CreatedAt,
			&v.Note, &v.IsLive, &v.IsDraft, &v.Grade); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxSkillVersionStore) ListSkillLiveHistory(ctx context.Context, skillID string, limit, offset int) ([]skillTransitionRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.from_version_id::text, fv.seq, t.to_version_id::text, tv.seq,
		       t.actor_kind, t.actor_id::text, p.username, t.reason, t.occurred_at
		FROM skill_version_transitions t
		JOIN skill_versions tv ON tv.id = t.to_version_id
		LEFT JOIN skill_versions fv ON fv.id = t.from_version_id
		LEFT JOIN partners p ON p.id = t.actor_id
		WHERE t.skill_id = $1
		ORDER BY t.occurred_at DESC, t.id
		LIMIT $2 OFFSET $3`,
		skillID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []skillTransitionRow{}
	for rows.Next() {
		var t skillTransitionRow
		if err := rows.Scan(&t.FromVersionID, &t.FromSeq, &t.ToVersionID, &t.ToSeq,
			&t.ActorKind, &t.ActorID, &t.ActorUsername, &t.Reason, &t.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s pgxSkillVersionStore) MakeSkillLive(ctx context.Context, skillID, versionID, actorID, reason string) (makeLiveResult, error) {
	var out makeLiveResult
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if versionID == "" {
		if versionID, err = skillversions.Freeze(ctx, tx, s.keyStore, skillID, actorID); err != nil {
			return out, err
		}
	}
	if out.PreviousVersionID, out.Changed, err = skillversions.MakeLive(ctx, tx, skillID, versionID, actorID, reason); err != nil {
		return out, err
	}
	// An imported skill's content goes live only with a clean shield of its
	// own — ADR-0152 §3's "no clean shield → no install" is absolute for
	// external imports, and a draft taken from upstream (ADR-0186 §7) or a
	// rollback is no exception. The verdict is the newest finished scan of the
	// content, the one the shield shows: a later flagged re-scan overrides an
	// earlier clean one.
	if out.Changed {
		var blocked bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM skill_external_imports WHERE skill_id = $1)
			   AND coalesce((
			     SELECT sc.status FROM skill_security_scans sc
			     JOIN skill_versions v ON v.id::text = $2 AND v.content_hash = sc.content_hash
			     WHERE sc.skill_id = $1 AND NOT sc.is_shadow
			       AND sc.status IN ('clean', 'flagged', 'inconclusive')
			     ORDER BY sc.created_at DESC LIMIT 1), '') <> 'clean'`,
			skillID, versionID,
		).Scan(&blocked); err != nil {
			return out, err
		}
		if blocked {
			return out, errShieldNotClean
		}
		// What is now live has its own clean shield, so an import still in
		// quarantine is released: a scan of a draft never does that itself.
		if _, err := tx.Exec(ctx, `
			UPDATE skills SET import_status = 'active'
			WHERE id = $1 AND import_status = 'scanning'
			  AND EXISTS (SELECT 1 FROM skill_external_imports WHERE skill_id = $1)`,
			skillID,
		); err != nil {
			return out, err
		}
	}
	out.LiveVersionID = versionID
	if err := tx.QueryRow(ctx, `SELECT seq FROM skill_versions WHERE id = $1`, versionID).Scan(&out.LiveSeq); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

// errShieldNotClean refuses to make an imported skill's version live before a
// clean security scan of its content.
var errShieldNotClean = errors.New("an imported skill goes live only after a clean security scan of that version")

// isVersionNotFound reports a missing skill or version, for a 404.
func isVersionNotFound(err error) bool {
	return errors.Is(err, skillversions.ErrVersionNotFound) ||
		errors.Is(err, skillversions.ErrSkillNotFound) ||
		errors.Is(err, pgx.ErrNoRows)
}
