// The revision of a skill's working copy. A save that names the revision it
// read is refused when another save came first (ADR-0198).
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

var errSkillRevisionStale = errors.New("skill changed since that revision")

const skillStaleReason = "This skill was saved by someone else since you read it. Nothing was saved. Read the draft again and redo your change."

// skillRevision changes with every save that changes the working copy.
func skillRevision(sk skillRow) string {
	b, _ := json.Marshal([]any{sk.Name, sk.Frontmatter, sk.BodyEncrypted, sk.BodyIV, sk.RuntimeMode})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// UpdateSkillAtRevision saves the working copy only while it is still at
// revision. The row is locked between the check and the write.
func (s pgxPluginStore) UpdateSkillAtRevision(ctx context.Context, skillID, revision, name string, frontmatter json.RawMessage, bodyEncrypted, bodyIV []byte, runtimeMode string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var sk skillRow
	if err := tx.QueryRow(ctx, `
		SELECT name, coalesce(frontmatter, '{}'), body_encrypted, body_iv, runtime_mode
		FROM skills WHERE id = $1 FOR UPDATE`,
		skillID,
	).Scan(&sk.Name, &sk.Frontmatter, &sk.BodyEncrypted, &sk.BodyIV, &sk.RuntimeMode); err != nil {
		return err
	}
	if skillRevision(sk) != revision {
		return errSkillRevisionStale
	}
	if err := updateWorkingCopy(ctx, tx, skillID, name, frontmatter, bodyEncrypted, bodyIV, runtimeMode); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
