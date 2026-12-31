// What an eval run costs and who pays for it (ADR-0156 §4): the estimate shown
// beside each run button, the actual cost after a run, and the collective's eval
// payer setting. The gateway owns the numbers and the rules; this file only
// words them.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// gwEstimate mirrors the gateway's skillEvalEstimate.
type gwEstimate struct {
	Tier         string   `json:"tier"`
	AmountUSD    *float64 `json:"amount_usd"`
	AnswerModel  gwModel  `json:"answer_model"`
	GradingModel *gwModel `json:"grading_model"`
	Payer        string   `json:"payer"`
	KeySource    string   `json:"key_source"`
	Basis        string   `json:"basis"`
	Cases        int      `json:"cases"`
	Code         string   `json:"estimate_code"`
}

type gwModel struct {
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
}

func (m gwModel) String() string { return m.Vendor + "/" + m.Model }

// gwCost mirrors the gateway's evalRunCost.
type gwCost struct {
	Status    string   `json:"status"` // final | pending | no_price_set | not_recorded
	ActualUSD *float64 `json:"actual_usd"`
}

const (
	payerCollective = "collective"
	payerMember     = "member"

	// How often, and how long, the page asks again for a cost the usage ledger
	// doesn't have in full yet.
	costPollLimit = 30
)

// usd shows an amount to four places: a run often costs less than a cent.
func usd(v float64) string {
	if v > 0 && v < 0.0001 {
		return "under $0.0001"
	}
	return fmt.Sprintf("$%.4f", v)
}

func (c *gwCost) text() string {
	switch {
	case c == nil:
		return ""
	case c.Status == "final" && c.ActualUSD != nil:
		return usd(*c.ActualUSD)
	case c.Status == "no_price_set":
		return "no price set"
	case c.Status == "pending":
		return "pending"
	}
	return "not recorded"
}

// payerText says who pays for a run that has not started, from the estimate.
func payerText(payer, keySource string) string {
	if payer == payerCollective {
		key := "the collective's key"
		if keySource == "platform" {
			key = "the platform's key"
		}
		return "The collective pays, shared evenly between members. The run uses " + key + ", never your own."
	}
	switch keySource {
	case "partner":
		return "You pay: the run uses your own API key."
	case "collective":
		return "Billed to you. The run uses the collective's key."
	}
	return "Billed to you. The run uses the platform's key."
}

// sharedByPolicy reports whether a run billed to the member is still shared
// between members: the Even method splits everything billed, and own-key spend
// only when the policy re-bills it.
func sharedByPolicy(payer, keySource string, p BillingPolicy) bool {
	return payer == payerMember && p.Method == "even" &&
		(keySource != "partner" || p.PartnerKeyMarkup > 0)
}

func estimateKey(tier, targetID string) string {
	if tier == "gold" {
		return "gold-" + targetID
	}
	return tier
}

func estimatePath(slug, skillID, tier, targetID string) string {
	p := "/workspaces/" + url.PathEscape(slug) + "/skills/" + url.PathEscape(skillID) +
		"/eval-estimate?tier=" + url.QueryEscape(tier)
	if targetID != "" {
		p += "&target_id=" + url.QueryEscape(targetID)
	}
	return p
}

// estimateView words one estimate for fragment_eval_estimate.
func (s *server) estimateView(r *http.Request, sess *session, slug, skillID, targetID string, e gwEstimate) map[string]any {
	view := map[string]any{
		"Key": estimateKey(e.Tier, targetID), "URL": estimatePath(slug, skillID, e.Tier, targetID),
		"Code": e.Code, "Payer": payerText(e.Payer, e.KeySource),
		"AnswerModel": e.AnswerModel.String(), "FromLastRun": e.Basis == "last_run",
	}
	if e.AmountUSD != nil {
		view["Amount"] = usd(*e.AmountUSD)
	}
	if e.GradingModel != nil {
		view["GradingModel"] = e.GradingModel.String()
		view["Cases"] = e.Cases
	}
	if e.Payer == payerMember {
		// Best-effort: without the policy the note is left out.
		policy, _, _ := s.loadBillingPolicy(r, sess)
		view["SharedEvenly"] = sharedByPolicy(e.Payer, e.KeySource, policy)
	}
	return view
}

// handleEvalEstimate renders the cost and payer of a run that hasn't started,
// with the code its run button sends back.
//
// GET /workspaces/{slug}/skills/{id}/eval-estimate?tier=&target_id=
func (s *server) handleEvalEstimate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug, skillID := r.PathValue("slug"), r.PathValue("id")
	tier, targetID := r.URL.Query().Get("tier"), r.URL.Query().Get("target_id")
	q := url.Values{"tier": {tier}}
	if targetID != "" {
		q.Set("target_id", targetID)
	}
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals/estimate?"+q.Encode(), nil)
	view := map[string]any{"Key": estimateKey(tier, targetID), "URL": estimatePath(slug, skillID, tier, targetID)}
	var e gwEstimate
	switch {
	case err != nil || status >= 500 || (status == http.StatusOK && json.Unmarshal(body, &e) != nil):
		view["Error"] = "The cost can't be estimated just now."
	case status != http.StatusOK:
		why := strings.TrimPrefix(evalErrorText(body), "The run didn't start. ")
		view["Error"] = "No estimate: " + why
	default:
		view = s.estimateView(r, sess, slug, skillID, targetID, e)
	}
	s.renderFragment(w, "fragment_eval_estimate", view)
}

// estimateCodeBody is the run request the gateway takes: the tier, when the
// route needs one, and the code of the estimate the page showed.
func estimateCodeBody(r *http.Request, tier string) []byte {
	body := map[string]string{"estimate_code": r.FormValue("estimate_code")}
	if tier != "" {
		body["tier"] = tier
	}
	b, _ := json.Marshal(body)
	return b
}

// estimateNotShown is the page's wording for a start that carried no code: the
// run button was used before the estimate arrived, or no estimate could be made.
const estimateNotShown = "The run didn't start: the page had no cost estimate to send. Check the estimate and run again."

// changedEstimate is the new estimate a refused start answers with.
func changedEstimate(status int, body []byte) (gwEstimate, bool) {
	var refused struct {
		Estimate *gwEstimate `json:"estimate"`
	}
	if status != http.StatusConflict || json.Unmarshal(body, &refused) != nil || refused.Estimate == nil {
		return gwEstimate{}, false
	}
	return *refused.Estimate, true
}

// swapEstimate adds the new estimate to a refused start's answer, out of band,
// so the run button sends the new code from then on.
func (s *server) swapEstimate(w http.ResponseWriter, r *http.Request, sess *session, e gwEstimate) {
	view := s.estimateView(r, sess, r.PathValue("slug"), r.PathValue("id"), "", e)
	view["OOB"] = true
	s.renderFragment(w, "fragment_eval_estimate", view)
}

// runCostView words what a finished run cost.
func runCostView(slug, skillID, runID, payer string, c *gwCost, try int) map[string]any {
	view := map[string]any{"Cost": c.text()}
	switch payer {
	case payerCollective:
		view["PaidBy"] = "paid by the collective"
	case payerMember:
		view["PaidBy"] = "billed to the member who ran it"
	}
	switch {
	case (c == nil || c.Status == "pending") && try < costPollLimit:
		view["Cost"] = "pending"
		view["Next"] = "/workspaces/" + url.PathEscape(slug) + "/skills/" + url.PathEscape(skillID) +
			"/eval-runs/" + url.PathEscape(runID) + "/cost?try=" + strconv.Itoa(try+1)
	case c == nil:
		// The gateway leaves the cost out when it can't read the ledger.
		view["Cost"] = "not available"
	}
	return view
}

// handleEvalRunCost renders one run's actual cost, asking again while the usage
// ledger still misses a call.
//
// GET /workspaces/{slug}/skills/{id}/eval-runs/{run_id}/cost
func (s *server) handleEvalRunCost(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug, skillID, runID := r.PathValue("slug"), r.PathValue("id"), r.PathValue("run_id")
	try, _ := strconv.Atoi(r.URL.Query().Get("try"))
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet,
		"/v1/skills/"+url.PathEscape(skillID)+"/evals/runs/"+url.PathEscape(runID), nil)
	var run gwRun
	if err != nil || status >= 400 || json.Unmarshal(body, &run) != nil {
		s.renderFragment(w, "fragment_run_cost", map[string]any{"Cost": "not available"})
		return
	}
	view := runCostView(slug, skillID, runID, run.Payer, run.Cost, try)
	if view["Next"] == nil {
		// The history table's cost column is out of date until it reloads.
		w.Header().Set("HX-Trigger", `{"refreshHistory":true}`)
	}
	s.renderFragment(w, "fragment_run_cost", view)
}

// evalPayerSetting reads who pays for eval runs; "" when it can't be read.
func (s *server) evalPayerSetting(r *http.Request, sess *session) string {
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet, "/v1/evals/settings", nil)
	if err != nil || status != http.StatusOK {
		return ""
	}
	var set struct {
		EvalPayer string `json:"eval_payer"`
	}
	_ = json.Unmarshal(body, &set)
	return set.EvalPayer
}

// handleEvalPayerUpdate saves the setting from Collective admin → Cost policy.
// The gateway enforces billing:configure; this reflects its answer.
//
// POST /admin/eval-payer
func (s *server) handleEvalPayerUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	req, _ := json.Marshal(map[string]string{"eval_payer": r.FormValue("eval_payer")})
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/evals/settings", req)
	code := "err=eval_payer_failed"
	switch {
	case err != nil:
		code = "err=eval_payer_unreachable"
	case status == http.StatusOK:
		code = "ok=eval_payer_saved"
	case status == http.StatusForbidden:
		code = "err=eval_payer_forbidden"
	}
	http.Redirect(w, r, "/admin?"+code+"#cost-policy", http.StatusSeeOther)
}
