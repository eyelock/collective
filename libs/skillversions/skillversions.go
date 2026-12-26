// Package skillversions is the only writer of skill_versions (ADR-0186).
//
// A skill is an identity with append-only versions. The skills row holds the
// editor's mutable working copy; a version is a frozen copy of it.
// skills.live_version_id names the version agents run, and draft_version_id the
// latest frozen copy of the working copy that is not live. Rows here are
// inserted, never updated: there is deliberately no function that changes a
// version, and a test fails if any code in the repository issues an UPDATE
// against this table.
package skillversions

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/skills"
)

var (
	// ErrSkillNotFound is returned when the skill row does not exist.
	ErrSkillNotFound = errors.New("skillversions: skill not found")
	// ErrVersionNotFound is returned when a version id does not belong to the skill.
	ErrVersionNotFound = errors.New("skillversions: version not found")
)

// TxKeyStore is a skills.KeyStore that can also read on a transaction the caller
// already holds. A store backed by the same pool as the caller must be one:
// Freeze needs the workspace key while it holds its transaction, and taking a
// second connection for it deadlocks the pool once every connection is held by
// a Freeze.
type TxKeyStore interface {
	skills.KeyStore
	OnTx(tx pgx.Tx) skills.KeyStore
}

// NewID returns an id for a new skill's first version. A skill is inserted with
// live_version_id already set to it (the foreign key is deferred), and
// SnapshotLive in the same transaction creates the version under that id.
func NewID() string { return uuid.NewString() }

// Freeze snapshots the skill's working copy into an immutable version without
// moving live, inside tx, and returns the id of the version holding that
// content. Every act that produces evidence calls it first, so the evidence
// names content that can never change (ADR-0186 §2).
//
// Nothing is written when a version already holds the working copy: it returns
// live if the working copy matches live (clearing any draft, since the edits
// were undone), else the draft if it matches, else the latest earlier version
// with the same content (re-adopted as the draft). Otherwise it appends a new
// version, parented on the draft or live, and points draft_version_id at it.
// actorID is the partner responsible, or "" for a system write.
func Freeze(ctx context.Context, tx pgx.Tx, keys skills.KeyStore, skillID, actorID string) (string, error) {
	var (
		workspaceID, collectiveID, name, liveID string
		draftID                                 *string
		frontmatter, evals, bodyCT, bodyIV      []byte
		liveExists                              bool
		liveHash, liveName                      string
	)
	err := tx.QueryRow(ctx, `
		SELECT s.workspace_id::text, s.collective_id::text, s.name,
		       COALESCE(s.frontmatter, '{}'), s.body_encrypted, s.body_iv, s.evals_json,
		       s.live_version_id::text, s.draft_version_id::text,
		       v.id IS NOT NULL, COALESCE(v.content_hash, ''), COALESCE(v.name, '')
		FROM skills s
		LEFT JOIN skill_versions v ON v.id = s.live_version_id
		WHERE s.id = $1
		FOR UPDATE OF s`,
		skillID,
	).Scan(&workspaceID, &collectiveID, &name, &frontmatter, &bodyCT, &bodyIV, &evals,
		&liveID, &draftID, &liveExists, &liveHash, &liveName)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrSkillNotFound
	}
	if err != nil {
		return "", fmt.Errorf("skillversions: read working copy: %w", err)
	}

	if txKeys, ok := keys.(TxKeyStore); ok {
		keys = txKeys.OnTx(tx)
	}
	wsID, err := uuid.Parse(workspaceID)
	if err != nil {
		return "", fmt.Errorf("skillversions: workspace id: %w", err)
	}
	body, err := skills.Decrypt(ctx, wsID, bodyCT, bodyIV, keys)
	if err != nil {
		return "", fmt.Errorf("skillversions: decrypt working copy: %w", err)
	}
	hash, err := skills.ContentHash(body, frontmatter, evals)
	if err != nil {
		return "", err
	}

	var actor any
	if actorID != "" {
		actor = actorID
	}

	if !liveExists {
		// A new skill: its row already names this version's id.
		_, err = tx.Exec(ctx, `
			INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, frontmatter,
			                            body_encrypted, body_iv, evals_json, content_hash, created_by)
			VALUES ($1, $2, $3, 1, $4, $5, $6, $7, $8, $9, $10)`,
			liveID, skillID, collectiveID, name, frontmatter, bodyCT, bodyIV, evals, hash, actor)
		if err != nil {
			return "", fmt.Errorf("skillversions: insert first version: %w", err)
		}
		return liveID, nil
	}

	if liveHash == hash && liveName == name {
		if draftID != nil {
			if err := setDraft(ctx, tx, skillID, nil); err != nil {
				return "", err
			}
		}
		return liveID, nil
	}

	// The draft, or failing that the latest earlier version, may already hold
	// this content (a rollback leaves the working copy on the old live).
	var existing string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM skill_versions
		WHERE skill_id = $1 AND content_hash = $2 AND name = $3
		ORDER BY (id::text = $4) DESC, seq DESC LIMIT 1`,
		skillID, hash, name, deref(draftID),
	).Scan(&existing)
	switch {
	case err == nil:
		if draftID == nil || *draftID != existing {
			if err := setDraft(ctx, tx, skillID, &existing); err != nil {
				return "", err
			}
		}
		return existing, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return "", fmt.Errorf("skillversions: find matching version: %w", err)
	}

	parent := liveID
	if draftID != nil {
		parent = *draftID
	}
	var newID string
	err = tx.QueryRow(ctx, `
		INSERT INTO skill_versions (skill_id, collective_id, seq, parent_version_id, name, frontmatter,
		                            body_encrypted, body_iv, evals_json, content_hash, created_by)
		SELECT $1, $2, COALESCE(MAX(seq), 0) + 1, $3, $4, $5, $6, $7, $8, $9, $10
		FROM skill_versions WHERE skill_id = $1
		RETURNING id::text`,
		skillID, collectiveID, parent, name, frontmatter, bodyCT, bodyIV, evals, hash, actor,
	).Scan(&newID)
	if err != nil {
		return "", fmt.Errorf("skillversions: insert version: %w", err)
	}
	if err := setDraft(ctx, tx, skillID, &newID); err != nil {
		return "", err
	}
	return newID, nil
}

// MakeLive points the skill's live version at versionID, inside tx, and records
// the switch in skill_version_transitions (the ADR-0074 shape: at, from → to,
// actor, reason). Rollback is the same call with an earlier version (ADR-0186
// §4). It returns the previous live id and whether anything changed; pointing
// live at the version already live is a no-op and logs nothing. actorID "" is
// recorded as a system switch.
func MakeLive(ctx context.Context, tx pgx.Tx, skillID, versionID, actorID, reason string) (string, bool, error) {
	var liveID, collectiveID string
	err := tx.QueryRow(ctx,
		`SELECT live_version_id::text, collective_id::text FROM skills WHERE id = $1 FOR UPDATE`,
		skillID,
	).Scan(&liveID, &collectiveID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrSkillNotFound
	}
	if err != nil {
		return "", false, fmt.Errorf("skillversions: read live: %w", err)
	}
	if liveID == versionID {
		return liveID, false, nil
	}
	var ok bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM skill_versions WHERE id::text = $2 AND skill_id = $1)`,
		skillID, versionID,
	).Scan(&ok); err != nil {
		return "", false, fmt.Errorf("skillversions: check version: %w", err)
	}
	if !ok {
		return "", false, ErrVersionNotFound
	}
	if _, err := tx.Exec(ctx, `
		UPDATE skills SET live_version_id = $2,
		       draft_version_id = CASE WHEN draft_version_id = $2 THEN NULL ELSE draft_version_id END
		WHERE id = $1`,
		skillID, versionID,
	); err != nil {
		return "", false, fmt.Errorf("skillversions: move live: %w", err)
	}
	actorKind, actor := "system", any(nil)
	if actorID != "" {
		actorKind, actor = "partner", actorID
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO skill_version_transitions
		  (skill_id, collective_id, from_version_id, to_version_id, actor_kind, actor_id, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		skillID, collectiveID, liveID, versionID, actorKind, actor, reason,
	); err != nil {
		return "", false, fmt.Errorf("skillversions: log switch: %w", err)
	}
	return liveID, true, nil
}

// SnapshotLive freezes the working copy and makes it live in one step, inside
// tx, returning the live version's id. Only creation and system writes whose
// content is not a draft use it — a new skill, a seed, an upstream update taken
// through import. Edits by a partner stay in the working copy until they make
// them live.
func SnapshotLive(ctx context.Context, tx pgx.Tx, keys skills.KeyStore, skillID, actorID, reason string) (string, error) {
	id, err := Freeze(ctx, tx, keys, skillID, actorID)
	if err != nil {
		return "", err
	}
	if _, _, err := MakeLive(ctx, tx, skillID, id, actorID, reason); err != nil {
		return "", err
	}
	return id, nil
}

func setDraft(ctx context.Context, tx pgx.Tx, skillID string, draftID *string) error {
	if _, err := tx.Exec(ctx, `UPDATE skills SET draft_version_id = $2 WHERE id = $1`, skillID, draftID); err != nil {
		return fmt.Errorf("skillversions: set draft: %w", err)
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
