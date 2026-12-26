package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// securityScanResultRow is one persisted skill_security_scan_results row —
// the shape aggregateScan reduces to a parent verdict.
type securityScanResultRow struct {
	Adapter   string
	Status    string
	RiskScore int
	Severity  string
	Findings  json.RawMessage
	Raw       json.RawMessage
}

// securityScanListItem is one row of the scan history.
type securityScanListItem struct {
	ScanID    string `json:"scan_id"`
	Status    string `json:"status"`
	Severity  string `json:"severity"`
	CreatedAt string `json:"created_at"`
}

// securityScanResultDetail is one adapter's result in a polled scan.
type securityScanResultDetail struct {
	Adapter   string          `json:"adapter"`
	Status    string          `json:"status"`
	RiskScore int             `json:"risk_score"`
	Severity  string          `json:"severity"`
	Findings  json.RawMessage `json:"findings"`
}

// securityScanDetail is one polled scan, with every adapter's result.
type securityScanDetail struct {
	ScanID    string                     `json:"scan_id"`
	Status    string                     `json:"status"`
	Severity  string                     `json:"severity"`
	CreatedAt string                     `json:"created_at"`
	Results   []securityScanResultDetail `json:"results"`
}

// securityScanStore is the persistence seam for the scan fan-out/join
// lifecycle (ADR-0036 seam: SQL impl below is E2E-covered, not unit tests).
type securityScanStore interface {
	InsertScan(ctx context.Context, skillID, collectiveID, runBy, contentHash string, adapters []string) (scanID string, err error)
	// InsertShadowScan inserts an is_shadow scan against a staged import
	// candidate (ADR-0181 §Slice 3) — same fan-out shape as InsertScan, but
	// contentHash is the CALLER's hash of the staged candidate content, not
	// fetchSkillContentHash's live-skill read (the shadow scan must hash what
	// it scans, never the currently-installed body).
	InsertShadowScan(ctx context.Context, skillID, collectiveID, candidateCommit, contentHash string, adapters []string) (scanID string, err error)
	UpdateResultRunning(ctx context.Context, scanID, adapter string) error
	CompleteResult(ctx context.Context, scanID, adapter string, result AdapterResult) error
	PendingResultCount(ctx context.Context, scanID string) (int, error)
	FinalizeScan(ctx context.Context, scanID string) error
	ListScans(ctx context.Context, skillID, collectiveID string) ([]securityScanListItem, error)
	GetScan(ctx context.Context, skillID, scanID, collectiveID string) (securityScanDetail, bool, error)
}

// pgxSecurityScanStore is the Postgres-backed securityScanStore.
type pgxSecurityScanStore struct{ pool *pgxpool.Pool }

func (s pgxSecurityScanStore) InsertScan(ctx context.Context, skillID, collectiveID, runBy, hash string, adapters []string) (string, error) {
	var runByArg any
	if runBy != "" {
		runByArg = runBy
	}
	// hash is the version frozen for this scan at request time (ADR-0186 §2),
	// which the shield rollup compares against (ADR-0148 §1).
	var scanID string
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO skill_security_scans (skill_id, collective_id, status, run_by, content_hash, skill_version_id)
		VALUES ($1, $2, 'queued', $3, $4, (SELECT v.id FROM skill_versions v WHERE v.skill_id = $1 AND v.content_hash = $4 ORDER BY v.seq DESC LIMIT 1))
		RETURNING id::text`,
		skillID, collectiveID, runByArg, hash,
	).Scan(&scanID); err != nil {
		return "", err
	}
	for _, adapter := range adapters {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO skill_security_scan_results (scan_id, adapter, status)
			VALUES ($1, $2, 'queued')`,
			scanID, adapter,
		); err != nil {
			return "", err
		}
	}
	return scanID, nil
}

// InsertShadowScan mirrors InsertScan's fan-out insert exactly, except the
// content_hash comes from the caller (the staged candidate's hash) instead of
// fetchSkillContentHash's live-skill read, and the row is marked is_shadow
// with the candidate commit it targets — never touching skills.import_status.
func (s pgxSecurityScanStore) InsertShadowScan(ctx context.Context, skillID, collectiveID, candidateCommit, contentHash string, adapters []string) (string, error) {
	var scanID string
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO skill_security_scans (skill_id, collective_id, status, content_hash, is_shadow, candidate_commit, skill_version_id)
		VALUES ($1, $2, 'queued', $3, true, $4, (SELECT v.id FROM skill_versions v WHERE v.skill_id = $1 AND v.content_hash = $3 ORDER BY v.seq DESC LIMIT 1))
		RETURNING id::text`,
		skillID, collectiveID, contentHash, candidateCommit,
	).Scan(&scanID); err != nil {
		return "", err
	}
	for _, adapter := range adapters {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO skill_security_scan_results (scan_id, adapter, status)
			VALUES ($1, $2, 'queued')`,
			scanID, adapter,
		); err != nil {
			return "", err
		}
	}
	return scanID, nil
}

func (s pgxSecurityScanStore) UpdateResultRunning(ctx context.Context, scanID, adapter string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_security_scan_results SET status = 'running'
		WHERE scan_id = $1 AND adapter = $2 AND status = 'queued'`,
		scanID, adapter,
	)
	if err == nil {
		// First adapter to start flips the parent out of 'queued' too — best
		// effort, the terminal write in FinalizeScan is the source of truth.
		_, _ = s.pool.Exec(ctx, `UPDATE skill_security_scans SET status = 'running' WHERE id = $1 AND status = 'queued'`, scanID)
	}
	return err
}

func (s pgxSecurityScanStore) CompleteResult(ctx context.Context, scanID, adapter string, result AdapterResult) error {
	status := result.Status
	if status == "" {
		status = evals.StatusError
	}
	findings := result.Findings
	findingsJSON, _ := json.Marshal(findings)
	raw := result.Raw
	if raw == nil {
		raw = json.RawMessage("{}")
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_security_scan_results
		SET status = $3, risk_score = $4, severity = $5, findings = $6, raw_output = $7, completed_at = now()
		WHERE scan_id = $1 AND adapter = $2`,
		scanID, adapter, status, result.RiskScore, result.Severity, findingsJSON, raw,
	)
	return err
}

func (s pgxSecurityScanStore) PendingResultCount(ctx context.Context, scanID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM skill_security_scan_results
		WHERE scan_id = $1 AND status IN ('queued', 'running')`,
		scanID,
	).Scan(&n)
	return n, err
}

// FinalizeScan computes the worst-case-aggregate verdict from every result row
// and writes the terminal parent status. Guarded by a status-conditional
// UPDATE so two racing "last result" jobs finalising concurrently is harmless
// — the second UPDATE just affects 0 rows.
func (s pgxSecurityScanStore) FinalizeScan(ctx context.Context, scanID string) error {
	rows, err := s.pool.Query(ctx, `
		SELECT adapter, status, risk_score, severity FROM skill_security_scan_results WHERE scan_id = $1`,
		scanID,
	)
	if err != nil {
		return err
	}
	var results []securityScanResultRow
	for rows.Next() {
		var r securityScanResultRow
		if err := rows.Scan(&r.Adapter, &r.Status, &r.RiskScore, &r.Severity); err != nil {
			rows.Close()
			return err
		}
		results = append(results, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	status, severity := aggregateScan(results)
	var skillID string
	var isShadow bool
	err = s.pool.QueryRow(ctx, `
		UPDATE skill_security_scans
		SET status = $2, severity = $3, completed_at = now()
		WHERE id = $1 AND status IN ('queued', 'running')
		RETURNING skill_id::text, is_shadow`,
		scanID, status, severity,
	).Scan(&skillID, &isShadow)
	if errors.Is(err, pgx.ErrNoRows) {
		// Already finalized by a racing "last result" job — nothing to promote/
		// reject a second time.
		return nil
	}
	if err != nil {
		return err
	}
	if isShadow {
		return s.resolveShadowScan(ctx, skillID, scanID, status)
	}
	return s.resolveImportQuarantine(ctx, skillID, scanID, status)
}

// resolveShadowScan (ADR-0181 §Slice 3) writes a shadow scan's terminal
// verdict back to skill_external_imports — never to skills.import_status,
// which a shadow scan never touches. Guarded by a compare-and-set on
// shadow_scan_id: only writes if this scan is still the row's current
// candidate scan. Without that guard, decay has a race — upstream moves
// again mid-scan, the row re-stages and points shadow_scan_id at a NEW scan,
// and this (now superseded) scan's completion would otherwise clobber it with
// a stale verdict. A non-clean verdict also clears the staged candidate
// content: promotion is blocked for it anyway (a later reimport goes the
// fallback path), and there is no reason to keep flagged upstream content
// sitting encrypted in the row indefinitely.
func (s pgxSecurityScanStore) resolveShadowScan(ctx context.Context, skillID, scanID, status string) error {
	if status == "clean" {
		_, err := s.pool.Exec(ctx, `
			UPDATE skill_external_imports
			SET candidate_state = 'resolved'
			WHERE skill_id = $1 AND shadow_scan_id = $2`,
			skillID, scanID,
		)
		return err
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_external_imports
		SET candidate_state = 'resolved',
		    candidate_frontmatter = NULL, candidate_body_encrypted = NULL,
		    candidate_body_iv = NULL, candidate_evals_json = NULL
		WHERE skill_id = $1 AND shadow_scan_id = $2`,
		skillID, scanID,
	)
	return err
}

// resolveImportQuarantine promotes or rejects an external import once its
// triggering scan is terminal (ADR-0152 §3) — a no-op for every skill NOT
// currently 'scanning' (every native, S8-copied, or already-active skill),
// which is the overwhelming majority of scans this runs after.
//
// Honesty amendment (ADR-0152, v0.6): a flagged/inconclusive scan now flips
// the skill to import_status='rejected' and KEEPS the row, instead of the
// original slice 1 behavior of deleting it outright. 'rejected' was already
// a valid import_status value (the CHECK constraint has allowed it since the
// original migration) but was never written — the row was deleted before
// reaching that state. Keeping it lets the owner's own skill-editor page
// render exactly which finding failed (skill_security_scan_results, read via
// registry's GetRejectionFindings) instead of the skill silently vanishing
// with no reason shown anywhere. 'rejected' is excluded from every
// attach/list/marketplace surface by the same explicit
// import_status IN ('native','active') allowlist 'scanning' already relied
// on (services/registry/plugin_store.go) — no new surface changes needed.
// Still no manual override: the only way out of 'rejected' is a fresh
// import/re-import of upstream content that passes.
//
// Only a verdict on the content agents would be given counts: a scan freezes
// the working copy, so a scan of a draft says nothing about live (ADR-0186 §7)
// and leaves import_status as it is, clean or flagged.
func (s pgxSecurityScanStore) resolveImportQuarantine(ctx context.Context, skillID, scanID, scanStatus string) error {
	// flagged or inconclusive — ADR-0133's "no clean shield → no install" is
	// absolute for external imports; no manual override path. The row and its
	// scan/findings are kept so the owner can see WHY (ADR-0152 honesty
	// amendment) — never deleted out from under them silently.
	to := "rejected"
	if scanStatus == "clean" {
		to = "active"
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE skills s SET import_status = $3
		FROM skill_security_scans sc, skill_versions v
		WHERE s.id = $1 AND s.import_status = 'scanning'
		  AND sc.id = $2 AND sc.skill_id = s.id
		  AND v.id = s.live_version_id AND v.content_hash = sc.content_hash`,
		skillID, scanID, to,
	)
	return err
}

func (s pgxSecurityScanStore) ListScans(ctx context.Context, skillID, collectiveID string) ([]securityScanListItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, status, severity, created_at
		FROM skill_security_scans
		WHERE skill_id = $1 AND collective_id = $2
		ORDER BY created_at DESC`,
		skillID, collectiveID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []securityScanListItem
	for rows.Next() {
		var item securityScanListItem
		var createdAt time.Time
		if err := rows.Scan(&item.ScanID, &item.Status, &item.Severity, &createdAt); err != nil {
			return nil, err
		}
		item.CreatedAt = createdAt.Format(time.RFC3339)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s pgxSecurityScanStore) GetScan(ctx context.Context, skillID, scanID, collectiveID string) (securityScanDetail, bool, error) {
	var d securityScanDetail
	var createdAt time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, status, severity, created_at
		FROM skill_security_scans
		WHERE id = $1 AND collective_id = $2 AND skill_id = $3`,
		scanID, collectiveID, skillID,
	).Scan(&d.ScanID, &d.Status, &d.Severity, &createdAt)
	if err != nil {
		return securityScanDetail{}, false, nil
	}
	d.CreatedAt = createdAt.Format(time.RFC3339)

	rows, err := s.pool.Query(ctx, `
		SELECT adapter, status, risk_score, severity, findings
		FROM skill_security_scan_results
		WHERE scan_id = $1
		ORDER BY adapter`,
		scanID,
	)
	if err != nil {
		return securityScanDetail{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var r securityScanResultDetail
		if err := rows.Scan(&r.Adapter, &r.Status, &r.RiskScore, &r.Severity, &r.Findings); err != nil {
			return securityScanDetail{}, false, err
		}
		d.Results = append(d.Results, r)
	}
	return d, true, rows.Err()
}
