package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

const (
	testAgentSuitePath = "/v1/agents/ag-1/evals"
	testAgentSuite     = `{"evals":{"evals":[{"id":3,"prompt":"Say hello","assertions":["It greets"],` +
		`"checks":[{"type":"contains","claim":"hello"}]}]},"revision":2,"max_cases":20,"access":"nobody"}`
	testAgentEstimate = `{"amount_usd":null,"price_status":"no_price_set",` +
		`"answers":{"model":{"vendor":"anthropic","model":"m1"},"key_source":"platform","amount_usd":null,"price_status":"no_price_set"},` +
		`"grading":{"model":{"vendor":"anthropic","model":"m2"},"key_source":"platform","amount_usd":0.002,"price_status":"estimated"},` +
		`"payer":"member","basis":"length","cases":1,"estimate_code":"code-9"}`
)

func agentEvalReq(method, form string) *http.Request {
	r := ctxReq(method, "/x", form, map[string]string{"id": "ag-1", "run_id": "r-1"})
	r.Header.Set("HX-Request", "true")
	return r
}

func serveAgentEvals(t *testing.T, gw *fakeCaller, h func(*server) http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	h(s)(rec, r)
	return rec
}

func TestAgentEvalsAddressRefusesANonEditor(t *testing.T) {
	const denied = `{"error":"access denied"}`
	gw := newFake().on(http.MethodGet, testAgentSuitePath, http.StatusForbidden, denied).
		on(http.MethodGet, testAgentSuitePath+"/estimate", http.StatusForbidden, denied).
		on(http.MethodGet, testAgentSuitePath+"/runs", http.StatusForbidden, denied).
		on(http.MethodGet, testAgentSuitePath+"/runs/r-1", http.StatusForbidden, denied)
	for name, h := range map[string]func(*server) http.HandlerFunc{
		"tab":      func(s *server) http.HandlerFunc { return s.handleAgentEvals },
		"editor":   func(s *server) http.HandlerFunc { return s.handleAgentEvalsEditor },
		"estimate": func(s *server) http.HandlerFunc { return s.handleAgentEvalsEstimate },
		"runs":     func(s *server) http.HandlerFunc { return s.handleAgentEvalsRuns },
		"row":      func(s *server) http.HandlerFunc { return s.handleAgentEvalsRunRow },
		"detail":   func(s *server) http.HandlerFunc { return s.handleAgentEvalsRunDetail },
	} {
		rec := serveAgentEvals(t, gw, h, agentEvalReq(http.MethodGet, ""))
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "<form") {
			t.Errorf("%s: code %d body %s", name, rec.Code, rec.Body.String())
		}
	}
}

func TestAgentDetailShowsTheEvalsTabOnlyToAnEditor(t *testing.T) {
	for status, want := range map[int]bool{http.StatusOK: true, http.StatusForbidden: false} {
		gw := newFake().on(http.MethodGet, testAgentSuitePath, status, testAgentSuite)
		reg := newFake().on(http.MethodGet, "/v1/workspaces/kai/agents", http.StatusOK,
			`{"agents":[{"agent_id":"ag-1","name":"helper","owner_username":"kai"}]}`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "ag-1"}))
		if got := strings.Contains(rec.Body.String(), `id="agent-tab-evals"`); got != want {
			t.Errorf("status %d: tab shown = %v, want %v", status, got, want)
		}
	}
}

func TestAgentEvalsTab(t *testing.T) {
	gw := newFake().on(http.MethodGet, testAgentSuitePath, http.StatusOK, testAgentSuite)
	tab := func(s *server) http.HandlerFunc { return s.handleAgentEvals }

	got := serveAgentEvals(t, gw, tab, agentEvalReq(http.MethodGet, "")).Body.String()
	wantIn(t, got, "No other member can ask this agent today.", "Say hello", `value="It greets"`,
		`value="hello"`, `name="revision" value="2"`, "Case 1 (id 3)")

	plain := ctxReq(http.MethodGet, "/x", "", map[string]string{"id": "ag-1"})
	rec := serveAgentEvals(t, gw, tab, plain)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/workspace/agents/ag-1#evals" {
		t.Errorf("a visit: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestAgentEvalsStartFromTheExample(t *testing.T) {
	gw := newFake().on(http.MethodGet, testAgentSuitePath, http.StatusOK,
		`{"evals":null,"revision":0,"max_cases":20,"example":{"evals":[{"id":1,"prompt":"Shipped case","assertions":["ok"]}]}}`)
	editor := func(s *server) http.HandlerFunc { return s.handleAgentEvalsEditor }

	got := serveAgentEvals(t, gw, editor, agentEvalReq(http.MethodGet, "")).Body.String()
	wantIn(t, got, "Start from the example")
	if strings.Contains(got, "Shipped case") {
		t.Error("the example is loaded only when asked for")
	}
	r := agentEvalReq(http.MethodGet, "")
	r.URL.RawQuery = "example=1"
	wantIn(t, serveAgentEvals(t, gw, editor, r).Body.String(), "Shipped case", "Nothing is saved until you save it")
}

func TestSuiteFromForm(t *testing.T) {
	doc := suiteFromForm(url.Values{
		"case":         {"n1", "c0"},
		"prompt.n1":    {" new "},
		"id.c0":        {"7"},
		"prompt.c0":    {"old"},
		"files.c0":     {"a.txt\r\nb.txt"},
		"assertion.c0": {"one, with a comma", " "},
		"check.n1":     {"no_error", "contains"},
		"claim.n1":     {"", "hi"},
	})
	if len(doc.Evals) != 2 || doc.Evals[0].ID != 8 || doc.Evals[0].Prompt != "new" || doc.Evals[1].ID != 7 {
		t.Fatalf("cases: %+v", doc.Evals)
	}
	if c := doc.Evals[0].Checks; len(c) != 2 || c[1].Claim != "hi" {
		t.Errorf("checks: %+v", c)
	}
	if c := doc.Evals[1]; len(c.Assertions) != 1 || len(c.Files) != 2 {
		t.Errorf("kept case: %+v", c)
	}
}

// A web save must not change the file names of a suite stored through the API.
func TestAgentEvalsFileNamesRoundTrip(t *testing.T) {
	want := []string{"data/my report.csv", "notes.txt"}
	view := editorView("ag-1", gwAgentSuite{Evals: &agentSuiteDoc{Evals: []agentSuiteCase{{ID: 1, Files: want}}}}, false)
	gw := newFake().on(http.MethodGet, testAgentSuitePath, http.StatusOK,
		`{"evals":{"evals":[{"id":1,"prompt":"p","files":["data/my report.csv","notes.txt"]}]},"revision":1}`)
	got := serveAgentEvals(t, gw, func(s *server) http.HandlerFunc { return s.handleAgentEvalsEditor },
		agentEvalReq(http.MethodGet, "")).Body.String()
	wantIn(t, got, `name="files.c0" value="`+view.Cases[0].Files+`"`)

	// The browser posts the field's line breaks as CRLF.
	posted := strings.ReplaceAll(view.Cases[0].Files, "\n", "\r\n")
	doc := suiteFromForm(url.Values{"case": {"c0"}, "files.c0": {posted}})
	if !slices.Equal(doc.Evals[0].Files, want) {
		t.Errorf("files: %q", doc.Evals[0].Files)
	}
}

// The evals are on a different page for each kind of editor, and both the save
// conflict's link and a visit to the tab's address must reach it.
func TestAgentEvalsReachTheEditorsPage(t *testing.T) {
	const (
		listed = `{"agents":[{"agent_id":"ag-1"}]}`
		none   = `{"agents":[]}`
	)
	for name, tc := range map[string]struct{ scope, own, team, want string }{
		"owner":              {"partner", listed, none, "/workspace/agents/ag-1#evals"},
		"workspace co-admin": {"partner", none, listed, "/workspaces/team/agents/ag-1#evals"},
		"collective agent":   {"collective", none, none, "/admin/agents/ag-1#evals"},
	} {
		t.Run(name, func(t *testing.T) {
			reg := newFake().
				on(http.MethodGet, "/v1/agents/ag-1", http.StatusOK, `{"owner_scope":"`+tc.scope+`"}`).
				on(http.MethodGet, "/v1/workspaces", http.StatusOK, `{"workspaces":[{"slug":"team"}]}`).
				on(http.MethodGet, "/v1/workspaces/"+testSession().Username+"/agents", http.StatusOK, tc.own).
				on(http.MethodGet, "/v1/workspaces/team/agents", http.StatusOK, tc.team)
			gw := newFake().on(http.MethodGet, testAgentSuitePath, http.StatusOK, testAgentSuite).
				on(http.MethodPut, testAgentSuitePath, http.StatusConflict, `{"error":"changed"}`)
			s := newTestServer(t, reg, gw, nil)

			rec := httptest.NewRecorder()
			s.handleAgentEvalsSave(rec, agentEvalReq(http.MethodPost, "revision=1"))
			wantIn(t, rec.Body.String(), `href="`+tc.want+`"`)

			rec = httptest.NewRecorder()
			s.handleAgentEvals(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"id": "ag-1"}))
			if got := rec.Header().Get("Location"); got != tc.want {
				t.Errorf("a visit goes to %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAgentEvalsSave(t *testing.T) {
	form := url.Values{"revision": {"2"}, "case": {"c0"}, "id.c0": {"3"}, "prompt.c0": {"Say hello"}, "assertion.c0": {"It greets"}}.Encode()
	save := func(s *server) http.HandlerFunc { return s.handleAgentEvalsSave }

	t.Run("saved: the form is replaced, with the new revision", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, testAgentSuitePath, http.StatusOK, testAgentSuite).
			on(http.MethodPut, testAgentSuitePath, http.StatusOK, `{"revision":3}`)
		rec := serveAgentEvals(t, gw, save, agentEvalReq(http.MethodPost, form))
		if rec.Header().Get("HX-Retarget") != "#agent-eval-editor" {
			t.Errorf("retarget: %q", rec.Header().Get("HX-Retarget"))
		}
		wantIn(t, sentBody(t, gw, testAgentSuitePath), `"revision":2`, `"id":3`, `"It greets"`)
	})
	t.Run("another editor first: says so and leaves the form", func(t *testing.T) {
		gw := newFake().on(http.MethodPut, testAgentSuitePath, http.StatusConflict, `{"error":"changed"}`)
		rec := serveAgentEvals(t, gw, save, agentEvalReq(http.MethodPost, form))
		wantIn(t, rec.Body.String(), "another editor saved these cases first", "Your text is still here")
		if rec.Header().Get("HX-Retarget") != "" || strings.Contains(rec.Body.String(), "<form") {
			t.Errorf("the form must not be replaced: %s", rec.Body.String())
		}
	})
	t.Run("a check with no value is not sent", func(t *testing.T) {
		gw := newFake()
		bad := form + "&check.c0=contains&claim.c0="
		wantIn(t, serveAgentEvals(t, gw, save, agentEvalReq(http.MethodPost, bad)).Body.String(), "contains needs a value")
		if len(gw.seen) != 0 {
			t.Errorf("sent: %+v", gw.seen)
		}
	})
}

func TestAgentEvalsEstimateAndRun(t *testing.T) {
	t.Run("a missing price is never zero, and the grading still shows", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, testAgentSuitePath+"/estimate", http.StatusOK, testAgentEstimate)
		got := serveAgentEvals(t, gw, func(s *server) http.HandlerFunc { return s.handleAgentEvalsEstimate },
			agentEvalReq(http.MethodGet, "")).Body.String()
		wantIn(t, got, "Estimated cost: no price set", "Grading: $0.0020", "Billed to you", `value="code-9"`)
	})
	run := func(s *server) http.HandlerFunc { return s.handleAgentEvalsRun }
	t.Run("sends the code", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, testAgentSuitePath+"/runs", http.StatusAccepted, `{"run_id":"r-1"}`)
		rec := serveAgentEvals(t, gw, run, agentEvalReq(http.MethodPost, "estimate_code=code-9"))
		wantIn(t, sentBody(t, gw, testAgentSuitePath+"/runs"), `"estimate_code":"code-9"`)
		wantIn(t, rec.Header().Get("HX-Trigger"), "refreshRuns")
	})
	t.Run("a changed estimate brings the new one", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, testAgentSuitePath+"/runs", http.StatusConflict,
			`{"error":"Who pays has changed.","estimate":`+testAgentEstimate+`}`)
		got := serveAgentEvals(t, gw, run, agentEvalReq(http.MethodPost, "estimate_code=old")).Body.String()
		wantIn(t, got, "Who pays has changed.", `hx-swap-oob="true"`, `value="code-9"`)
	})
}

func TestAgentEvalsRuns(t *testing.T) {
	runs := `[{"run_id":"r-2","status":"running","created_at":"2027-01-01T10:00:00Z"},` +
		`{"run_id":"r-1","status":"failed","created_at":"2027-01-01T09:00:00Z","benchmark":{"passes":1,"total":2},` +
		`"cost":{"status":"no_price_set"},"mark":{"state":"out_of_date","changed":["prompt","skills","cases"],"skills":["tone"]}}]`
	gw := newFake().on(http.MethodGet, testAgentSuitePath+"/runs", http.StatusOK, runs)
	got := serveAgentEvals(t, gw, func(s *server) http.HandlerFunc { return s.handleAgentEvalsRuns },
		agentEvalReq(http.MethodGet, "")).Body.String()
	wantIn(t, got, "1 of 2 passed", "Cost: no price set", "out of date: prompt, skills (tone), test cases",
		"/evals/runs/r-2/row?try=1")
	if strings.Index(got, "agent-run-r-2") > strings.Index(got, "agent-run-r-1") {
		t.Error("newest first")
	}

	detail := `{"run_id":"r-1","status":"failed","payer":"member","cost":{"status":"final","actual_usd":0.01},` +
		`"mark":{"state":"out_of_date","changed":["model"]},"cases":[{"case_id":1,"prompt":"Say hello",` +
		`"output":"Good day","passes":0,"total":1,"reason":"assertion not met: It greets"}]}`
	gw = newFake().on(http.MethodGet, testAgentSuitePath+"/runs/r-1", http.StatusOK, detail)
	got = serveAgentEvals(t, gw, func(s *server) http.HandlerFunc { return s.handleAgentEvalsRunDetail },
		agentEvalReq(http.MethodGet, "")).Body.String()
	wantIn(t, got, "Good day", "failed", "assertion not met: It greets", "$0.0100", "Out of date: model")
}
