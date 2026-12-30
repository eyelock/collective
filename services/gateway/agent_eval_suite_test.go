package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

func suiteCall(s *server, method, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := ctxReq(method, "/v1/agents/"+vUUID+"/evals", body, vCaller, vSlug, map[string]string{"id": vUUID})
	if method == http.MethodPut {
		s.handlePutAgentEvals(rec, req)
	} else {
		s.handleGetAgentEvals(rec, req)
	}
	return rec
}

func suiteBody(revision, cases int) string {
	doc := evals.EvalsDoc{}
	for i := 1; i <= cases; i++ {
		doc.Evals = append(doc.Evals, evalCase{ID: i, Prompt: fmt.Sprintf("p%d", i), Checks: []evals.EvalCheck{{Type: "no_error"}}})
	}
	b, _ := json.Marshal(map[string]any{"evals": doc, "revision": revision})
	return string(b)
}

func TestAgentEvalSuite_SaveAndRead(t *testing.T) {
	store := &fakeAgentEvalStore{}
	s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, &fakeAgentEvalJobs{},
		fakeAgentEvalFixtures{docs: map[string]evals.EvalsDoc{"pick-me-some-music": oneCaseDoc()}})

	read := func() (view agentEvalSuiteView) {
		t.Helper()
		rec := suiteCall(s, http.MethodGet, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view
	}

	before := read()
	if string(before.Evals) != "null" || before.Revision != 0 || before.Example == nil || before.MaxCases != 20 {
		t.Fatalf("nothing stored: %+v", before)
	}
	if store.revision != 0 {
		t.Fatal("reading must store nothing")
	}

	if rec := suiteCall(s, http.MethodPut, suiteBody(0, 2)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revision":1`) {
		t.Fatalf("first save = %d %s", rec.Code, rec.Body.String())
	}
	if after := read(); after.Revision != 1 || after.Example != nil || !strings.Contains(string(after.Evals), `"p2"`) {
		t.Fatalf("stored: %+v", after)
	}

	// A save from a revision that has been passed keeps what is stored.
	for _, stale := range []int{0, 2} {
		kept := string(store.suite)
		if rec := suiteCall(s, http.MethodPut, suiteBody(stale, 3)); rec.Code != http.StatusConflict {
			t.Fatalf("save from revision %d = %d, want 409", stale, rec.Code)
		}
		if string(store.suite) != kept || store.revision != 1 {
			t.Fatalf("a refused save changed the suite")
		}
	}
}

func TestAgentEvalSuite_Refusals(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":     "{",
		"no document":  `{"revision":0}`,
		"no revision":  `{"evals":{"evals":[]}}`,
		"minus":        suiteBody(-1, 1),
		"no cases":     suiteBody(0, 0),
		"invalid case": `{"revision":0,"evals":{"evals":[{"id":1,"prompt":"p"}]}}`,
		"wrong type":   `{"revision":0,"evals":"x"}`,
		"twenty-one":   suiteBody(0, 21),
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeAgentEvalStore{}
			s := submitServer(fakeAccessResolver{resp: allowedAccess("a")}, store, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
			if rec := suiteCall(s, http.MethodPut, body); rec.Code != http.StatusBadRequest {
				t.Fatalf("PUT = %d %s, want 400", rec.Code, rec.Body.String())
			}
			if store.revision != 0 {
				t.Fatal("a refused save stored something")
			}
		})
	}
	t.Run("twenty is the most", func(t *testing.T) {
		s := submitServer(fakeAccessResolver{resp: allowedAccess("a")}, &fakeAgentEvalStore{}, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
		if rec := suiteCall(s, http.MethodPut, suiteBody(0, 20)); rec.Code != http.StatusOK {
			t.Fatalf("PUT = %d %s, want 200", rec.Code, rec.Body.String())
		}
	})
}
