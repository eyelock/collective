// In-transaction ACL snapshot + audit helpers (ADR-0019). Shared by the
// project-share grant/revoke paths and the associate-removal cascade so a
// scoped grant/revoke is indistinguishable in the audit trail from a manual
// ACL edit (acl_store.ReplaceACLs writes the same shape).
package main

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

// loadACLSnapshot reads the current ACL set for an agent inside a transaction —
// the before-snapshot for an ADR-0019 audit row.
func loadACLSnapshot(ctx context.Context, tx pgx.Tx, collectiveID, agentID string) ([]aclRow, error) {
	rows, err := tx.Query(ctx,
		`SELECT subject, level FROM agent_acls WHERE collective_id=$1 AND agent_id=$2 ORDER BY subject`,
		collectiveID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aclRow{}
	for rows.Next() {
		var v aclRow
		if err := rows.Scan(&v.Subject, &v.Level); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// writeACLAudit captures the after-snapshot, writes acl_changes, and emits
// acl.changed — the same audited shape as acl_store.ReplaceACLs.
func writeACLAudit(ctx context.Context, tx pgx.Tx, collectiveID, agentID, changedBy string, before []aclRow, reason string) error {
	after, err := loadACLSnapshot(ctx, tx, collectiveID, agentID)
	if err != nil {
		return err
	}
	beforeJSON, _ := json.Marshal(before)
	afterJSON, _ := json.Marshal(after)
	if _, err := tx.Exec(ctx, `
		INSERT INTO acl_changes (collective_id, agent_id, changed_by, before_snapshot, after_snapshot, reason)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, collectiveID, agentID, changedBy, beforeJSON, afterJSON, reason); err != nil {
		return err
	}
	return emitOutbox(ctx, tx, collectiveID, "acl.changed", map[string]any{
		"collective_id": collectiveID, "agent_id": agentID, "changed_by": changedBy,
		"reason": reason, "acls": after,
	})
}
