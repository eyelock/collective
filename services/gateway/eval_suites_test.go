package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/svcclient"
)

// fakeSuites serves rows, already in list order, as the store does.
type fakeSuites struct {
	rows []evalSuiteRow
	err  error
}

func (f fakeSuites) ListEvalSuites(_ context.Context, _ string, after suiteKey, limit int) ([]evalSuiteRow, error) {
	start := 0
	if after != (suiteKey{}) {
		start = slices.IndexFunc(f.rows, func(r evalSuiteRow) bool { return r.key == after }) + 1
	}
	return f.rows[start:min(start+limit, len(f.rows))], f.err
}

// editorOf lets the caller edit the agents it names.
type editorOf struct {
	agents []string
	err    error
}

func (e editorOf) ResolveEditor(_ context.Context, _, agentID, _ string) (*registryAccessResponse, error) {
	if e.err != nil {
		return nil, e.err
	}
	if agentID == "gone" {
		return nil, errAgentNotFound
	}
	return &registryAccessResponse{Manages: slices.Contains(e.agents, agentID)}, nil
}

func suiteRow(kind, id, workspaceID string) evalSuiteRow {
	return evalSuiteRow{
		key: suiteKey{Name: id, Kind: kind, ID: id}, workspaceID: workspaceID,
		item: evalSuiteItem{Kind: kind, ID: id, Name: id, Cases: 1},
	}
}

// listSuites follows the Link header to the end and returns each page's ids.
func listSuites(t *testing.T, s *server, target string) (pages [][]string) {
	t.Helper()
	for target != "" {
		rec := httptest.NewRecorder()
		s.handleListEvalSuites(rec, ctxReq(http.MethodGet, target, "", vCaller, vSlug, nil))
		var items []evalSuiteItem
		if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
		}
		var ids []string
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		pages = append(pages, ids)
		target = svcclient.NextLink(rec.Header())
	}
	return pages
}

func TestListEvalSuites_OnlyWhatTheCallerMayRun(t *testing.T) {
	s := accessServer(t, mayWrite)
	s.agentEditors = editorOf{agents: []string{"b-agent", "f-agent"}}
	rows := []evalSuiteRow{
		suiteRow(suiteSkill, "a-skill", accessWorkspace),
		suiteRow(suiteAgent, "b-agent", ""),
		suiteRow(suiteAgent, "c-not-mine", ""),
		suiteRow(suiteSkill, "d-elsewhere", "another-workspace"),
		suiteRow(suiteAgent, "gone", ""),
		suiteRow(suiteSkill, "e-skill", accessWorkspace),
		suiteRow(suiteAgent, "f-agent", ""),
	}
	s.evalSuites = fakeSuites{rows: rows}

	got := listSuites(t, s, "/v1/evals/suites?limit=3")
	want := [][]string{{"a-skill", "b-agent", "e-skill"}, {"f-agent"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("pages = %v, want %v", got, want)
	}

	s.evalSuites = fakeSuites{}
	rec := httptest.NewRecorder()
	s.handleListEvalSuites(rec, ctxReq(http.MethodGet, "/v1/evals/suites", "", vCaller, vSlug, nil))
	if strings.TrimSpace(rec.Body.String()) != "[]" || rec.Header().Get("Link") != "" {
		t.Fatalf("empty list = %s %q", rec.Body, rec.Header().Get("Link"))
	}
}

// A page is filled past the first batch the store returns.
func TestListEvalSuites_ReadsOnPastABatch(t *testing.T) {
	s := accessServer(t, mayWrite)
	var rows []evalSuiteRow
	for i := range suiteBatch {
		rows = append(rows, suiteRow(suiteSkill, "hidden"+strings.Repeat("x", i), "another-workspace"))
	}
	s.evalSuites = fakeSuites{rows: append(rows, suiteRow(suiteSkill, "mine", accessWorkspace))}
	if got := listSuites(t, s, "/v1/evals/suites"); len(got) != 1 || !slices.Equal(got[0], []string{"mine"}) {
		t.Fatalf("pages = %v", got)
	}
}

func TestListEvalSuites_Refusals(t *testing.T) {
	boom := errors.New("boom")
	for name, tc := range map[string]struct {
		setup  func(*server)
		query  string
		status int
	}{
		"bad cursor":       {nil, "?after=%21", http.StatusBadRequest},
		"cursor not a key": {nil, "?after=bm8", http.StatusBadRequest},
		"store unreadable": {func(s *server) { s.evalSuites = fakeSuites{err: boom} }, "", http.StatusInternalServerError},
		"registry down":    {func(s *server) { s.agentEditors = editorOf{err: boom} }, "", http.StatusInternalServerError},
		"permissions fail": {func(s *server) {
			s.perms = grantPerms{err: boom}
			s.evalSuites = fakeSuites{rows: []evalSuiteRow{suiteRow(suiteSkill, "a", accessWorkspace)}}
		}, "", http.StatusInternalServerError},
		"no such collective": {func(s *server) { s.collectives = fakeResolver{err: boom} }, "", http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			s := accessServer(t, mayWrite)
			s.agentEditors = editorOf{}
			s.evalSuites = fakeSuites{rows: []evalSuiteRow{suiteRow(suiteAgent, "a", "")}}
			if tc.setup != nil {
				tc.setup(s)
			}
			rec := httptest.NewRecorder()
			s.handleListEvalSuites(rec, ctxReq(http.MethodGet, "/v1/evals/suites"+tc.query, "", vCaller, vSlug, nil))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
		})
	}
}
