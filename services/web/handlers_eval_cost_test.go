package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const testEstimate = `{"tier":"bronze","amount_usd":0.0052,"answer_model":{"vendor":"anthropic","model":"m1"},` +
	`"payer":"member","key_source":"platform","basis":"length","cases":1,"estimate_code":"code-1"}`

func evalReq(method, target, form string) *http.Request {
	r := ctxReq(method, target, form, map[string]string{"slug": "kai", "id": "sk-1", "target_id": "t1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func sentBody(t *testing.T, gw *fakeCaller, path string) string {
	t.Helper()
	for _, req := range gw.seen {
		if req.method != http.MethodGet && strings.HasPrefix(req.path, path) {
			return string(req.body)
		}
	}
	t.Fatalf("no write to %s", path)
	return ""
}

func TestHandleEvalEstimate(t *testing.T) {
	render := func(t *testing.T, status int, body, policy string) string {
		t.Helper()
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/evals/estimate", status, body)
		reg := newFake().on(http.MethodGet, "/v1/billing/policy", http.StatusOK, policy)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleEvalEstimate(rec, evalReq(http.MethodGet, "/x?tier=bronze", ""))
		return rec.Body.String()
	}
	has := func(t *testing.T, got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("want %q in: %s", w, got)
			}
		}
	}

	t.Run("amount, payer and the code to send", func(t *testing.T) {
		got := render(t, http.StatusOK, testEstimate, `{"method":"usage_proportional"}`)
		has(t, got, `id="estimate-bronze"`, "Estimated cost: $0.0052", "Billed to you", `value="code-1"`)
		if strings.Contains(got, "still shared") || strings.Contains(got, "intersect") {
			t.Errorf("unexpected: %s", got)
		}
	})
	t.Run("an Even collective still shares the spend", func(t *testing.T) {
		has(t, render(t, http.StatusOK, testEstimate, `{"method":"even"}`), "still shared between members")
	})
	t.Run("no price is never shown as zero", func(t *testing.T) {
		got := render(t, http.StatusOK, strings.Replace(testEstimate, "0.0052", "null", 1), `{}`)
		has(t, got, "Estimated cost: no price set")
	})
	t.Run("the collective pays", func(t *testing.T) {
		got := render(t, http.StatusOK, strings.Replace(testEstimate, `"member"`, `"collective"`, 1), `{"method":"even"}`)
		has(t, got, "The collective pays")
		if strings.Contains(got, "Billed to you") || strings.Contains(got, "still shared") {
			t.Errorf("unexpected: %s", got)
		}
	})
	t.Run("no key says why", func(t *testing.T) {
		got := render(t, http.StatusConflict, `{"error":"The run didn't start. There is no working key."}`, `{}`)
		has(t, got, "No estimate: There is no working key.")
	})
}

func TestRunButtonsSendTheEstimateCode(t *testing.T) {
	const changed = `{"error":"The run didn't start. Who pays has changed.","status":"error",` +
		`"detail":"The run didn't start. Who pays has changed.","estimate":` + testEstimate + `}`
	for name, c := range map[string]struct {
		path string
		run  func(*server, http.ResponseWriter, *http.Request)
	}{
		"bronze": {"/v1/skills/sk-1/evals/runs", (*server).handleSkillBronzeRun},
		"silver": {"/v1/skills/sk-1/evals/runs", (*server).handleSilverRunWeb},
		"gold":   {"/v1/skills/sk-1/gold/targets/t1/run", (*server).handleGoldRunTargetWeb},
	} {
		run := func(t *testing.T, status int, body string) (*httptest.ResponseRecorder, *fakeCaller) {
			t.Helper()
			gw := newFake().on(http.MethodPost, c.path, status, body)
			s := newTestServer(t, nil, gw, nil)
			rec := httptest.NewRecorder()
			c.run(s, rec, evalReq(http.MethodPost, "/x", "estimate_code=code-0"))
			return rec, gw
		}
		t.Run(name+" sends the code", func(t *testing.T) {
			_, gw := run(t, http.StatusAccepted, `{}`)
			if got := sentBody(t, gw, c.path); !strings.Contains(got, `"estimate_code":"code-0"`) {
				t.Errorf("sent %s", got)
			}
		})
		t.Run(name+" refused for a changed estimate", func(t *testing.T) {
			rec, _ := run(t, http.StatusConflict, changed)
			got := rec.Body.String()
			if !strings.Contains(got, "Who pays has changed") {
				t.Errorf("no reason: %s", got)
			}
			// The Gold panel is drawn again and asks for its estimates again.
			if name != "gold" && (!strings.Contains(got, `value="code-1"`) || !strings.Contains(got, "hx-swap-oob")) {
				t.Errorf("no new estimate: %s", got)
			}
		})
		t.Run(name+" without a code", func(t *testing.T) {
			rec, _ := run(t, http.StatusPreconditionRequired, `{"error":"x","status":"error","detail":"x"}`)
			if !strings.Contains(rec.Body.String(), "no cost estimate to send") {
				t.Errorf("got %s", rec.Body.String())
			}
		})
	}
}

func TestHandleEvalRunCost(t *testing.T) {
	for name, c := range map[string]struct {
		run, want string
		polls     bool
	}{
		"final":    {`{"payer":"collective","cost":{"status":"final","actual_usd":0.01}}`, "Actual cost: $0.0100", false},
		"pending":  {`{"payer":"member","cost":{"status":"pending"}}`, "Actual cost: pending", true},
		"unpriced": {`{"cost":{"status":"no_price_set"}}`, "Actual cost: no price set", false},
	} {
		t.Run(name, func(t *testing.T) {
			gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/evals/runs/r1", http.StatusOK, c.run)
			s := newTestServer(t, nil, gw, nil)
			r := ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "sk-1", "run_id": "r1"})
			rec := httptest.NewRecorder()
			s.handleEvalRunCost(rec, r)
			got := rec.Body.String()
			if !strings.Contains(got, c.want) || strings.Contains(got, "hx-get") != c.polls {
				t.Errorf("got %s", got)
			}
		})
	}
}

func TestHandleEvalPayerUpdate(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusOK:        "/admin?ok=eval_payer_saved#cost-policy",
		http.StatusForbidden: "/admin?err=eval_payer_forbidden#cost-policy",
	} {
		gw := newFake().on(http.MethodPut, "/v1/evals/settings", status, `{}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleEvalPayerUpdate(rec, evalReq(http.MethodPost, "/admin/eval-payer", "eval_payer=collective"))
		if got := rec.Header().Get("Location"); got != want {
			t.Errorf("%d: redirect to %q, want %q", status, got, want)
		}
		if got := sentBody(t, gw, "/v1/evals/settings"); got != `{"eval_payer":"collective"}` {
			t.Errorf("sent %s", got)
		}
	}
}

// wantIn fails for each string the rendered page lacks.
func wantIn(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("want %q in: %s", w, got)
		}
	}
}

// includedBy is the element id the button posting to path sends along.
func includedBy(t *testing.T, html, path string) string {
	t.Helper()
	for _, button := range regexp.MustCompile(`(?s)<button[^>]*>`).FindAllString(html, -1) {
		if !strings.Contains(button, `hx-post="`+path+`"`) {
			continue
		}
		m := regexp.MustCompile(`hx-include="#([^"]+)"`).FindStringSubmatch(button)
		if m == nil {
			t.Fatalf("the button for %s sends no estimate: %s", path, button)
		}
		return m[1]
	}
	t.Fatalf("no button posts to %s", path)
	return ""
}

// Each run button sends the block that holds its own estimate's code. A start
// with no code is refused, so a lost hx-include stops the button for everybody.
func TestRunButtonsIncludeTheirEstimate(t *testing.T) {
	gw := newFake().
		on(http.MethodGet, "/v1/skills/sk-1/evals", http.StatusOK, `{"evals":{"evals":[{"prompt":"p"}]}}`).
		on(http.MethodGet, "/v1/skills/sk-1/evals/runs", http.StatusOK, `[]`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK,
			`{"enrollment":{"cadence_days":7},"targets":[{"id":"t1","vendor":"anthropic","model":"m1"}]}`).
		on(http.MethodPost, "/v1/skills/sk-1/evals/runs", http.StatusBadRequest, `{"preflight_hints":["vague"]}`)
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"name":"s","grade":"silver"}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleSkillEditorEdit(rec, ctxReq(http.MethodGet, "/x", "",
		map[string]string{"slug": "kai", "plugin_id": "p1", "skill_id": "sk-1"}))
	page := rec.Body.String()

	rec = httptest.NewRecorder()
	s.handleSilverRunWeb(rec, evalReq(http.MethodPost, "/x", "estimate_code=code-0"))
	precheck := rec.Body.String()

	const base = "/workspaces/kai/skills/sk-1/"
	for name, c := range map[string]struct{ html, path, want string }{
		"Run Bronze": {page, base + "bronze", "estimate-bronze"},
		"Run Silver": {page, base + "silver", "estimate-silver"},
		"Run anyway": {precheck, base + "silver?bypass=1", "estimate-silver"},
		"Run now":    {page, base + "gold/targets/t1/run", "estimate-gold-t1"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := includedBy(t, c.html, c.path); got != c.want {
				t.Errorf("includes #%s, want #%s", got, c.want)
			}
			wantIn(t, page, `id="`+c.want+`"`)
		})
	}
}

// Saving the evals changes the estimate, so the page asks for it again.
func TestSavingEvalsRefreshesTheEstimate(t *testing.T) {
	gw := newFake().on(http.MethodPut, "/v1/skills/sk-1/evals", http.StatusOK, `{"case_count":1}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleSkillEvalsSave(rec, evalReq(http.MethodPost, "/x", `evals={"evals":[]}`))
	if got := rec.Header().Get("HX-Trigger"); !strings.Contains(got, "refreshEstimate") {
		t.Errorf("HX-Trigger = %q", got)
	}

	rec = httptest.NewRecorder()
	s.renderFragment(rec, "fragment_eval_estimate", map[string]any{"Key": "silver", "URL": "/x"})
	wantIn(t, rec.Body.String(), "refreshEstimate from:body")
}

func TestActualCostIsShown(t *testing.T) {
	const run = `{"run_id":"r1","kind":"silver","status":"passed","payer":"member","cost":{"status":"final","actual_usd":0.0123}}`
	path := map[string]string{"slug": "kai", "id": "sk-1", "run_id": "r1"}

	t.Run("on the Bronze result", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/skills/sk-1/evals/runs", http.StatusOK, `{"status":"passed","eval_id":"r1"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleSkillBronzeRun(rec, evalReq(http.MethodPost, "/x", "estimate_code=code-0"))
		wantIn(t, rec.Body.String(), `hx-get="/workspaces/kai/skills/sk-1/eval-runs/r1/cost" hx-trigger="load"`)
	})
	t.Run("on the Silver scorecard", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/evals/runs/r1", http.StatusOK, run)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleSilverPoll(rec, ctxReq(http.MethodGet, "/x", "", path))
		wantIn(t, rec.Body.String(), "Actual cost: $0.0123", "billed to the member who ran it")
	})
	t.Run("in Eval history", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/evals/runs", http.StatusOK, "["+run+"]")
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleEvalHistory(rec, ctxReq(http.MethodGet, "/x", "", path))
		wantIn(t, rec.Body.String(), "<th>Cost</th>", "<td>$0.0123</td>")
	})
}

// The page asks again for a missing cost only up to a limit, then says where
// it stands.
func TestRunCostStopsAsking(t *testing.T) {
	render := func(run string, try int) string {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/evals/runs/r1", http.StatusOK, run)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleEvalRunCost(rec, ctxReq(http.MethodGet, "/x?try="+strconv.Itoa(try), "",
			map[string]string{"slug": "kai", "id": "sk-1", "run_id": "r1"}))
		return rec.Body.String()
	}
	for name, c := range map[string]struct{ run, last string }{
		"the ledger still misses a call": {`{"cost":{"status":"pending"}}`, "Actual cost: pending"},
		"the cost can't be read":         {`{}`, "Actual cost: not available"},
	} {
		t.Run(name, func(t *testing.T) {
			wantIn(t, render(c.run, costPollLimit-1), "Actual cost: pending", "try="+strconv.Itoa(costPollLimit))
			got := render(c.run, costPollLimit)
			wantIn(t, got, c.last)
			if strings.Contains(got, "hx-get") {
				t.Errorf("still asking: %s", got)
			}
		})
	}
}

// Own-key spend is shared only when the policy re-bills it, and the page says
// whose key pays.
func TestOwnKeyRun(t *testing.T) {
	even := BillingPolicy{Method: "even"}
	if sharedByPolicy(payerMember, "partner", even) {
		t.Error("own-key spend is not billed, so not shared")
	}
	even.PartnerKeyMarkup = 0.1
	if !sharedByPolicy(payerMember, "partner", even) {
		t.Error("re-billed own-key spend is shared when the Method is Even")
	}
	wantIn(t, payerText(payerMember, "partner"), "You pay: the run uses your own API key.")
}

func TestEvalPayerOnAdminAndCosts(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/evals/settings", http.StatusOK, `{"eval_payer":"member"}`)

	rec := httptest.NewRecorder()
	newTestServer(t, fullAdminReg(), gw, nil).handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	wantIn(t, rec.Body.String(), `action="/admin/eval-payer"`, "No spending cap exists yet.")

	rec = httptest.NewRecorder()
	newTestServer(t, nil, gw, nil).handleCosts(rec, ctxReq(http.MethodGet, "/costs", "", nil))
	got := rec.Body.String()
	wantIn(t, got, "<strong>Eval runs</strong> · who pays", "<strong>The member who starts</strong>")
	if strings.Contains(got, "/admin/eval-payer") || strings.Contains(got, `name="eval_payer"`) {
		t.Error("the card on Costs must be read-only")
	}
}
