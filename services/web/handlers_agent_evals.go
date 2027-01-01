// The Evals tab on an agent's page (ADR-0177): an editor writes the agent's
// suite, sees what a run would cost, runs it and reads the results. The gateway
// owns the rules, including who may do any of this; this file only words them.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// agentCheckTypes are the deterministic checks the editor offers.
var agentCheckTypes = []string{"no_error", "contains", "json_valid", "exact_match"}

type agentSuiteCheck struct {
	Type  string `json:"type"`
	Claim string `json:"claim,omitempty"`
}

type agentSuiteCase struct {
	ID             int               `json:"id"`
	Prompt         string            `json:"prompt"`
	ExpectedOutput string            `json:"expected_output,omitempty"`
	Files          []string          `json:"files,omitempty"`
	Assertions     []string          `json:"assertions,omitempty"`
	Checks         []agentSuiteCheck `json:"checks,omitempty"`
}

type agentSuiteDoc struct {
	SkillName string           `json:"skill_name,omitempty"`
	Evals     []agentSuiteCase `json:"evals"`
}

// gwAgentSuite is GET /v1/agents/{id}/evals.
type gwAgentSuite struct {
	Evals    *agentSuiteDoc `json:"evals"`
	Revision int            `json:"revision"`
	Example  *agentSuiteDoc `json:"example"`
	MaxCases int            `json:"max_cases"`
	Access   string         `json:"access"`
}

// agentCaseForm is one case card of the editor. Key names its form fields.
type agentCaseForm struct {
	Key, Number string
	Case        agentSuiteCase
	Files       string
}

type agentCheckForm struct {
	Key   string
	Check agentSuiteCheck
	Types []string
}

// CheckForms are the case's checks, each offering its own type even when the
// editor doesn't list it.
func (c agentCaseForm) CheckForms() []agentCheckForm {
	out := make([]agentCheckForm, 0, len(c.Case.Checks))
	for _, ck := range c.Case.Checks {
		types := agentCheckTypes
		if !slices.Contains(types, ck.Type) {
			types = append(slices.Clone(types), ck.Type)
		}
		out = append(out, agentCheckForm{Key: c.Key, Check: ck, Types: types})
	}
	return out
}

// NewCheck is the blank check the "Add check" button copies.
func (c agentCaseForm) NewCheck() agentCheckForm {
	return agentCheckForm{Key: c.Key, Types: agentCheckTypes}
}

type agentEditorView struct {
	AgentID   string
	Revision  int
	MaxCases  int
	SkillName string
	Cases     []agentCaseForm
	// Blank is the card the "Add case" button copies.
	Blank agentCaseForm
	// HasExample offers the shipped suite; FromExample says the form holds it.
	HasExample, FromExample, Stored, Saved bool
}

func editorView(agentID string, suite gwAgentSuite, example bool) agentEditorView {
	v := agentEditorView{
		AgentID: agentID, Revision: suite.Revision, MaxCases: suite.MaxCases,
		Stored: suite.Evals != nil, HasExample: suite.Evals == nil && suite.Example != nil,
		Blank: agentCaseForm{Key: "__KEY__", Number: "New case"},
	}
	doc := suite.Evals
	if example && v.HasExample {
		doc, v.FromExample = suite.Example, true
	}
	if doc == nil {
		return v
	}
	v.SkillName = doc.SkillName
	for i, c := range doc.Evals {
		v.Cases = append(v.Cases, agentCaseForm{
			Key: "c" + strconv.Itoa(i), Number: fmt.Sprintf("Case %d (id %d)", i+1, c.ID),
			Case: c, Files: strings.Join(c.Files, "\n"),
		})
	}
	return v
}

// suiteFromForm reads the editor's fields into a suite, in the order the cards
// are on the page. A new case takes the next free id; blank rows are dropped.
func suiteFromForm(form url.Values) agentSuiteDoc {
	doc := agentSuiteDoc{SkillName: form.Get("skill_name"), Evals: []agentSuiteCase{}}
	next := 0
	for _, key := range form["case"] {
		id, _ := strconv.Atoi(form.Get("id." + key))
		next = max(next, id)
	}
	for _, key := range form["case"] {
		c := agentSuiteCase{
			Prompt:         strings.TrimSpace(form.Get("prompt." + key)),
			ExpectedOutput: strings.TrimSpace(form.Get("expected." + key)),
		}
		if c.ID, _ = strconv.Atoi(form.Get("id." + key)); c.ID == 0 {
			next++
			c.ID = next
		}
		// One name per line: a name may hold spaces. A form posts CRLF.
		for _, f := range strings.Split(form.Get("files."+key), "\n") {
			if f = strings.TrimSuffix(f, "\r"); f != "" {
				c.Files = append(c.Files, f)
			}
		}
		for _, a := range form["assertion."+key] {
			if a = strings.TrimSpace(a); a != "" {
				c.Assertions = append(c.Assertions, a)
			}
		}
		claims := form["claim."+key]
		for i, typ := range form["check."+key] {
			ck := agentSuiteCheck{Type: typ}
			if i < len(claims) {
				ck.Claim = strings.TrimSpace(claims[i])
			}
			c.Checks = append(c.Checks, ck)
		}
		doc.Evals = append(doc.Evals, c)
	}
	return doc
}

func agentEvalsPath(agentID, rest string) string {
	return "/v1/agents/" + url.PathEscape(agentID) + "/evals" + rest
}

// loadAgentSuite reads the suite. The status is the gateway's, so 403 means the
// caller can't edit the agent; 502 that it couldn't be read.
func (s *server) loadAgentSuite(r *http.Request, sess *session, agentID string) (gwAgentSuite, int) {
	var suite gwAgentSuite
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet, agentEvalsPath(agentID, ""), nil)
	switch {
	case err != nil:
		return suite, http.StatusBadGateway
	case status != http.StatusOK:
		return suite, status
	case json.Unmarshal(body, &suite) != nil:
		return suite, http.StatusBadGateway
	}
	return suite, http.StatusOK
}

// canEditAgentEvals asks the gateway's own gate whether to show the tab.
func (s *server) canEditAgentEvals(r *http.Request, sess *session, agentID string) bool {
	_, status := s.loadAgentSuite(r, sess, agentID)
	return status == http.StatusOK
}

// refuseAgentEvals answers a read the caller may not make, or that failed.
func refuseAgentEvals(w http.ResponseWriter, status int) {
	switch status {
	case http.StatusForbidden:
		http.Error(w, "Only a member who can edit this agent may use its evals.", status)
	case http.StatusNotFound:
		http.Error(w, "agent not found", status)
	default:
		http.Error(w, "The evals can't be read just now. Reload the page.", http.StatusBadGateway)
	}
}

var agentAccessLines = map[string]string{
	"everyone":      "Every member can ask this agent.",
	"named_members": "Only named members can ask this agent.",
	"nobody":        "No other member can ask this agent today.",
}

// agentEvalsHome is the page that holds this agent's evals for the caller: the
// admin page for a collective agent, else the agent's page in the workspace that
// lists it (the caller's own, or one they help run).
func (s *server) agentEvalsHome(r *http.Request, sess *session, agentID string) string {
	id := url.PathEscape(agentID)
	own := "/workspace/agents/" + id + "#evals"
	agent, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+id)
	if err != nil {
		return own
	}
	if str(agent["owner_scope"]) == "collective" {
		return "/admin/agents/" + id + "#evals"
	}
	lists := func(slug string) bool {
		resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agents")
		return err == nil && slices.ContainsFunc(listFromMap(resp, "agents"), func(a map[string]any) bool {
			return str(a["agent_id"]) == agentID
		})
	}
	if lists(sess.Username) {
		return own
	}
	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces")
	if err != nil {
		return own
	}
	for _, ws := range listFromMap(resp, "workspaces") {
		if slug := str(ws["slug"]); slug != sess.Username && lists(slug) {
			return "/workspaces/" + url.PathEscape(slug) + "/agents/" + id + "#evals"
		}
	}
	return own
}

// handleAgentEvals renders the tab's contents. Its address is for the page that
// holds it, so a visit to it goes there.
//
// GET /workspace/agents/{id}/evals
func (s *server) handleAgentEvals(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	suite, status := s.loadAgentSuite(r, sess, agentID)
	if status != http.StatusOK {
		refuseAgentEvals(w, status)
		return
	}
	if r.Header.Get("HX-Request") == "" {
		http.Redirect(w, r, s.agentEvalsHome(r, sess, agentID), http.StatusSeeOther)
		return
	}
	s.renderFragment(w, "fragment_agent_evals", map[string]any{
		"AgentID": agentID, "Access": agentAccessLines[suite.Access],
		"Editor": editorView(agentID, suite, false),
	})
}

// handleAgentEvalsEditor renders the case editor alone: the saved suite again,
// or with ?example=1 the shipped one, which nothing stores until a save.
//
// GET /workspace/agents/{id}/evals/cases
func (s *server) handleAgentEvalsEditor(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	suite, status := s.loadAgentSuite(r, sess, agentID)
	if status != http.StatusOK {
		refuseAgentEvals(w, status)
		return
	}
	s.renderFragment(w, "fragment_agent_eval_editor", editorView(agentID, suite, r.URL.Query().Get("example") == "1"))
}

// handleAgentEvalsSave saves the suite from the revision the editor started
// from. A refused save answers with a message only, so the form keeps its text.
//
// POST /workspace/agents/{id}/evals
func (s *server) handleAgentEvalsSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	refuse := func(data map[string]any) {
		data["AgentID"] = agentID
		s.renderFragment(w, "fragment_agent_eval_refused", data)
	}
	if err := r.ParseForm(); err != nil {
		refuse(map[string]any{"Error": "Nothing was saved: the form couldn't be read."})
		return
	}
	revision, _ := strconv.Atoi(r.PostFormValue("revision"))
	doc := suiteFromForm(r.PostForm)
	raw, _ := json.Marshal(doc)
	if missing := evalChecksWithoutValue(string(raw)); len(missing) > 0 {
		refuse(map[string]any{"Error": "Nothing was saved. Give each of these checks a value, or remove it:", "CaseErrors": missing})
		return
	}
	req, _ := json.Marshal(map[string]any{"evals": doc, "revision": revision})
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, agentEvalsPath(agentID, ""), req)
	switch {
	case err != nil || status >= 500:
		refuse(map[string]any{"Error": "Nothing was saved: the eval engine couldn't be reached. Your text is still here."})
	case status == http.StatusConflict:
		refuse(map[string]any{"Conflict": true, "Home": s.agentEvalsHome(r, sess, agentID)})
	case status >= 400:
		refuse(map[string]any{"Error": "Nothing was saved: " + evalErrorText(body), "CaseErrors": evalCaseErrors(body)})
	default:
		suite, read := s.loadAgentSuite(r, sess, agentID)
		if read != http.StatusOK {
			refuse(map[string]any{"Error": "Saved, but the suite couldn't be read back. Reload the page."})
			return
		}
		view := editorView(agentID, suite, false)
		view.Saved = true
		// Only a save that went through replaces the form.
		w.Header().Set("HX-Retarget", "#agent-eval-editor")
		w.Header().Set("HX-Reswap", "outerHTML")
		w.Header().Set("HX-Trigger", `{"refreshEstimate":true}`)
		s.renderFragment(w, "fragment_agent_eval_editor", view)
	}
}

type gwAgentEstimatePart struct {
	Model     *gwModel `json:"model"`
	KeySource string   `json:"key_source"`
	AmountUSD *float64 `json:"amount_usd"`
}

// gwAgentEstimate is GET /v1/agents/{id}/evals/estimate.
type gwAgentEstimate struct {
	AmountUSD *float64             `json:"amount_usd"`
	Answers   gwAgentEstimatePart  `json:"answers"`
	Grading   *gwAgentEstimatePart `json:"grading"`
	Payer     string               `json:"payer"`
	Basis     string               `json:"basis"`
	Cases     int                  `json:"cases"`
	Code      string               `json:"estimate_code"`
}

// amountText never shows a missing price as nothing spent.
func (p gwAgentEstimatePart) amountText() string {
	switch {
	case p.Model == nil:
		return "not known"
	case p.AmountUSD == nil:
		return "no price set"
	}
	return usd(*p.AmountUSD)
}

func (s *server) agentEstimateView(r *http.Request, sess *session, agentID string, e gwAgentEstimate) map[string]any {
	view := map[string]any{
		"AgentID": agentID, "Code": e.Code, "Cases": e.Cases, "FromLastRun": e.Basis == "last_run",
		"Answers": e.Answers.amountText(),
	}
	switch {
	case e.AmountUSD != nil:
		view["Amount"] = usd(*e.AmountUSD)
	case e.Answers.Model == nil:
		view["Amount"] = "not known"
	default:
		view["Amount"] = "no price set"
	}
	// Who pays is worded from the keys the platform calls. A Partner's own
	// runtime pays for its answers itself, so only grading has one then.
	keySource := e.Answers.KeySource
	if m := e.Answers.Model; m != nil {
		view["AnswerModel"] = m.String()
	}
	if g := e.Grading; g != nil {
		view["Grading"] = g.amountText()
		if g.Model != nil {
			view["GradingModel"] = g.Model.String()
		}
		if e.Answers.Model == nil {
			keySource = g.KeySource
		} else if g.KeySource != keySource {
			view["GradingPayer"] = payerText(e.Payer, g.KeySource)
		}
	}
	if e.Answers.Model != nil || e.Grading != nil {
		view["Payer"] = payerText(e.Payer, keySource)
		if e.Payer == payerMember {
			// Best-effort: without the policy the note is left out.
			policy, _, _ := s.loadBillingPolicy(r, sess)
			view["SharedEvenly"] = sharedByPolicy(e.Payer, keySource, policy)
		}
	}
	return view
}

// handleAgentEvalsEstimate renders what a run of the saved suite would cost and
// who would pay, with the code its run button sends back.
//
// GET /workspace/agents/{id}/evals/estimate
func (s *server) handleAgentEvalsEstimate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet, agentEvalsPath(agentID, "/estimate"), nil)
	if err == nil && status == http.StatusForbidden {
		refuseAgentEvals(w, status)
		return
	}
	view := map[string]any{"AgentID": agentID}
	var e gwAgentEstimate
	switch {
	case err != nil || status >= 500 || (status == http.StatusOK && json.Unmarshal(body, &e) != nil):
		view["Error"] = "The cost can't be estimated just now."
	case status != http.StatusOK:
		why := strings.TrimPrefix(evalErrorText(body), "The run didn't start. ")
		// The gateway's hint names its API route, which means nothing here.
		why, _, _ = strings.Cut(why, " (save one with ")
		view["Error"] = "No estimate: " + why
	default:
		view = s.agentEstimateView(r, sess, agentID, e)
	}
	s.renderFragment(w, "fragment_agent_eval_estimate", view)
}

// handleAgentEvalsRun starts a run of the saved suite. A refusal says why; one
// for a changed estimate also brings the new estimate.
//
// POST /workspace/agents/{id}/evals/runs
func (s *server) handleAgentEvalsRun(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	say := func(msg string) {
		s.renderFragment(w, "fragment_agent_eval_started", map[string]any{"Error": msg})
	}
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, agentEvalsPath(agentID, "/runs"), estimateCodeBody(r, ""))
	switch {
	case err != nil || status >= 500:
		say("The run didn't start: the eval engine couldn't be reached.")
	case status == http.StatusPreconditionRequired:
		w.Header().Set("HX-Trigger", `{"refreshEstimate":true}`)
		say(estimateNotShown)
	case status >= 400:
		say(evalErrorText(body))
		var refused struct {
			Estimate *gwAgentEstimate `json:"estimate"`
		}
		if status == http.StatusConflict && json.Unmarshal(body, &refused) == nil && refused.Estimate != nil {
			view := s.agentEstimateView(r, sess, agentID, *refused.Estimate)
			view["OOB"] = true
			s.renderFragment(w, "fragment_agent_eval_estimate", view)
		}
	default:
		w.Header().Set("HX-Trigger", `{"refreshRuns":true}`)
		s.renderFragment(w, "fragment_agent_eval_started", map[string]any{})
	}
}

type gwAgentMark struct {
	State   string   `json:"state"`
	Changed []string `json:"changed"`
	Skills  []string `json:"skills"`
	Note    string   `json:"note"`
}

type gwAgentCost struct {
	Status     string   `json:"status"`
	ActualUSD  *float64 `json:"actual_usd"`
	GradingUSD *float64 `json:"grading_usd"`
}

func (c *gwAgentCost) text() string {
	switch {
	case c == nil:
		return "not available"
	case c.Status == "not_known" && c.GradingUSD != nil:
		return "not known (grading: " + usd(*c.GradingUSD) + ")"
	case c.Status == "not_known":
		return "not known"
	}
	return (&gwCost{Status: c.Status, ActualUSD: c.ActualUSD}).text()
}

type gwAgentCase struct {
	CaseID            int    `json:"case_id"`
	Prompt            string `json:"prompt"`
	Output            string `json:"output"`
	Passes            int    `json:"passes"`
	Total             int    `json:"total"`
	Skipped           bool   `json:"skipped"`
	ReachabilityError string `json:"reachability_error"`
	Reason            string `json:"reason"`
}

// Verdict words how the case went.
func (c gwAgentCase) Verdict() string {
	switch {
	case c.Skipped:
		return "not run"
	case c.ReachabilityError == "" && c.Passes == c.Total:
		return "passed"
	}
	return "failed"
}

// gwAgentRun is a run as the list and the single read return it.
type gwAgentRun struct {
	RunID     string `json:"run_id"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	CreatedAt string `json:"created_at"`
	Benchmark *struct {
		Passes int `json:"passes"`
		Total  int `json:"total"`
	} `json:"benchmark"`
	Vendor        string        `json:"vendor"`
	Model         string        `json:"model"`
	Payer         string        `json:"payer"`
	TokenName     string        `json:"token_name"`
	Cost          *gwAgentCost  `json:"cost"`
	AnswerModel   *gwModel      `json:"answer_model"`
	Mark          *gwAgentMark  `json:"mark"`
	GraderWarning string        `json:"grader_warning"`
	Cases         []gwAgentCase `json:"cases"`
}

func (run gwAgentRun) Done() bool {
	return (gwRun{Status: run.Status}).terminal()
}

func (run gwAgentRun) When() string { return evalShortDate(run.CreatedAt) }

func (run gwAgentRun) CostText() string { return run.Cost.text() }

// OutOfDate names what differs from the run, or "".
func (run gwAgentRun) OutOfDate() string {
	if run.Mark == nil || run.Mark.State != "out_of_date" {
		return ""
	}
	parts := make([]string, 0, len(run.Mark.Changed))
	for _, p := range run.Mark.Changed {
		switch {
		case p == "cases":
			p = "test cases"
		case p == "skills" && len(run.Mark.Skills) > 0:
			p += " (" + strings.Join(run.Mark.Skills, ", ") + ")"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ", ")
}

// agentRunRow is one run in the list. Next, when set, is where the row or its
// cost asks again.
type agentRunRow struct {
	AgentID string
	gwAgentRun
	Next string
}

func runRow(agentID string, run gwAgentRun, try int) agentRunRow {
	row := agentRunRow{AgentID: agentID, gwAgentRun: run}
	// A run still going is followed to its end; a cost the ledger doesn't
	// have yet is asked for a bounded number of times.
	if !run.Done() || (run.Cost != nil && run.Cost.Status == "pending" && try < costPollLimit) {
		row.Next = "/workspace/agents/" + url.PathEscape(agentID) + "/evals/runs/" +
			url.PathEscape(run.RunID) + "/row?try=" + strconv.Itoa(try+1)
	}
	return row
}

func (s *server) agentRuns(r *http.Request, sess *session, agentID string) ([]gwAgentRun, error) {
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet, agentEvalsPath(agentID, "/runs"), nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusForbidden {
		return nil, errNotAgentEditor
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("list agent eval runs: status %d", status)
	}
	var runs []gwAgentRun
	return runs, json.Unmarshal(body, &runs)
}

var errNotAgentEditor = errors.New("not an editor of this agent")

// handleAgentEvalsRuns renders the runs, newest first.
//
// GET /workspace/agents/{id}/evals/runs
func (s *server) handleAgentEvalsRuns(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	runs, err := s.agentRuns(r, sess, agentID)
	if errors.Is(err, errNotAgentEditor) {
		refuseAgentEvals(w, http.StatusForbidden)
		return
	}
	if err != nil {
		s.renderFragment(w, "fragment_agent_eval_runs", map[string]any{"Error": "Couldn't load the runs."})
		return
	}
	rows := make([]agentRunRow, 0, len(runs))
	for _, run := range runs {
		rows = append(rows, runRow(agentID, run, 0))
	}
	s.renderFragment(w, "fragment_agent_eval_runs", map[string]any{"Runs": rows})
}

// handleAgentEvalsRunRow renders one run's row again. It reads the list, which
// alone carries the grader warning.
//
// GET /workspace/agents/{id}/evals/runs/{run_id}/row
func (s *server) handleAgentEvalsRunRow(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID, runID := r.PathValue("id"), r.PathValue("run_id")
	try, _ := strconv.Atoi(r.URL.Query().Get("try"))
	runs, err := s.agentRuns(r, sess, agentID)
	if errors.Is(err, errNotAgentEditor) {
		refuseAgentEvals(w, http.StatusForbidden)
		return
	}
	if err != nil {
		// A status htmx doesn't swap: the row stays as it is.
		http.Error(w, "couldn't read the run", http.StatusBadGateway)
		return
	}
	i := slices.IndexFunc(runs, func(run gwAgentRun) bool { return run.RunID == runID })
	if i < 0 {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}
	row := runRow(agentID, runs[i], try)
	fragment := "fragment_agent_eval_run"
	// A finished row may be open, so only its cost is replaced.
	if r.URL.Query().Get("cost") == "1" {
		fragment = "fragment_agent_eval_cost"
	}
	s.renderFragment(w, fragment, row)
}

// handleAgentEvalsRunDetail renders a finished run's cases, cost and mark.
//
// GET /workspace/agents/{id}/evals/runs/{run_id}
func (s *server) handleAgentEvalsRunDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		agentEvalsPath(r.PathValue("id"), "/runs/"+url.PathEscape(r.PathValue("run_id"))), nil)
	if err == nil && status == http.StatusForbidden {
		refuseAgentEvals(w, status)
		return
	}
	var run gwAgentRun
	if err != nil || status != http.StatusOK || json.Unmarshal(body, &run) != nil {
		s.renderFragment(w, "fragment_agent_eval_detail", map[string]any{"Error": "Couldn't load this run. Close it and open it again."})
		return
	}
	s.renderFragment(w, "fragment_agent_eval_detail", map[string]any{"Run": run})
}
