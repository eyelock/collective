package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

const (
	accessSkill     = "11111111-1111-1111-1111-111111111111"
	accessWorkspace = "22222222-2222-2222-2222-222222222222"
	accessChild     = "33333333-3333-3333-3333-333333333333" // run, scan or target id

	mayRead   = "skill:read|workspace|" + accessWorkspace
	mayWrite  = "skill:write|workspace|" + accessWorkspace
	mayAdmin  = "collective:admin|collective|c-uuid"
	mayCurate = "agent:manage_collective|collective|c-uuid"
)

// grantPerms allows exactly the permission|scope_type|scope_id triples it lists.
type grantPerms struct {
	grants []string
	err    error
}

func (p grantPerms) HasPermission(_ context.Context, _, _, permission, scopeType, scopeID string) (bool, error) {
	for _, g := range p.grants {
		if g == permission+"|"+scopeType+"|"+scopeID {
			return true, p.err
		}
	}
	return false, p.err
}

// accessServer is a server on which every skill route succeeds for a caller
// with the right permission, so a refusal can only come from the check.
func accessServer(t *testing.T, grants ...string) *server {
	t.Helper()
	doc := json.RawMessage(`{"evals":[{"id":1,"prompt":"hi","checks":[{"type":"no_error"}]}]}`)
	llm := candidatesModel(t)
	scanner := newSkillspectorAdapter("http://scanner.invalid", nil)
	return &server{
		logger:      quietLogger(),
		collectives: happyResolver(),
		perms:       grantPerms{grants: grants},
		routingCandidates: &fakeRoutingCandidateStore{
			stateFound: true, workspaceID: accessWorkspace,
			bearer: "collective", capCent: 500, settOK: true,
			candidateFound: true,
		},
		silver: &fakeSilverStore{
			evals: doc, evalsOK: true, saveOK: true, insertID: "run-1", runOK: true,
			run: runDetail{RunID: accessChild, Status: evals.StatusPassed},
		},
		evalJobs: &fakeEvalJobs{},
		gold: &fakeGoldStore{
			hasSilver: true, found: true, getTargetOK: true, addTargetID: "t-1",
			getTarget: dueTarget{TargetID: accessChild, SkillID: accessSkill, SpendCapCents: 500},
			hashes:    map[string]string{accessSkill: "h"}, hashFound: map[string]bool{accessSkill: true},
		},
		evalLoader: fakeEvalLoader{ok: true, data: evalSkillData{
			ID: accessSkill, Name: "greeter", Body: "Be warm.", RuntimeMode: "sovereign", Evals: doc,
			Frontmatter: json.RawMessage(`{"name":"greeter","description":"Use when greeting someone."}`),
		}},
		securityScans:   &fakeSecurityScanStore{insertID: "scan-1", getOK: true},
		securityJobs:    &fakeSecurityJobEnqueuer{},
		securityScanner: scanner,
		llm:             llm,
		nativeCap:       fakeCap{allowed: true},
		outbox:          &fakeOutboxStore{},
	}
}

// candidatesModel answers every call with a reply each route can use.
func candidatesModel(t *testing.T) *LLMClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reply, _ := json.Marshal(map[string]any{
			"type": "message", "model": failTestModel,
			"content": []map[string]string{{"type": "text", "text": `{"candidates":["Use when greeting someone."]}`}},
			"usage":   map[string]int{"input_tokens": 1, "output_tokens": 1},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	return &LLMClient{APIKey: "test-key", Model: failTestModel, Endpoint: srv.URL, HTTP: srv.Client()}
}

type skillRoute struct {
	name   string
	call   func(*server) http.HandlerFunc
	body   string
	write  bool
	status string // routing candidate status the route needs
	// estimate is the query of the estimate a run route takes its code from.
	estimate string
}

var skillRoutes = []skillRoute{
	{name: "GET evals", call: func(s *server) http.HandlerFunc { return s.handleGetEvals }},
	{name: "PUT evals", call: func(s *server) http.HandlerFunc { return s.handlePutEvals }, write: true,
		body: `{"evals":{"evals":[{"id":1,"prompt":"hi","checks":[{"type":"no_error"}]}]}}`},
	{name: "POST evals/suggest", call: func(s *server) http.HandlerFunc { return s.handleSuggestEvals }, write: true},
	{name: "POST evals/runs bronze", call: func(s *server) http.HandlerFunc { return s.handleEvalRunSubmit }, write: true, body: `{"tier":"bronze"}`, estimate: "tier=bronze"},
	{name: "POST evals/runs silver", call: func(s *server) http.HandlerFunc { return s.handleEvalRunSubmit }, write: true, body: `{"tier":"silver"}`, estimate: "tier=silver"},
	{name: "GET evals/runs", call: func(s *server) http.HandlerFunc { return s.handleListRuns }},
	{name: "GET evals/runs/{run_id}", call: func(s *server) http.HandlerFunc { return s.handleGetRun }},
	{name: "POST description/improve", call: func(s *server) http.HandlerFunc { return s.handleImproveDescription }, write: true},
	{name: "POST gold/enroll", call: func(s *server) http.HandlerFunc { return s.handleGoldEnroll }, write: true,
		body: `{"targets":[{"vendor":"v","model":"m"}]}`},
	{name: "PATCH gold/enroll", call: func(s *server) http.HandlerFunc { return s.handleGoldPatch }, write: true, body: `{"paused":true}`},
	{name: "DELETE gold/enroll", call: func(s *server) http.HandlerFunc { return s.handleGoldUnenroll }, write: true},
	{name: "POST gold/targets", call: func(s *server) http.HandlerFunc { return s.handleGoldAddTarget }, write: true, body: `{"vendor":"v","model":"m"}`},
	{name: "DELETE gold/targets/{target_id}", call: func(s *server) http.HandlerFunc { return s.handleGoldRemoveTarget }, write: true},
	{name: "POST gold/targets/{target_id}/run", call: func(s *server) http.HandlerFunc { return s.handleGoldRunTargetNow }, write: true, body: `{}`,
		estimate: "tier=gold&target_id=" + accessChild},
	{name: "GET gold", call: func(s *server) http.HandlerFunc { return s.handleGoldStatus }},
	{name: "GET routing-candidate", call: func(s *server) http.HandlerFunc { return s.handleGetRoutingCandidate }},
	{name: "POST routing-candidate/accept-sweep", call: func(s *server) http.HandlerFunc { return s.handleAcceptSweep }, write: true, status: "suggested"},
	{name: "POST routing-candidate/accept-dial", call: func(s *server) http.HandlerFunc { return s.handleAcceptDial }, write: true, status: "proven"},
	{name: "POST routing-candidate/dismiss", call: func(s *server) http.HandlerFunc { return s.handleDismissRoutingCandidate }, write: true},
	{name: "POST security/runs", call: func(s *server) http.HandlerFunc { return s.handleSecurityScanRun }, write: true},
	{name: "GET security/runs", call: func(s *server) http.HandlerFunc { return s.handleListSecurityScans }},
	{name: "GET security/runs/{scan_id}", call: func(s *server) http.HandlerFunc { return s.handleGetSecurityScan }},
	{name: "POST draft-from-transcript append", call: func(s *server) http.HandlerFunc { return s.handleDraftFromTranscript }, write: true,
		body: `{"transcript":"hello","mode":"append","skill_id":"` + accessSkill + `"}`},
}

func (rt skillRoute) serve(s *server) *httptest.ResponseRecorder {
	rc := s.routingCandidates.(*fakeRoutingCandidateStore)
	rc.candidate = routingCandidateRow{
		ID: "cand-1", Status: rt.status, SweepCostEst: 0.1,
		CandidateModels: []routingCandidateModel{{Vendor: "v", Model: "m"}},
	}
	body := rt.body
	if rt.estimate != "" {
		code := `"estimate_code":"` + estimateCode(s, accessSkill, rt.estimate) + `"}`
		if body == "{}" {
			body = "{" + code
		} else {
			body = strings.TrimSuffix(body, "}") + "," + code
		}
	}
	rec := httptest.NewRecorder()
	rt.call(s)(rec, ctxReq(http.MethodPost, "/", body, vCaller, vSlug, map[string]string{
		"id": accessSkill, "run_id": accessChild, "scan_id": accessChild, "target_id": accessChild,
	}))
	return rec
}

func TestSkillRoutes_CheckSkillPermission(t *testing.T) {
	for _, rt := range skillRoutes {
		t.Run(rt.name, func(t *testing.T) {
			allowed, refused := [][]string{{mayRead}}, [][]string{nil, {mayWrite}, {mayAdmin}}
			if rt.write {
				allowed, refused = [][]string{{mayWrite}, {mayAdmin}}, [][]string{nil, {mayRead}}
			}
			for _, grants := range refused {
				rec := rt.serve(accessServer(t, grants...))
				if rec.Code != http.StatusNotFound {
					t.Errorf("with %v: status = %d, want 404: %s", grants, rec.Code, rec.Body.String())
				}
			}
			for _, grants := range allowed {
				if rec := rt.serve(accessServer(t, grants...)); rec.Code >= 300 {
					t.Errorf("with %v: status = %d, want success: %s", grants, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

// A collective-owned skill is changed only with agent:manage_collective, as in
// the registry.
func TestSkillRoutes_CollectiveWorkspaceWrites(t *testing.T) {
	for _, rt := range skillRoutes {
		if !rt.write {
			continue
		}
		t.Run(rt.name, func(t *testing.T) {
			for grant, want := range map[string]bool{mayCurate: true, mayWrite: false, mayAdmin: false} {
				s := accessServer(t, grant)
				s.routingCandidates.(*fakeRoutingCandidateStore).ownerScope = "collective"
				if rec := rt.serve(s); (rec.Code < 300) != want || (!want && rec.Code != http.StatusNotFound) {
					t.Errorf("with %s: status = %d, allowed should be %v: %s", grant, rec.Code, want, rec.Body.String())
				}
			}
		})
	}
}

func TestRequireSkillAccess_Outcomes(t *testing.T) {
	get := skillRoutes[0]
	for name, tc := range map[string]struct {
		break_ func(*server)
		want   int
	}{
		"no such skill": {func(s *server) { s.routingCandidates.(*fakeRoutingCandidateStore).stateFound = false }, http.StatusNotFound},
		"lookup fails":  {func(s *server) { s.routingCandidates.(*fakeRoutingCandidateStore).stateErr = errors.New("db down") }, http.StatusInternalServerError},
		"scope lookup fails": {func(s *server) {
			s.routingCandidates.(*fakeRoutingCandidateStore).scopeErr = errors.New("db down")
		}, http.StatusInternalServerError},
		"permission check fails": {func(s *server) { s.perms = grantPerms{err: errors.New("registry down")} }, http.StatusInternalServerError},
		"admin check fails":      {func(s *server) { s.perms = &adminCheckFails{} }, http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			s := accessServer(t, mayRead)
			tc.break_(s)
			rt := get
			if name == "admin check fails" || name == "scope lookup fails" {
				rt = skillRoutes[1]
			}
			if rec := rt.serve(s); rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

// A run or scan is only readable through the skill it belongs to.
func TestSkillRoutes_RunAndScanBelongToTheSkillInThePath(t *testing.T) {
	other := "44444444-4444-4444-4444-444444444444"
	s := accessServer(t, mayRead)
	s.silver.(*fakeSilverStore).runSkillID = other
	s.securityScans.(*fakeSecurityScanStore).scanSkillID = other
	for _, rt := range skillRoutes {
		if rt.name != "GET evals/runs/{run_id}" && rt.name != "GET security/runs/{scan_id}" {
			continue
		}
		if rec := rt.serve(s); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404: %s", rt.name, rec.Code, rec.Body.String())
		}
	}
}

type adminCheckFails struct{}

func (adminCheckFails) HasPermission(_ context.Context, _, _, permission, _, _ string) (bool, error) {
	if permission == "collective:admin" {
		return false, errors.New("registry down")
	}
	return false, nil
}

// allowSkill gives a test server a caller who holds every skill permission, for
// tests about what a route does once it is allowed.
func allowSkill(s *server) *server {
	s.perms = &fakePerms{allow: true}
	s.routingCandidates = &fakeRoutingCandidateStore{stateFound: true, workspaceID: accessWorkspace}
	return s
}
