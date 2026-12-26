// Internal collective marketplace (ADR-0133 §4, Skills IDE S8, #349). A
// Partner opts a skill into the marketplace (listed_at), another Partner
// browses and requests an install, the owner approves or declines (the
// ADR-0109 nomination shape, at skill grain), and an approved request is
// fulfilled by COPYING the skill body into the requester's own workspace —
// never a live reference, never an ownership transfer.
package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

// marketplaceSkillView is one browsable row — enough for the browse list and
// the plain-English permission card. Body is the decrypted plaintext,
// fetched best-effort per row (never returned to the caller) so
// permissionCard() can scan it for the capability signals allowed-tools
// alone can't carry (ADR-0147:88-90, #421).
type marketplaceSkillView struct {
	ID            string `json:"skill_id"`
	Name          string `json:"name"`
	Frontmatter   []byte `json:"-"`
	Body          string `json:"-"`
	OwnerUsername string `json:"owner_username"`
	WorkspaceSlug string `json:"workspace_slug"`
	Grade         string `json:"grade"`
	ShieldStatus  string `json:"shield_status"` // '' | queued | running | clean | flagged | inconclusive
	ListedAt      string `json:"listed_at"`
	// Import is set only for a listed skill that is itself an external import
	// (ADR-0152) that has been promoted to 'active' — nil for a native skill.
	Import *importProvenance `json:"-"`
}

// installRequestView is the shape shown to both the requester (their own
// requests) and the owner (their skill's incoming requests).
type installRequestView struct {
	ID               string  `json:"request_id"`
	SourceSkillID    string  `json:"source_skill_id"`
	SourceSkillName  string  `json:"source_skill_name"`
	RequesterID      string  `json:"requester_id"`
	RequesterName    string  `json:"requester_username"`
	DestPluginID     string  `json:"dest_plugin_id"`
	Status           string  `json:"status"`
	InstalledSkillID *string `json:"installed_skill_id,omitempty"`
	CreatedAt        string  `json:"created_at"`
	DecidedAt        string  `json:"decided_at,omitempty"`
}

// installRequestRow is the internal shape used to drive the approve/decline
// transition and the copy step.
type installRequestRow struct {
	ID              string
	CollectiveID    string
	SourceSkillID   string
	RequesterID     string
	DestPluginID    string
	Status          string
	SourceWorkspace string
	DestWorkspace   string
}

var (
	errInstallRequestNotPending = errors.New("install request is not pending")
	errAlreadyPending           = errors.New("an install request for this skill into that plugin is already pending")
)

type skillMarketplaceStore interface {
	// SetSkillListed opts a skill into (listed=true) or out of (listed=false)
	// the marketplace. Idempotent.
	SetSkillListed(ctx context.Context, skillID string, listed bool) error

	// ListMarketplaceSkills returns every listed skill in the collective except
	// those already owned by excludeWorkspaceID (a Partner never sees their own
	// skills in their own browse list), most recently listed first, bounded by
	// limit/offset (ADR-0139).
	ListMarketplaceSkills(ctx context.Context, collectiveID, excludeWorkspaceID string, limit, offset int) ([]marketplaceSkillView, error)

	// CreateInstallRequest records a pending request. Returns
	// errAlreadyPending on the partial-unique collision (uniq_skill_install_requests_pending).
	CreateInstallRequest(ctx context.Context, collectiveID, sourceSkillID, requesterID, destPluginID string) (string, error)

	// GetInstallRequest loads a request plus the source/dest workspace ids the
	// approve step needs for the cross-workspace re-encrypt.
	GetInstallRequest(ctx context.Context, collectiveID, id string) (installRequestRow, error)

	// ListInstallRequestsForSkill is the owner's incoming-request queue for one
	// of their skills ("" status = all), newest first, bounded by
	// limit/offset (ADR-0139).
	ListInstallRequestsForSkill(ctx context.Context, collectiveID, skillID, status string, limit, offset int) ([]installRequestView, error)

	// ListInstallRequestsForRequester is a Partner's own outgoing requests.
	ListInstallRequestsForRequester(ctx context.Context, collectiveID, requesterID, status string, limit, offset int) ([]installRequestView, error)

	// DecideInstallRequest flips pending -> approved|declined. Returns
	// errInstallRequestNotPending if the request has already been resolved.
	DecideInstallRequest(ctx context.Context, collectiveID, id, decidedBy, newStatus string) error

	// MarkInstalled records the copy's new skill id and flips status to
	// 'installed' — the terminal success state, distinct from 'approved' so a
	// request that was approved but failed the copy step stays visibly unfinished.
	MarkInstalled(ctx context.Context, collectiveID, requestID, installedSkillID string) error

	// MarkFailed flips an approved-but-uncopied request to 'failed' (e.g. the
	// re-encrypt or insert errored) so it doesn't sit silently as "approved".
	MarkFailed(ctx context.Context, collectiveID, requestID string) error
}

type pgxSkillMarketplaceStore struct {
	pool     *pgxpool.Pool
	keyStore skills.KeyStore
}

func (s pgxSkillMarketplaceStore) SetSkillListed(ctx context.Context, skillID string, listed bool) error {
	if listed {
		_, err := s.pool.Exec(ctx, `UPDATE skills SET listed_at = now() WHERE id = $1 AND listed_at IS NULL`, skillID)
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE skills SET listed_at = NULL WHERE id = $1`, skillID)
	return err
}

func (s pgxSkillMarketplaceStore) ListMarketplaceSkills(ctx context.Context, collectiveID, excludeWorkspaceID string, limit, offset int) ([]marketplaceSkillView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, v.name, v.frontmatter, v.body_encrypted, v.body_iv, sk.workspace_id::text,
		       p.username, w.slug, sk.listed_at,
		       COALESCE((
		           SELECT status FROM skill_security_scans
		           WHERE skill_id = sk.id AND content_hash = v.content_hash AND NOT is_shadow
		           ORDER BY created_at DESC LIMIT 1
		       ), ''),
		       sei.source_url, sei.resolved_commit, sei.imported_at
		FROM skills sk
		-- The card shows the live version (ADR-0186): an owner's draft is not listed.
		JOIN skill_versions v ON v.id = sk.live_version_id
		JOIN workspaces w ON w.id = sk.workspace_id
		JOIN partners   p ON p.id = (
			SELECT ra.partner_id FROM role_assignments ra
			JOIN roles r ON r.id = ra.role_id
			WHERE ra.scope_type = 'workspace' AND ra.scope_id = w.id
			  AND r.slug = 'workspace.owner'
			LIMIT 1
		)
		LEFT JOIN skill_external_imports sei ON sei.skill_id = sk.id
		WHERE sk.collective_id = $1 AND sk.listed_at IS NOT NULL AND sk.workspace_id <> $2
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.listed_at DESC
		LIMIT $3 OFFSET $4`,
		collectiveID, excludeWorkspaceID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type rawRow struct {
		view          marketplaceSkillView
		workspaceID   string
		bodyEncrypted []byte
		bodyIV        []byte
	}
	raw := []rawRow{}
	for rows.Next() {
		var rr rawRow
		var listedAt time.Time
		var importURL, importCommit *string
		var importedAt *time.Time
		if err := rows.Scan(&rr.view.ID, &rr.view.Name, &rr.view.Frontmatter, &rr.bodyEncrypted, &rr.bodyIV,
			&rr.workspaceID, &rr.view.OwnerUsername, &rr.view.WorkspaceSlug, &listedAt, &rr.view.ShieldStatus,
			&importURL, &importCommit, &importedAt); err != nil {
			return nil, err
		}
		rr.view.ListedAt = listedAt.UTC().Format(time.RFC3339)
		if importURL != nil && importCommit != nil && importedAt != nil {
			rr.view.Import = &importProvenance{
				SourceURL: *importURL, ResolvedCommit: *importCommit,
				ImportedAt: importedAt.UTC().Format(time.RFC3339),
			}
		}
		raw = append(raw, rr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]marketplaceSkillView, len(raw))
	grader := pgxPluginStore{pool: s.pool}
	for i, rr := range raw {
		out[i] = rr.view
		// Grade is derived via the same logic as the editor's chip (SkillGrade) —
		// looked up per-row here since it isn't a plain column. Best-effort: an
		// ungraded row just shows no chip.
		if grade, err := grader.SkillGrade(ctx, out[i].ID); err == nil {
			out[i].Grade = grade
		}
		// Body decrypt is best-effort too — a key-store miss must not fail the
		// whole browse; it just means this row's card falls back to the
		// allowed-tools-only signal, same posture the grade lookup already has.
		if wsID, err := uuid.Parse(rr.workspaceID); err == nil {
			if plaintext, err := skills.Decrypt(ctx, wsID, rr.bodyEncrypted, rr.bodyIV, s.keyStore); err == nil {
				out[i].Body = string(plaintext)
			}
		}
	}
	return out, nil
}

func (s pgxSkillMarketplaceStore) CreateInstallRequest(ctx context.Context, collectiveID, sourceSkillID, requesterID, destPluginID string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO skill_install_requests (collective_id, source_skill_id, requester_id, dest_plugin_id)
		VALUES ($1, $2, $3, $4)
		RETURNING id::text`,
		collectiveID, sourceSkillID, requesterID, destPluginID,
	).Scan(&id)
	if err != nil && strings.Contains(err.Error(), "uniq_skill_install_requests_pending") {
		return "", errAlreadyPending
	}
	return id, err
}

func (s pgxSkillMarketplaceStore) GetInstallRequest(ctx context.Context, collectiveID, id string) (installRequestRow, error) {
	var req installRequestRow
	req.CollectiveID = collectiveID
	err := s.pool.QueryRow(ctx, `
		SELECT sir.id::text, sir.source_skill_id::text, sir.requester_id::text, sir.dest_plugin_id::text, sir.status,
		       src.workspace_id::text, dst.workspace_id::text
		FROM skill_install_requests sir
		JOIN skills  src ON src.id = sir.source_skill_id
		JOIN plugins dst ON dst.id = sir.dest_plugin_id
		WHERE sir.collective_id = $1 AND sir.id = $2`,
		collectiveID, id,
	).Scan(&req.ID, &req.SourceSkillID, &req.RequesterID, &req.DestPluginID, &req.Status,
		&req.SourceWorkspace, &req.DestWorkspace)
	return req, err
}

func (s pgxSkillMarketplaceStore) listInstallRequests(ctx context.Context, collectiveID, whereCol, id, status string, limit, offset int) ([]installRequestView, error) {
	query := `
		SELECT sir.id::text, sir.source_skill_id::text, sk.name, sir.requester_id::text, p.username,
		       sir.dest_plugin_id::text, sir.status, sir.installed_skill_id, sir.created_at, sir.decided_at
		FROM skill_install_requests sir
		JOIN skills   sk ON sk.id = sir.source_skill_id
		JOIN partners p  ON p.id  = sir.requester_id
		WHERE sir.collective_id = $1 AND ` + whereCol + ` = $2 AND ($3 = '' OR sir.status = $3)
		ORDER BY sir.created_at DESC
		LIMIT $4 OFFSET $5`
	rows, err := s.pool.Query(ctx, query, collectiveID, id, status, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []installRequestView{}
	for rows.Next() {
		var v installRequestView
		var created time.Time
		var decided *time.Time
		if err := rows.Scan(&v.ID, &v.SourceSkillID, &v.SourceSkillName, &v.RequesterID, &v.RequesterName,
			&v.DestPluginID, &v.Status, &v.InstalledSkillID, &created, &decided); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		if decided != nil {
			v.DecidedAt = decided.UTC().Format(time.RFC3339)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxSkillMarketplaceStore) ListInstallRequestsForSkill(ctx context.Context, collectiveID, skillID, status string, limit, offset int) ([]installRequestView, error) {
	return s.listInstallRequests(ctx, collectiveID, "sir.source_skill_id", skillID, status, limit, offset)
}

func (s pgxSkillMarketplaceStore) ListInstallRequestsForRequester(ctx context.Context, collectiveID, requesterID, status string, limit, offset int) ([]installRequestView, error) {
	return s.listInstallRequests(ctx, collectiveID, "sir.requester_id", requesterID, status, limit, offset)
}

func (s pgxSkillMarketplaceStore) DecideInstallRequest(ctx context.Context, collectiveID, id, decidedBy, newStatus string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE skill_install_requests
		SET status = $4, decided_by = $3, decided_at = now()
		WHERE collective_id = $1 AND id = $2 AND status = 'pending'`,
		collectiveID, id, decidedBy, newStatus,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errInstallRequestNotPending
	}
	return nil
}

func (s pgxSkillMarketplaceStore) MarkInstalled(ctx context.Context, collectiveID, requestID, installedSkillID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_install_requests SET status = 'installed', installed_skill_id = $3
		WHERE collective_id = $1 AND id = $2`,
		collectiveID, requestID, installedSkillID,
	)
	return err
}

func (s pgxSkillMarketplaceStore) MarkFailed(ctx context.Context, collectiveID, requestID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_install_requests SET status = 'failed' WHERE collective_id = $1 AND id = $2`,
		collectiveID, requestID,
	)
	return err
}
