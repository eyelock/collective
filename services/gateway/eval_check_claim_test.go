package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A contains or exact_match check with nothing to look for is not a test, so a
// suite that holds one is refused when it is saved.
func TestHandlePutEvals_CheckNeedsAClaim(t *testing.T) {
	put := func(check string) (*httptest.ResponseRecorder, *fakeSilverStore) {
		st := &fakeSilverStore{saveOK: true}
		s := silverServer(st, &fakeEvalJobs{})
		rec := httptest.NewRecorder()
		s.handlePutEvals(rec, silverReq(http.MethodPut, "/v1/skills/"+vUUID+"/evals",
			`{"evals":{"evals":[{"id":7,"prompt":"hi","checks":[`+check+`]}]}}`, vUUID))
		return rec, st
	}
	refused := map[string]string{
		"contains, no claim":                `{"type":"contains"}`,
		"contains, empty claim":             `{"type":"contains","claim":""}`,
		"contains, blank claim":             `{"type":"contains","claim":"  \t"}`,
		"contains, claim under another key": `{"type":"contains","value":"ZEBRA"}`,
		"exact_match, no claim":             `{"type":"exact_match"}`,
		"exact_match, blank claim":          `{"type":"exact_match","claim":" "}`,
		"a good check beside a bad one":     `{"type":"no_error"},{"type":"contains"}`,
	}
	for name, check := range refused {
		t.Run("refused: "+name, func(t *testing.T) {
			rec, st := put(check)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("HTTP %d, want 400", rec.Code)
			}
			if len(st.savedRaw) != 0 {
				t.Errorf("saved a suite with an empty check: %s", st.savedRaw)
			}
			if body := rec.Body.String(); !strings.Contains(body, "case_errors") || !strings.Contains(body, `"case_id":7`) {
				t.Errorf("the reply does not name the case: %s", body)
			}
		})
	}
	saved := map[string]string{
		"contains with a claim":    `{"type":"contains","claim":"ZEBRA"}`,
		"exact_match with a claim": `{"type":"exact_match","claim":"ZEBRA"}`,
		"no_error needs none":      `{"type":"no_error"}`,
		"json_valid needs none":    `{"type":"json_valid"}`,
	}
	for name, check := range saved {
		t.Run("saved: "+name, func(t *testing.T) {
			if rec, _ := put(check); rec.Code != http.StatusOK {
				t.Errorf("HTTP %d, want 200: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// A suite stored before the rule existed can still hold an empty check. A
// routing sweep over it must not pass, and must still end.
func TestRoutingSweep_StoredSuiteWithEmptyCheckEnds(t *testing.T) {
	st := &fakeSilverStore{
		evals:   json.RawMessage(`{"evals":[{"id":1,"prompt":"hi","checks":[{"type":"contains"}]}]}`),
		evalsOK: true,
	}
	rc := &fakeRoutingCandidateStore{sweepTotal: 1, stateFound: true}
	s := silverServer(st, &fakeEvalJobs{})
	s.routingCandidates = rc
	s.skillRouting = fakeSkillRoutingStore{}
	s.evalLoader = fakeEvalLoader{ok: true, data: evalSkillData{
		ID: vUUID, Name: "greeter", Body: "Be warm.", RuntimeMode: "sovereign",
		Frontmatter: json.RawMessage(`{"description":"greets people"}`),
		Evals:       st.evals, ContentHash: failTestHash,
	}}
	if err := s.runSilver(context.Background(), SilverEvalArgs{
		RunID: "run-1", SkillID: vUUID, CollectiveID: "c-uuid", CollectiveSlug: "c0",
		CallerID: vCaller, AppliedThreshold: 0.6, RunKind: "routing", RoutingCandidateID: "cand-1",
		TargetVendor: "anthropic", TargetModel: "claude-haiku-4-5",
	}); err != nil {
		t.Fatalf("runSilver: %v", err)
	}
	if len(st.completed) != 1 || st.completed[0].status == "passed" {
		t.Errorf("a suite with an empty check must not pass: %+v", st.completed)
	}
	if rc.sweepDone != 1 || rc.statusSet != "dismissed" {
		t.Errorf("the sweep did not end: runs done %d, status set to %q", rc.sweepDone, rc.statusSet)
	}
}
