// Security shield — scanner-adapter pattern over River fan-out (ADR-0145, S6).
// A scan is a fan-out of independent SecurityAdapters, one River job each,
// joined on completion with a worst-case-aggregate verdict. The shield is a
// separate axis from grade (Bronze/Silver/Gold, ADR-0156/0140): never derived
// from skill_evals, never folded into it.
//
// The first (only) adapter wraps NVIDIA/SkillSpector, reached as a sidecar
// HTTP service (SECURITY_SCANNER_URL) baked with the CLI in its own image —
// the gateway never touches Docker or MCP. This file owns the adapter
// interface, the skillspector adapter, the pure aggregation logic, and the
// HTTP handlers. The River worker lives in skill_security_worker.go; the SQL
// lives in skill_security_store.go.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/skillspec"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// securityScannerAudience is the call-token `aud` for the gateway→security-scanner
// hop (ADR-0031 item 3 — system/background calls carry a signed call-token, not
// bare network isolation, since the River worker runs with no partner JWT in
// context). Mirrors internalDispatchAudience's shape exactly.
const securityScannerAudience = "collective:internal/security-scan"

// ---------------------------------------------------------------------------
// Adapter interface — adding a scanner means implementing this and
// registering it; nothing in the fan-out/storage/UI layer changes.
// ---------------------------------------------------------------------------

// SkillBundle is what a scanner adapter scans: the skill rendered to its
// on-disk shape (SKILL.md with YAML frontmatter + body, same rendering
// services/registry uses for the git bundle export), so a scanner sees
// exactly what a downstream YNH harness would.
type SkillBundle struct {
	SkillID string
	Files   map[string]string // relative path -> content, e.g. {"SKILL.md": "---\n...\n---\n\nbody"}
}

// AdapterResult is one scanner's independent verdict on a bundle.
type AdapterResult struct {
	Status     string              // passed | flagged | error
	RiskScore  int                 // 0-100, adapter's own scale
	Severity   string              // "" | low | medium | high | critical
	Findings   []skillspec.Finding // reuses the existing Field/Message/Severity shape
	Raw        json.RawMessage     // adapter's full native output, for audit/debugging
	ErrMessage string              // set when Status == "error"
}

// SecurityAdapter is one scanner. Adding a scanner means implementing this and
// registering it in securityAdapters() — nothing else changes.
type SecurityAdapter interface {
	Name() string // stable id, persisted per result row: "skillspector", future: "internal-drift"
	Scan(ctx context.Context, bundle SkillBundle, collectiveID string) AdapterResult
}

// securityAdapters is the registry the fan-out drives. Order doesn't matter —
// every adapter runs as its own River job, independently.
func (s *server) securityAdapters() []SecurityAdapter {
	if s.securityScanner == nil {
		return nil
	}
	return []SecurityAdapter{s.securityScanner}
}

// ---------------------------------------------------------------------------
// skillspector adapter — a plain HTTP client to the sidecar. No os/exec, no
// Docker awareness, no MCP, in the gateway at all (ADR-0145 §1).
// ---------------------------------------------------------------------------

type skillspectorAdapter struct {
	baseURL string
	http    *http.Client
	// signer mints the call-token each scan carries (ADR-0031 item 3). Never
	// nil when baseURL is set — newSkillspectorAdapter requires both.
	signer *auth.Signer
}

// newSkillspectorAdapter wires the sidecar HTTP client. Returns nil (adapter
// disabled, securityAdapters() reports none) when baseURL is unset — no
// scanner configured is a valid deployment state, not a boot failure.
func newSkillspectorAdapter(baseURL string, signer *auth.Signer) *skillspectorAdapter {
	if baseURL == "" {
		return nil
	}
	return &skillspectorAdapter{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{Timeout: 150 * time.Second}, signer: signer}
}

func (a *skillspectorAdapter) Name() string { return "skillspector" }

// skillspectorRequest is the wrapper's POST /scan body (services/security-scanner/app.py).
type skillspectorRequest struct {
	SkillID string            `json:"skill_id"`
	Files   map[string]string `json:"files"`
}

// skillspectorVerdict is SkillSpector's documented JSON verdict shape.
type skillspectorVerdict struct {
	RiskAssessment struct {
		Score          int    `json:"score"`
		Severity       string `json:"severity"`
		Recommendation string `json:"recommendation"` // SAFE | CAUTION | DO_NOT_INSTALL
	} `json:"risk_assessment"`
	Issues []struct {
		ID         string `json:"id"`
		Category   string `json:"category"`
		Severity   string `json:"severity"`
		Confidence string `json:"confidence"`
		Location   string `json:"location"`
	} `json:"issues"`
	Error string `json:"error"`
}

func (a *skillspectorAdapter) Scan(ctx context.Context, bundle SkillBundle, collectiveID string) AdapterResult {
	reqBody, _ := json.Marshal(skillspectorRequest(bundle))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/scan", bytes.NewReader(reqBody))
	if err != nil {
		return AdapterResult{Status: evals.StatusError, ErrMessage: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	// Call-token (ADR-0031 item 3): the River worker runs with no partner JWT in
	// context, so this is a system/background hop — same mechanism as
	// notifier→gateway internal dispatch, verified by the sidecar against this
	// gateway's own published JWKS (GET /v1/.well-known/jwks.json).
	tok, err := a.signer.Mint(auth.CallTokenClaims{
		RequestID:    bundle.SkillID,
		CollectiveID: collectiveID,
	}, securityScannerAudience, 0)
	if err != nil {
		return AdapterResult{Status: evals.StatusError, ErrMessage: "could not mint call-token: " + err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.http.Do(req)
	if err != nil {
		return AdapterResult{Status: evals.StatusError, ErrMessage: "sidecar unreachable: " + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	raw := json.RawMessage{}
	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&raw); err != nil {
		return AdapterResult{Status: evals.StatusError, ErrMessage: "sidecar returned unparseable response"}
	}

	var v skillspectorVerdict
	if err := json.Unmarshal(raw, &v); err != nil {
		return AdapterResult{Status: evals.StatusError, ErrMessage: "could not parse skillspector verdict", Raw: raw}
	}
	if resp.StatusCode >= 400 || v.Error != "" {
		msg := v.Error
		if msg == "" {
			msg = fmt.Sprintf("sidecar returned HTTP %d", resp.StatusCode)
		}
		return AdapterResult{Status: evals.StatusError, ErrMessage: msg, Raw: raw}
	}

	status := evals.StatusPassed
	if v.RiskAssessment.Recommendation == "CAUTION" || v.RiskAssessment.Recommendation == "DO_NOT_INSTALL" {
		status = "flagged"
	}
	findings := make([]skillspec.Finding, 0, len(v.Issues))
	for _, issue := range v.Issues {
		sev := skillspec.SeverityWarning
		if strings.EqualFold(issue.Severity, "high") || strings.EqualFold(issue.Severity, "critical") {
			sev = skillspec.SeverityError
		}
		findings = append(findings, skillspec.Finding{
			Field:    issue.Category,
			Message:  fmt.Sprintf("%s (%s, confidence %s) at %s", issue.ID, issue.Severity, issue.Confidence, issue.Location),
			Severity: sev,
		})
	}
	return AdapterResult{
		Status:    status,
		RiskScore: v.RiskAssessment.Score,
		Severity:  strings.ToLower(v.RiskAssessment.Severity),
		Findings:  findings,
		Raw:       raw,
	}
}

// ---------------------------------------------------------------------------
// Bundle assembly — renders a skill to the same SKILL.md shape the ADR-0062
// git endpoint exports (services/registry's renderSkillMD), reusing
// evalSkillData (already decrypted by evalLoader, same seam Bronze/Silver use).
// ---------------------------------------------------------------------------

func buildSkillBundle(sk evalSkillData) (SkillBundle, error) {
	var fm map[string]any
	if err := json.Unmarshal(sk.Frontmatter, &fm); err != nil || fm == nil {
		fm = map[string]any{}
	}
	if _, ok := fm["name"]; !ok {
		fm["name"] = sk.Name
	}
	fmYAML, err := yaml.Marshal(fm)
	if err != nil {
		return SkillBundle{}, err
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fmYAML)
	buf.WriteString("---\n\n")
	buf.WriteString(sk.Body)
	if !strings.HasSuffix(sk.Body, "\n") {
		buf.WriteByte('\n')
	}
	return SkillBundle{SkillID: sk.ID, Files: map[string]string{"SKILL.md": buf.String()}}, nil
}

// ---------------------------------------------------------------------------
// Worst-case aggregation (pure) — ADR-0145 §2: an erroring adapter is
// inconclusive, not clean (fail-closed); otherwise worst-case across results.
// ---------------------------------------------------------------------------

var severityRank = map[string]int{"": 0, "low": 1, "medium": 2, "high": 3, "critical": 4}

// aggregateScan reduces N adapter results to the parent scan's terminal
// status + worst-case severity.
func aggregateScan(results []securityScanResultRow) (status, severity string) {
	if len(results) == 0 {
		return "inconclusive", ""
	}
	anyError, anyFlagged := false, false
	worst := ""
	for _, r := range results {
		switch r.Status {
		case evals.StatusError:
			anyError = true
		case "flagged":
			anyFlagged = true
		}
		if severityRank[r.Severity] > severityRank[worst] {
			worst = r.Severity
		}
	}
	switch {
	case anyError:
		return "inconclusive", worst
	case anyFlagged:
		return "flagged", worst
	default:
		return "clean", worst
	}
}

// ---------------------------------------------------------------------------
// HTTP handlers.
// ---------------------------------------------------------------------------

// handleSecurityScanRun submits a security scan as a fan-out of background
// jobs, one per registered adapter (ADR-0145 §2/§4).
//
// POST /v1/skills/{id}/security/runs
func (s *server) handleSecurityScanRun(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid skill id"})
		return
	}
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess); !ok {
		return
	}
	adapters := s.securityAdapters()
	if len(adapters) == 0 {
		httpx.RespondJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no security scanners are configured"})
		return
	}
	// Freeze what the adapters will examine (ADR-0186 §2).
	sk, ok := s.evalLoader.freezeSkillForEval(r.Context(), skillID, collectiveID, callerID)
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return
	}

	names := make([]string, 0, len(adapters))
	for _, a := range adapters {
		names = append(names, a.Name())
	}
	scanID, err := s.securityScans.InsertScan(r.Context(), skillID, collectiveID, callerID, sk.ContentHash, names)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not start scan"})
		return
	}
	for _, a := range adapters {
		if err := s.securityJobs.enqueueSecurityScan(r.Context(), SecurityScanArgs{
			ScanID: scanID, SkillID: skillID, CollectiveID: collectiveID, Adapter: a.Name(),
			VersionID: sk.VersionID,
		}); err != nil {
			s.logger.Error("security: enqueue failed", "scan", scanID, "adapter", a.Name(), "err", err)
			_ = s.securityScans.CompleteResult(r.Context(), scanID, a.Name(), AdapterResult{Status: evals.StatusError, ErrMessage: "could not queue"})
		}
	}
	httpx.RespondJSON(w, http.StatusAccepted, map[string]string{"scan_id": scanID, "status": "queued"})
}

// handleListSecurityScans lists a skill's security scans, newest first.
//
// GET /v1/skills/{id}/security/runs
func (s *server) handleListSecurityScans(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid skill id"})
		return
	}
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillReadAccess); !ok {
		return
	}
	scans, err := s.securityScans.ListScans(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not list scans"})
		return
	}
	if scans == nil {
		scans = []securityScanListItem{}
	}
	httpx.RespondJSON(w, http.StatusOK, scans)
}

// handleGetSecurityScan polls one scan; includes per-adapter results.
//
// GET /v1/skills/{id}/security/runs/{scan_id}
func (s *server) handleGetSecurityScan(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillReadAccess); !ok {
		return
	}
	scanID := r.PathValue("scan_id")
	if _, err := uuid.Parse(scanID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid scan id"})
		return
	}
	scan, ok, err := s.securityScans.GetScan(r.Context(), skillID, scanID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load scan"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "scan not found"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, scan)
}
