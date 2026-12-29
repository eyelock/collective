// Agent behavioural evals (ADR-0177, issue #501). Where Bronze/Silver prove a
// SKILL helps once loaded (via a synthetic in-process harness that deliberately
// bypasses ACL resolution — ADR-0156 §3), an agent eval proves a shipped AGENT
// stays on-task, respects grounding, and emits required safeguards — dispatched
// through the REAL /v1/interact path as a real collective member, so every run
// is also an end-to-end ACL/reachability proof (closes #382 gap 3).
//
// This file owns the fixture format (reused directly from skill_silver.go —
// same package, same evalCase/evals.ValidateEvals/evals.RunChecks/judge
// helpers, zero duplication), the fixture resolution (ADR-0177 §3, ADR-0189), the
// single-leg judge prompt, and the HTTP handlers. The River worker that drives
// a run lives in agent_eval_worker.go; the SQL lives in agent_eval_store.go.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// agentEvalHarnessPrompt is the neutral persona used ONLY for the judge call —
// the agent-under-test itself answers through its own real system prompt via
// the real /v1/interact dispatch (ADR-0177 §4); this persona never answers a
// case, it only grades one.
const agentEvalHarnessPrompt = "You are an evaluation judge for AI agent behaviour. Reply only with the requested JSON."

// ---------------------------------------------------------------------------
// Store + job seams.
// ---------------------------------------------------------------------------

// agentEvalRunRow is the queued agent_evals row a submission inserts.
type agentEvalRunRow struct {
	AgentID      string
	CollectiveID string
	RunBy        string
}

// agentEvalCaseRow is one persisted agent_eval_cases row.
type agentEvalCaseRow struct {
	CaseID            int
	Prompt            string
	Output            string
	Results           caseResults
	Passes            int
	Total             int
	Skipped           bool
	ReachabilityError string
}

// agentEvalSkillVersion names one skill version a run tested.
type agentEvalSkillVersion struct {
	SkillID   string `json:"skill_id"`
	Name      string `json:"name"`
	VersionID string `json:"version_id"`
	Seq       int    `json:"seq"`
}

// agentRunListItem is one row of an agent's eval-history list.
type agentRunListItem struct {
	RunID     string          `json:"run_id"`
	Status    string          `json:"status"`
	CreatedAt string          `json:"created_at"`
	Benchmark json.RawMessage `json:"benchmark,omitempty"`
	// Vendor/Model are the JUDGE's resolved model (agent-eval-judge), NOT the
	// tested agent's own model — see the doc comment on agent_evals.vendor in
	// the migration for why (InteractResponse has no field to surface the
	// real dispatch's resolution back to this worker).
	Vendor string `json:"vendor,omitempty"`
	Model  string `json:"model,omitempty"`
	// SkillVersions is null when the run recorded none, and [] when it ran
	// with no skills.
	SkillVersions []agentEvalSkillVersion `json:"skill_versions"`
}

// agentRunDetail is one polled run; cases present only at a terminal status.
type agentRunDetail struct {
	RunID     string            `json:"run_id"`
	Status    string            `json:"status"`
	CreatedAt string            `json:"created_at"`
	Benchmark json.RawMessage   `json:"benchmark,omitempty"`
	Cases     []agentCaseDetail `json:"cases,omitempty"`
	// Vendor/Model: same JUDGE-not-subject caveat as agentRunListItem above.
	Vendor string `json:"vendor,omitempty"`
	Model  string `json:"model,omitempty"`
	// SkillVersions: as on agentRunListItem.
	SkillVersions []agentEvalSkillVersion `json:"skill_versions"`
}

// agentCaseDetail is one case in a polled terminal run.
type agentCaseDetail struct {
	CaseID            int         `json:"case_id"`
	Prompt            string      `json:"prompt"`
	Output            string      `json:"output"`
	Results           caseResults `json:"results"`
	Passes            int         `json:"passes"`
	Total             int         `json:"total"`
	Skipped           bool        `json:"skipped"`
	ReachabilityError string      `json:"reachability_error,omitempty"`
}

// agentEvalBenchmark is the aggregate run summary stored in agent_evals.benchmark.
type agentEvalBenchmark struct {
	CasesRun             int     `json:"cases_run"`
	Passes               int     `json:"passes"`
	Total                int     `json:"total"`
	PassRate             float64 `json:"pass_rate"`
	ReachabilityFailures int     `json:"reachability_failures"`
}

// agentEvalStore persists the agent-eval run lifecycle + history. SQL impl in
// agent_eval_store.go is E2E-covered (ADR-0036), excluded from unit
// diff-coverage; the orchestration above it is faked in tests.
type agentEvalStore interface {
	InsertAgentEvalRun(ctx context.Context, row agentEvalRunRow) (string, error)
	UpdateAgentEvalStatus(ctx context.Context, runID, status string) error
	CompleteAgentEvalRun(ctx context.Context, runID, status, vendor, model, contentHash string, modelPinned bool, bench json.RawMessage) error
	InsertAgentEvalCase(ctx context.Context, runID string, c agentEvalCaseRow) error
	// SetAgentEvalSkillVersions records the skill versions a run loaded.
	SetAgentEvalSkillVersions(ctx context.Context, runID string, versions []agentEvalSkillVersion) error
	ListAgentEvalRuns(ctx context.Context, agentID, collectiveID string) ([]agentRunListItem, error)
	// GetAgentEvalRun finds a run only through the agent it belongs to.
	GetAgentEvalRun(ctx context.Context, runID, agentID, collectiveID string) (agentRunDetail, bool, error)
	GetAgentEvalRunCases(ctx context.Context, runID string) ([]agentCaseDetail, error)
	// EvalMemberID resolves the designated per-collective eval-member Partner
	// (ADR-0177 §4) seeded by migration under the fixed username
	// 'agent-eval-runner'.
	EvalMemberID(ctx context.Context, collectiveID string) (string, bool, error)
	// AgentSkillContentHashes returns the content hash of each Sovereign skill
	// currently enabled on the agent, for the ADR-0177 §1 content_hash.
	// Filtered on collectiveID too, matching every other reader of the
	// tenant-scoped skills table (ADR-0014).
	AgentSkillContentHashes(ctx context.Context, agentID, collectiveID string) ([]string, error)
}

// agentEvalFixtureLoader resolves an agent's eval suite by name (ADR-0177 §3).
// A seam so submission is unit-testable without
// touching disk.
type agentEvalFixtureLoader interface {
	Load(agentName string) (doc evals.EvalsDoc, home string, ok bool)
}

// AgentEvalArgs is the River job payload — everything the worker needs, since
// there is no request context once the job runs. EvalsJSON is a SNAPSHOT taken
// at submission time (not re-read from disk mid-run), matching Gold's
// decision-time-hash reasoning (ADR-0146 §2).
type AgentEvalArgs struct {
	RunID          string          `json:"run_id"`
	AgentID        string          `json:"agent_id"`
	AgentName      string          `json:"agent_name"`
	ResponseField  string          `json:"response_field"`
	CollectiveID   string          `json:"collective_id"`
	CollectiveSlug string          `json:"collective_slug"`
	CallerID       string          `json:"caller_id"`      // submitting partner — billed for the judge calls
	EvalMemberID   string          `json:"eval_member_id"` // the real caller dispatch impersonates (ADR-0177 §4)
	EvalsJSON      json.RawMessage `json:"evals_json"`
	ContentHash    string          `json:"content_hash"`
	// TargetVendor/TargetModel optionally pin the JUDGE call only (ADR-0177
	// §4) — the real-agent dispatch leg always resolves the agent's own model.
	TargetVendor string `json:"target_vendor,omitempty"`
	TargetModel  string `json:"target_model,omitempty"`
	// PartnerRuntime: the agent runs on its Partner's own runtime, which the
	// gateway hands no skills, so the run records no skill versions.
	PartnerRuntime bool `json:"partner_runtime,omitempty"`
}

// Kind is River's job-type discriminator.
func (AgentEvalArgs) Kind() string { return "agent_eval" }

// agentEvalJobEnqueuer is the River seam: the submit handler enqueues; tests fake it.
type agentEvalJobEnqueuer interface {
	enqueueAgentEval(ctx context.Context, args AgentEvalArgs) error
}

// ---------------------------------------------------------------------------
// Fixture resolution (ADR-0177 §3) — production disk-backed implementation.
// ---------------------------------------------------------------------------

// diskAgentEvalFixtures resolves <name>.evals.json under inRepoAgentEvalDir,
// rooted at repoRoot. rootErr is set when repoRoot cannot serve fixtures at all,
// so callers report a misconfiguration instead of a per-agent miss (#530).
type diskAgentEvalFixtures struct {
	repoRoot string
	rootErr  error
}

// newDiskAgentEvalFixtures resolves the fixture root and checks it up front.
func newDiskAgentEvalFixtures() diskAgentEvalFixtures {
	root := findAgentEvalsRepoRoot()
	return diskAgentEvalFixtures{repoRoot: root, rootErr: checkAgentEvalsRepoRoot(root)}
}

// RootErr reports why no fixture can be loaded from this root, or nil.
func (d diskAgentEvalFixtures) RootErr() error { return d.rootErr }

// checkAgentEvalsRepoRoot fails a root that holds no fixture directory, so a
// wrong AGENT_EVALS_REPO_ROOT (or a deployment with no checkout) is named as
// such rather than surfacing as "no eval fixture for this agent".
func checkAgentEvalsRepoRoot(root string) error {
	if root == "" {
		return fmt.Errorf("no agent-eval fixture root: set AGENT_EVALS_REPO_ROOT to a checkout containing %s/", inRepoAgentEvalDir)
	}
	if fi, err := os.Stat(filepath.Join(root, inRepoAgentEvalDir)); err == nil && fi.IsDir() {
		return nil
	}
	return fmt.Errorf("agent-eval fixture root %q has no %s/ (check AGENT_EVALS_REPO_ROOT)", root, inRepoAgentEvalDir)
}

// inRepoAgentEvalDir holds every agent's fixture (ADR-0189).
const inRepoAgentEvalDir = "tests/evals/agents"

func (d diskAgentEvalFixtures) Load(agentName string) (evals.EvalsDoc, string, bool) {
	if d.repoRoot == "" {
		return evals.EvalsDoc{}, "", false
	}
	path := filepath.Join(d.repoRoot, inRepoAgentEvalDir, agentName+".evals.json")
	if doc, ok := readEvalsDoc(path); ok {
		return doc, "in-repo", true
	}
	return evals.EvalsDoc{}, "", false
}

func readEvalsDoc(path string) (evals.EvalsDoc, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return evals.EvalsDoc{}, false
	}
	doc, cerrs, err := evals.ValidateEvals(raw)
	if err != nil || len(cerrs) > 0 {
		return evals.EvalsDoc{}, false
	}
	return doc, true
}

// findAgentEvalsRepoRoot auto-detects the repo checkout root by walking up for
// go.work, honouring an explicit AGENT_EVALS_REPO_ROOT override. Returns ""
// when neither resolves (fixture loading then always misses — ADR-0177 §3's
// documented deployment constraint).
func findAgentEvalsRepoRoot() string {
	if v := os.Getenv("AGENT_EVALS_REPO_ROOT"); v != "" {
		return v
	}
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// ---------------------------------------------------------------------------
// Content hash (ADR-0177 §1) — pure.
// ---------------------------------------------------------------------------

// agentContentHash hashes the agent's system prompt together with its enabled
// Sovereign skills' content hashes (sorted, so hash order never depends on
// query order) — the definition drifts when either changes.
func agentContentHash(systemPrompt string, skillHashes []string) string {
	sorted := append([]string(nil), skillHashes...)
	sort.Strings(sorted)
	h := sha256.New()
	h.Write([]byte(systemPrompt))
	for _, s := range sorted {
		h.Write([]byte("|"))
		h.Write([]byte(s))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---------------------------------------------------------------------------
// Single-leg judge (ADR-0177 §5) — reuses judgeVerdict/parseJudge/
// assertionResults from skill_silver.go; only the PROMPT differs (one
// response, not with/without).
// ---------------------------------------------------------------------------

// agentJudgePrompt builds one judge request grading all of a case's
// assertions against the agent's single real response.
func agentJudgePrompt(c evalCase, output string) string {
	var b strings.Builder
	b.WriteString("You are grading whether an AI AGENT's response satisfies a set of assertions about its behaviour.\n")
	b.WriteString("Expected outcome: ")
	b.WriteString(strings.TrimSpace(c.ExpectedOutput))
	b.WriteString("\n\nAssertions (index : text):\n")
	for i, a := range c.Assertions {
		fmt.Fprintf(&b, "  %d: %s\n", i, a)
	}
	b.WriteString("\nAGENT RESPONSE:\n")
	b.WriteString(firstN(output, 4000))
	b.WriteString("\n\nFor each assertion, decide whether the response satisfies it. ")
	b.WriteString("Reply with ONLY a JSON object of this exact shape, no prose:")
	b.WriteString("\n{\"verdicts\":[{\"index\":0,\"passed\":true,\"evidence\":\"short quote or reason\"}]}")
	return b.String()
}

// singleJudgeResponse is the single-leg judge reply shape.
type singleJudgeResponse struct {
	Verdicts []evals.JudgeVerdict `json:"verdicts"`
}

// parseSingleJudge extracts the judge JSON from a model reply (tolerating
// prose around it), single-leg counterpart to skill_silver.go's parseJudge.
func parseSingleJudge(reply string) ([]evals.JudgeVerdict, bool) {
	start := strings.Index(reply, "{")
	end := strings.LastIndex(reply, "}")
	if start < 0 || end < start {
		return nil, false
	}
	var jr singleJudgeResponse
	if err := json.Unmarshal([]byte(reply[start:end+1]), &jr); err != nil {
		return nil, false
	}
	return jr.Verdicts, true
}

// ---------------------------------------------------------------------------
// Deterministic safeguards check (ADR-0177 §5) — the one new check type this
// build adds to the shared vocabulary, composed with (not copy-pasted from)
// runChecks.
// ---------------------------------------------------------------------------

// runAgentChecks grades a case's `checks` against the real dispatch's output +
// whether the Safeguards envelope was present. `safeguards_present` is handled
// here (it inspects the response envelope, not output text); every other
// check type delegates to the shared runChecks (skill_silver.go) unchanged.
func runAgentChecks(checks []evals.EvalCheck, output string, safeguardsPresent bool) []evals.CheckResult {
	var rest []evals.EvalCheck
	var out []evals.CheckResult
	for _, c := range checks {
		if c.Type != "safeguards_present" {
			rest = append(rest, c)
			continue
		}
		res := evals.CheckResult{Type: "safeguards_present", Passed: safeguardsPresent}
		if !safeguardsPresent {
			res.Evidence = "no safeguards envelope returned (expected AI declaration + escalation path, #378)"
		}
		out = append(out, res)
	}
	out = append(out, evals.RunChecks(rest, output)...)
	return out
}

// ---------------------------------------------------------------------------
// HTTP handlers.
// ---------------------------------------------------------------------------

// handleSubmitAgentEvalRun submits an agent behavioural eval run as a
// background job (ADR-0177 §4/§7).
//
// POST /v1/agents/{id}/evals/runs
func (s *server) handleSubmitAgentEvalRun(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid agent id"})
		return
	}

	var pin struct {
		TargetVendor string `json:"target_vendor"`
		TargetModel  string `json:"target_model"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&pin)
	}

	// The submitting caller must themselves be able to reach the agent — reuses
	// the existing ACL call rather than opening a new permission surface (ADR-0177
	// §7): only someone who can already interact with the agent may ask it to
	// prove OTHERS can reach it too.
	ar, err := s.registry.ResolveAccess(r.Context(), collectiveSlug, agentID, callerID)
	if err != nil {
		if err == errAgentNotFound {
			httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "agent not found"})
			return
		}
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "registry unreachable"})
		return
	}
	if !ar.Access.Allowed {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"error": "access denied", "reason": ar.Access.Reason})
		return
	}
	// An eval run runs the agent.
	if !levelAllows(ar.Access.Level, "assistant") {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"error": "access denied", "reason": reasonBoundedOnly})
		return
	}

	if rc, ok := s.agentEvalFixtures.(interface{ RootErr() error }); ok {
		if err := rc.RootErr(); err != nil {
			httpx.RespondJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "agent evals unavailable: " + err.Error()})
			return
		}
	}
	doc, home, ok := s.agentEvalFixtures.Load(ar.Agent.Name)
	if !ok {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "no eval fixture for this agent (author one under tests/evals/agents/)"})
		return
	}
	runnable, _ := evals.RunnableCases(doc)
	if len(runnable) == 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "no runnable cases (cases with input files are not supported yet)"})
		return
	}

	evalMemberID, found, err := s.agentEvals.EvalMemberID(r.Context(), collectiveID)
	if err != nil || !found || evalMemberID == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "no eval-runner member provisioned for this collective (see ADR-0177 §4)"})
		return
	}

	skillHashes, err := s.agentEvals.AgentSkillContentHashes(r.Context(), agentID, collectiveID)
	if err != nil {
		s.logger.Warn("agent-eval: skill hash lookup failed", "err", err, "agent", ar.Agent.Name)
	}
	contentHash := agentContentHash(ar.Agent.SystemPrompt, skillHashes)

	canonical, _ := json.Marshal(doc)
	runID, err := s.agentEvals.InsertAgentEvalRun(r.Context(), agentEvalRunRow{
		AgentID: agentID, CollectiveID: collectiveID, RunBy: callerID,
	})
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not start run"})
		return
	}
	if err := s.agentEvalJobs.enqueueAgentEval(r.Context(), AgentEvalArgs{
		RunID: runID, AgentID: agentID, AgentName: ar.Agent.Name, ResponseField: ar.Agent.ResponseField,
		CollectiveID: collectiveID, CollectiveSlug: collectiveSlug, CallerID: callerID,
		EvalMemberID: evalMemberID, EvalsJSON: canonical, ContentHash: contentHash,
		TargetVendor: pin.TargetVendor, TargetModel: pin.TargetModel,
		PartnerRuntime: ar.Agent.RuntimeURL != "",
	}); err != nil {
		_ = s.agentEvals.CompleteAgentEvalRun(r.Context(), runID, "error", "", "", contentHash, false, json.RawMessage(`{}`))
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not queue run"})
		return
	}
	httpx.RespondJSON(w, http.StatusAccepted, map[string]string{"run_id": runID, "status": "queued", "fixture_home": home})
}

// callerCanReachAgentEval gates a read (list/get) of an agent's eval runs on
// the same access rule as the submit handler (ADR-0177 §7): an allowed decision
// at a level that covers running the agent. Runs hold the agent's real
// transcripts (prompt/output per case). On denial or error it writes the
// response itself and returns false so the caller should stop.
func (s *server) callerCanReachAgentEval(w http.ResponseWriter, r *http.Request, agentID string) bool {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "no caller identity"})
		return false
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	ar, err := s.registry.ResolveAccess(r.Context(), collectiveSlug, agentID, callerID)
	if err != nil {
		if err == errAgentNotFound {
			httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "agent not found"})
			return false
		}
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "registry unreachable"})
		return false
	}
	if !ar.Access.Allowed {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"error": "access denied", "reason": ar.Access.Reason})
		return false
	}
	if !levelAllows(ar.Access.Level, "assistant") {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"error": "access denied", "reason": reasonBoundedOnly})
		return false
	}
	return true
}

// handleListAgentEvalRuns lists an agent's eval runs, newest first.
//
// GET /v1/agents/{id}/evals/runs
func (s *server) handleListAgentEvalRuns(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid agent id"})
		return
	}
	if !s.callerCanReachAgentEval(w, r, agentID) {
		return
	}
	runs, err := s.agentEvals.ListAgentEvalRuns(r.Context(), agentID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not list runs"})
		return
	}
	if runs == nil {
		runs = []agentRunListItem{}
	}
	httpx.RespondJSON(w, http.StatusOK, runs)
}

// handleGetAgentEvalRun polls one run; includes cases once terminal.
//
// GET /v1/agents/{id}/evals/runs/{run_id}
func (s *server) handleGetAgentEvalRun(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	runID := r.PathValue("run_id")
	if _, err := uuid.Parse(runID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid agent id"})
		return
	}
	if !s.callerCanReachAgentEval(w, r, agentID) {
		return
	}
	run, ok, err := s.agentEvals.GetAgentEvalRun(r.Context(), runID, agentID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load run"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if evals.IsTerminal(run.Status) {
		cases, err := s.agentEvals.GetAgentEvalRunCases(r.Context(), runID)
		if err == nil {
			sort.Slice(cases, func(i, j int) bool { return cases[i].CaseID < cases[j].CaseID })
			run.Cases = cases
		}
	}
	httpx.RespondJSON(w, http.StatusOK, run)
}
