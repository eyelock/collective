package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/skillversions"
)

// reservedCollectiveSlug is the slug of a collective's own workspace (ADR-0134).
// It cannot collide with a partner workspace: partner workspaces are slugged by
// username (00001_baseline.sql), and both the registry's validSlug ([a-z0-9-]
// only) and the username pattern ([a-z0-9_-]) are guarded against this exact
// value — the leading/trailing underscores keep it un-creatable via the normal
// workspace-create path, and ProvisionPartner / AcceptInvitation reject it
// outright as a username.
const reservedCollectiveSlug = "__collective__"

// ProvisionCollectiveWorkspace creates the collective's own workspace (ADR-0134)
// where collective-owned fixtures (agents + the skills they compose) live.
// Idempotent: ON CONFLICT (collective_id, slug) DO NOTHING, then a SELECT, so a
// re-run returns the existing workspace id unchanged. No workspace.owner grant —
// the collective workspace is RBAC-gated by agent:manage_collective at collective
// scope, not by a per-partner owner grant. The workspace_key is created lazily
// the first time a skill is encrypted into it.
func (s *store) ProvisionCollectiveWorkspace(ctx context.Context, collectiveID string) (string, error) {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO workspaces (collective_id, slug, display_name, owner_scope)
		VALUES ($1, $2, 'Collective Workspace', 'collective')
		ON CONFLICT (collective_id, slug) DO NOTHING
	`, collectiveID, reservedCollectiveSlug); err != nil {
		return "", fmt.Errorf("insert collective workspace: %w", err)
	}
	var wsID string
	if err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM workspaces
		WHERE collective_id = $1 AND slug = $2
	`, collectiveID, reservedCollectiveSlug).Scan(&wsID); err != nil {
		return "", fmt.Errorf("read collective workspace: %w", err)
	}
	return wsID, nil
}

// CopyCollectiveSkills copies the skills in c0's collective workspace into the
// new collective's collective workspace (ADR-0134), re-keyed: each skill body is
// decrypted under c0's collective workspace key and re-encrypted under the new
// collective workspace key, and the skill / plugin-membership / agent_skills
// structure is recreated so the seeded collective agents carry the same skills
// c0's do.
//
// Skills are workspace-scoped (20260527200000_skill_workspace_scope): a skill row
// belongs to a workspace (unique by (workspace_id, name)); plugin membership is
// the plugin_skills junction; enablement on an agent is agent_skills. All three
// are reproduced in the destination.
//
// Re-keying needs COLLECTIVE_ROOT_KEY (the same key the registry wraps workspace
// keys with). When it is absent — common in dev/test runs that never set it —
// the copy is SKIPPED with a returned (0, true, nil): the collective is still
// whole (agents seeded), it just has no inherited skills yet. The caller reports
// the skip so it is never silent.
//
// Idempotent: ON CONFLICT on (workspace_id, name) for skills, (workspace_id,
// name) for plugins, and the junction/link PKs; a re-run re-keys the body but
// never duplicates. Seeding c0 into itself is a no-op (source == destination).
func (s *store) CopyCollectiveSkills(ctx context.Context, collectiveID, destWsID string) (copied int, skipped bool, err error) {
	rootKey, ok := loadRootKey()
	if !ok {
		return 0, true, nil
	}

	// Resolve c0's collective workspace — the source.
	var srcWsID string
	if err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM workspaces
		WHERE collective_id = $1 AND slug = $2 AND owner_scope = 'collective'
	`, defaultCollectiveID, reservedCollectiveSlug).Scan(&srcWsID); err != nil {
		if err == pgx.ErrNoRows {
			// c0 has no collective workspace yet (e.g. seeding c0 itself before its
			// own workspace exists) — nothing to copy.
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("resolve c0 collective workspace: %w", err)
	}
	if srcWsID == destWsID {
		return 0, false, nil // c0 into itself
	}

	srcKey, err := s.getOrCreateWorkspaceKey(ctx, srcWsID, rootKey)
	if err != nil {
		return 0, false, fmt.Errorf("load source workspace key: %w", err)
	}
	destKey, err := s.getOrCreateWorkspaceKey(ctx, destWsID, rootKey)
	if err != nil {
		return 0, false, fmt.Errorf("create dest workspace key: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Read the source skills whole before issuing copies — one active query per tx.
	type srcSkill struct {
		ID          string
		Name        string
		Frontmatter []byte
		BodyCipher  []byte
		BodyIV      []byte
	}
	skRows, err := tx.Query(ctx, `
		-- The live version: the copy goes live at once, so a draft must not travel.
		SELECT s.id::text, v.name, v.frontmatter, v.body_encrypted, v.body_iv
		FROM skills s JOIN skill_versions v ON v.id = s.live_version_id
		WHERE s.workspace_id = $1 ORDER BY v.name
	`, srcWsID)
	if err != nil {
		return 0, false, fmt.Errorf("list source skills: %w", err)
	}
	var sources []srcSkill
	for skRows.Next() {
		var sk srcSkill
		if err := skRows.Scan(&sk.ID, &sk.Name, &sk.Frontmatter, &sk.BodyCipher, &sk.BodyIV); err != nil {
			skRows.Close()
			return 0, false, fmt.Errorf("scan source skill: %w", err)
		}
		sources = append(sources, sk)
	}
	skRows.Close()
	if err := skRows.Err(); err != nil {
		return 0, false, err
	}

	// For each source skill, gather its plugin names + the collective-agent names
	// that enable it — the membership/links to reproduce.
	type skillRels struct {
		PluginNames []string
		AgentNames  []string
	}
	rels := make(map[string]skillRels, len(sources))
	for _, sk := range sources {
		pn, err := scanStrings(ctx, tx, `
			SELECT pl.name FROM plugin_skills ps
			JOIN plugins pl ON pl.id = ps.plugin_id
			WHERE ps.skill_id = $1`, sk.ID)
		if err != nil {
			return 0, false, fmt.Errorf("list skill plugins: %w", err)
		}
		an, err := scanStrings(ctx, tx, `
			SELECT a.name FROM agent_skills asl
			JOIN agents a ON a.id = asl.agent_id
			WHERE asl.skill_id = $1 AND asl.enabled
			  AND a.workspace_id = $2 AND a.owner_scope = 'collective'`, sk.ID, srcWsID)
		if err != nil {
			return 0, false, fmt.Errorf("list skill agents: %w", err)
		}
		rels[sk.ID] = skillRels{PluginNames: pn, AgentNames: an}
	}

	for _, sk := range sources {
		plaintext, err := aesGCMDecrypt(srcKey, sk.BodyIV, sk.BodyCipher)
		if err != nil {
			return 0, false, fmt.Errorf("decrypt skill %s: %w", sk.Name, err)
		}
		ct, iv, err := aesGCMEncrypt(destKey, plaintext)
		if err != nil {
			return 0, false, fmt.Errorf("re-encrypt skill %s: %w", sk.Name, err)
		}
		var destSkillID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, live_version_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (workspace_id, name) DO UPDATE
			  SET body_encrypted = EXCLUDED.body_encrypted,
			      body_iv        = EXCLUDED.body_iv,
			      frontmatter    = EXCLUDED.frontmatter
			RETURNING id::text
		`, destWsID, collectiveID, sk.Name, sk.Frontmatter, ct, iv, skillversions.NewID()).Scan(&destSkillID); err != nil {
			return 0, false, fmt.Errorf("copy skill %s: %w", sk.Name, err)
		}
		if _, err := skillversions.SnapshotLive(ctx, tx, workspaceKey(destKey), destSkillID, "", "seed"); err != nil {
			return 0, false, fmt.Errorf("copy skill %s: version: %w", sk.Name, err)
		}
		copied++

		// Reproduce plugin membership: ensure a same-named plugin exists in the
		// dest workspace, then link it to the copied skill.
		for _, pn := range rels[sk.ID].PluginNames {
			var destPluginID string
			if err := tx.QueryRow(ctx, `
				INSERT INTO plugins (collective_id, workspace_id, name)
				VALUES ($1, $2, $3)
				ON CONFLICT (workspace_id, name) DO UPDATE SET name = EXCLUDED.name
				RETURNING id::text
			`, collectiveID, destWsID, pn).Scan(&destPluginID); err != nil {
				return 0, false, fmt.Errorf("copy plugin %s: %w", pn, err)
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO plugin_skills (collective_id, plugin_id, skill_id) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING
			`, collectiveID, destPluginID, destSkillID); err != nil {
				return 0, false, fmt.Errorf("link plugin %s to skill %s: %w", pn, sk.Name, err)
			}
		}

		// Recreate agent_skills links: for each c0 collective agent that enabled
		// this skill, enable the matching-named collective agent in the new
		// collective. Match by name (the collective-scope contract, ADR-0094).
		for _, an := range rels[sk.ID].AgentNames {
			if _, err := tx.Exec(ctx, `
				INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled)
				SELECT a.collective_id, a.id, $1, true
				FROM agents a
				WHERE a.collective_id = $2 AND a.owner_scope = 'collective' AND a.name = $3
				ON CONFLICT (agent_id, skill_id) DO NOTHING
			`, destSkillID, collectiveID, an); err != nil {
				return 0, false, fmt.Errorf("link skill %s to agent %s: %w", sk.Name, an, err)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, false, err
	}
	return copied, false, nil
}

// scanStrings runs a single-column query within the tx and returns the column
// values — the small helper the skill-copy uses for plugin/agent name lists.
func scanStrings(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// getOrCreateWorkspaceKey mirrors services/registry's pgxKeyStore: it reads the
// wrapped workspace key (iv||ciphertext) and unwraps it with the root key, or
// generates + wraps + persists one on first use. The provisioning tool re-uses
// the exact envelope shape so keys it creates are interchangeable with the
// registry's.
func (s *store) getOrCreateWorkspaceKey(ctx context.Context, workspaceID string, rootKey []byte) ([]byte, error) {
	var combined []byte
	err := s.pool.QueryRow(ctx,
		`SELECT key_ciphertext FROM workspace_keys WHERE workspace_id = $1`, workspaceID,
	).Scan(&combined)
	if err == nil {
		if len(combined) < 13 {
			return nil, fmt.Errorf("stored workspace key too short (%d bytes)", len(combined))
		}
		return aesGCMDecrypt(rootKey, combined[:12], combined[12:])
	}
	if err != pgx.ErrNoRows {
		return nil, err
	}

	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		return nil, fmt.Errorf("generate workspace key: %w", err)
	}
	ct, iv, err := aesGCMEncrypt(rootKey, rawKey)
	if err != nil {
		return nil, fmt.Errorf("wrap workspace key: %w", err)
	}
	wrapped := make([]byte, len(iv)+len(ct))
	copy(wrapped, iv)
	copy(wrapped[len(iv):], ct)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO workspace_keys (workspace_id, key_ciphertext, algorithm)
		VALUES ($1, $2, 'AES-256-GCM')
		ON CONFLICT (workspace_id) DO NOTHING
	`, workspaceID, wrapped); err != nil {
		return nil, fmt.Errorf("persist workspace key: %w", err)
	}
	return rawKey, nil
}

// loadRootKey reads COLLECTIVE_ROOT_KEY (hex-encoded 32 bytes). Returns ok=false
// when unset/malformed so the caller can skip the skill copy cleanly rather than
// abort the whole provision.
func loadRootKey() ([]byte, bool) {
	raw := os.Getenv("COLLECTIVE_ROOT_KEY")
	if raw == "" {
		return nil, false
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != 32 {
		return nil, false
	}
	return key, true
}

// aesGCMEncrypt / aesGCMDecrypt are the same AES-256-GCM scheme libs/skills uses
// (12-byte random nonce, nonce returned separately). Re-implemented here so the
// provision-partner module stays free of a libs/skills dependency while staying
// byte-compatible with the registry.
func aesGCMEncrypt(key, plaintext []byte) (ciphertext, iv []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return gcm.Seal(nil, nonce, plaintext, nil), nonce, nil
}

func aesGCMDecrypt(key, iv, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, iv, ciphertext, nil)
}
