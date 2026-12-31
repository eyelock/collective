package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// markedAgent is a run of a local agent, its suite and its skill, all read back
// unchanged. Each test case changes one of them.
type markedAgent struct {
	srv    *server
	store  *fakeAgentEvalStore
	access *registryAccessResponse
	skills *fakeSkillStore
}

func newMarkedAgent(t *testing.T) *markedAgent {
	t.Helper()
	access := allowedAccess("gardening-guidance")
	access.Agent.SystemPrompt = "You advise on gardening."
	srv, store := workerTestServer(t, fakeAccessResolver{resp: access})
	srv.llm, _ = keyedModel(t, "plat")
	skills := &fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1", Name: "soil", VersionID: "v1", VersionSeq: 1, ContentHash: "h1"}}}
	srv.skillRuntime = skills
	srv.keyStore = staticKeyStore{key: make([]byte, 32)}
	store.suite, store.revision = judgedSuite(t), 1

	args := jokeRunArgs(t)
	args.AgentName, args.EvalsJSON = "gardening-guidance", store.suite
	store.tested = &agentEvalTested{Prompt: access.Agent.SystemPrompt, Model: &pricedModel{Vendor: anthropicVendor, Model: failTestModel}}
	var doc evals.EvalsDoc
	if err := json.Unmarshal(store.suite, &doc); err != nil {
		t.Fatal(err)
	}
	store.tested.Cases = doc.Evals
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatalf("runAgentEval: %v", err)
	}
	if store.rewritten != 0 || store.failReason != "" {
		t.Fatalf("an unchanged agent: copy rewritten %d times, %q", store.rewritten, store.failReason)
	}
	store.status, store.versions = "passed", store.skillVersions
	return &markedAgent{srv: srv, store: store, access: access, skills: skills}
}

// read gets the run as an editor does.
func (m *markedAgent) read(t *testing.T) agentRunDetail {
	t.Helper()
	m.srv.agentEditors = &fakeAgentEditor{resp: m.access}
	rec := httptest.NewRecorder()
	m.srv.handleGetAgentEvalRun(rec, ctxReq(http.MethodGet, "/x", "", vCaller, vSlug, map[string]string{"id": vUUID, "run_id": vUUID}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var run agentRunDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestAgentRunMark_NamesWhatChangedAndClearsWhenItIsBack(t *testing.T) {
	suite := func(s *fakeAgentEvalStore, prompt string) {
		s.suite, _ = json.Marshal(evals.EvalsDoc{Evals: []evalCase{{ID: 1, Prompt: prompt, Assertions: []string{"greets"}}}})
	}
	for name, tc := range map[string]struct {
		change, undo func(*markedAgent)
		parts        []string
		skills       []string
	}{
		"prompt": {
			change: func(m *markedAgent) { m.access.Agent.SystemPrompt = "Other." },
			undo:   func(m *markedAgent) { m.access.Agent.SystemPrompt = "You advise on gardening." },
			parts:  []string{partPrompt},
		},
		"a skill's content": {
			change: func(m *markedAgent) { m.skills.rows[0].ContentHash = "h2" },
			undo:   func(m *markedAgent) { m.skills.rows[0].ContentHash, m.skills.rows[0].VersionSeq = "h1", 3 },
			parts:  []string{partSkills}, skills: []string{"soil"},
		},
		"a skill added": {
			change: func(m *markedAgent) {
				m.skills.rows = append(m.skills.rows, skillRuntimeRow{ID: "s2", Name: "pests", ContentHash: "p"})
			},
			undo:  func(m *markedAgent) { m.skills.rows = m.skills.rows[:1] },
			parts: []string{partSkills}, skills: []string{"pests"},
		},
		"the skill removed": {
			change: func(m *markedAgent) { m.skills.rows = nil },
			undo: func(m *markedAgent) {
				m.skills.rows = []skillRuntimeRow{{ID: "s1", Name: "soil", ContentHash: "h1"}}
			},
			parts: []string{partSkills}, skills: []string{"soil"},
		},
		"a model default, with no edit to the agent": {
			change: func(m *markedAgent) { m.srv.llm.Model = "claude-newer" },
			undo:   func(m *markedAgent) { m.srv.llm.Model = failTestModel },
			parts:  []string{partModel},
		},
		"the cases": {
			change: func(m *markedAgent) { suite(m.store, "another") },
			undo:   func(m *markedAgent) { suite(m.store, "hi") },
			parts:  []string{partCases},
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMarkedAgent(t)
			if got := m.read(t).Mark; got == nil || got.State != markCurrent || len(got.Changed) != 0 {
				t.Fatalf("before the change: %+v", got)
			}
			tc.change(m)
			got := m.read(t).Mark
			if got.State != markOutOfDate || !reflect.DeepEqual(got.Changed, tc.parts) || !reflect.DeepEqual(got.Skills, tc.skills) {
				t.Fatalf("after the change: %+v, want %v %v", got, tc.parts, tc.skills)
			}
			tc.undo(m)
			if got := m.read(t).Mark; got.State != markCurrent {
				t.Fatalf("changed back: %+v", got)
			}
		})
	}
}

func TestAgentRunMark_WhatIsNotKnown(t *testing.T) {
	t.Run("a run from before the copy was kept", func(t *testing.T) {
		m := newMarkedAgent(t)
		m.store.tested = nil
		run := m.read(t)
		if got := run.Mark; got.State != markNotKnown || got.Note != noteNotKnownTested || run.AnswerModel != nil {
			t.Fatalf("mark = %+v, model %+v", got, run.AnswerModel)
		}
	})
	t.Run("a run still going has no mark", func(t *testing.T) {
		m := newMarkedAgent(t)
		m.store.status = "running"
		if got := m.read(t).Mark; got != nil {
			t.Fatalf("mark = %+v", got)
		}
	})
	t.Run("an agent that can't be read now has no mark", func(t *testing.T) {
		m := newMarkedAgent(t)
		m.srv.skillRuntime = &republishingSkillStore{err: errors.New("db down")}
		if got := m.read(t).Mark; got != nil {
			t.Fatalf("mark = %+v", got)
		}
	})
	t.Run("an agent moved to its Partner's own runtime", func(t *testing.T) {
		m := newMarkedAgent(t)
		m.access.Agent.RuntimeURL = "http://runtime.local"
		got := m.read(t).Mark
		if got.State != markOutOfDate || !reflect.DeepEqual(got.Changed, []string{partModel}) || got.Note != noteRuntimeUnknown {
			t.Fatalf("mark = %+v", got)
		}
	})
}

// On a Partner's own runtime only the prompt and the cases can be compared.
func TestAgentRunMark_PartnerRuntime(t *testing.T) {
	cases := []evalCase{{ID: 1, Prompt: "hi"}}
	now := agentNow{prompt: "p", runtime: true, cases: cases}
	run := runSource{partnerRuntime: true, tested: &agentEvalTested{Prompt: "p", Cases: cases}}
	got := now.mark("passed", run, nil)
	if got.State != markCurrent || got.Note != noteRuntimeUnknown {
		t.Fatalf("mark = %+v", got)
	}
}

func TestRunAgentEval_TheAgentMoves(t *testing.T) {
	stale := func() *agentEvalTested {
		return &agentEvalTested{Prompt: "as queued", Model: &pricedModel{Vendor: anthropicVendor, Model: failTestModel}}
	}
	start := func(t *testing.T) (*server, *fakeAgentEvalStore, AgentEvalArgs) {
		access := allowedAccess("gardening-guidance")
		access.Agent.SystemPrompt = "You advise on gardening."
		srv, store := workerTestServer(t, fakeAccessResolver{resp: access})
		srv.llm, _ = keyedModel(t, "plat")
		store.tested = stale()
		args := jokeRunArgs(t)
		args.AgentName = "gardening-guidance"
		return srv, store, args
	}

	t.Run("while queued: the copy holds what answered", func(t *testing.T) {
		srv, store, args := start(t)
		if err := srv.runAgentEval(context.Background(), args); err != nil {
			t.Fatal(err)
		}
		if store.rewritten != 1 || store.tested.Prompt != "You advise on gardening." || store.failReason != "" {
			t.Fatalf("copy rewritten %d times to %+v, %q", store.rewritten, store.tested, store.failReason)
		}
	})

	t.Run("between attempts: the run stops", func(t *testing.T) {
		srv, store, args := start(t)
		store.cases = map[int]agentEvalCaseRow{1: {CaseID: 1, Output: "kept", Total: 1, Passes: 1}}
		if err := srv.runAgentEval(context.Background(), args); err != nil {
			t.Fatal(err)
		}
		if store.failReason != reasonRunAgentMoved || store.rewritten != 0 {
			t.Fatalf("reason %q, copy rewritten %d times", store.failReason, store.rewritten)
		}
	})

	t.Run("after only a case that reached no model: the copy is corrected", func(t *testing.T) {
		srv, store, args := start(t)
		store.cases = map[int]agentEvalCaseRow{9: {CaseID: 9, ReachabilityError: "denied: no", Total: 1}}
		if err := srv.runAgentEval(context.Background(), args); err != nil {
			t.Fatal(err)
		}
		if store.failReason != "" || store.rewritten != 1 {
			t.Fatalf("reason %q, copy rewritten %d times", store.failReason, store.rewritten)
		}
	})

	t.Run("a copy that can't be written is retried", func(t *testing.T) {
		srv, store, args := start(t)
		store.testedErr = errors.New("db down")
		if err := srv.runAgentEval(context.Background(), args); err == nil {
			t.Fatal("want an error so River retries")
		}
		if len(store.cases) != 0 {
			t.Fatalf("an answer was kept without its copy: %+v", store.cases)
		}
	})
}

// movingAccess answers with the agent on the runtime at url(n) for the nth
// time the worker or a dispatch reads it.
type movingAccess struct {
	access *registryAccessResponse
	url    func(int) string
	calls  *int
}

func (m movingAccess) ResolveEditor(context.Context, string, string, string) (*registryAccessResponse, error) {
	*m.calls++
	resp := *m.access
	resp.Manages = true
	resp.Agent.RuntimeURL = m.url(*m.calls)
	return &resp, nil
}

func TestRunAgentEval_TheAgentMovesToOrFromItsRuntime(t *testing.T) {
	const url = "http://runtime.local"
	// start queues a two-case run recorded as queuedOn, of an agent that is on
	// now when the worker starts and on later for the second case.
	start := func(t *testing.T, queuedOn, now, later string) (*server, *fakeAgentEvalStore, AgentEvalArgs) {
		access := allowedAccess("gardening-guidance")
		access.Agent.SystemPrompt, access.Agent.RuntimeURL = "You advise on gardening.", now
		srv, store := workerTestServer(t, fakeAccessResolver{resp: access})
		// The worker's own check, then one read for each of the two cases.
		srv.agentEditors = movingAccess{access: access, calls: new(int), url: func(n int) string {
			if n <= 2 {
				return now
			}
			return later
		}}
		srv.llm, _ = keyedModel(t, "plat")
		srv.runtime = okRuntime()
		srv.skillRuntime = &fakeSkillStore{rows: []skillRuntimeRow{{ID: "s1", Name: "soil", VersionID: "v1", ContentHash: "h1"}}}
		srv.keyStore = staticKeyStore{key: make([]byte, 32)}
		store.tested = &agentEvalTested{Prompt: access.Agent.SystemPrompt}
		store.partnerRuntime = queuedOn != ""
		if queuedOn == "" {
			store.tested.Model = &pricedModel{Vendor: anthropicVendor, Model: failTestModel}
		}
		doc := oneCaseDoc()
		doc.Evals = append(doc.Evals, evalCase{ID: 2, Prompt: "again", Checks: doc.Evals[0].Checks})
		args := jokeRunArgs(t)
		args.AgentName, args.PartnerRuntime = "gardening-guidance", queuedOn != ""
		args.EvalsJSON, _ = json.Marshal(doc)
		return srv, store, args
	}

	for name, tc := range map[string]struct {
		from, to string
	}{"to the runtime": {"", url}, "from the runtime": {url, ""}} {
		t.Run(name+" while queued", func(t *testing.T) {
			srv, store, args := start(t, tc.from, tc.to, tc.to)
			if err := srv.runAgentEval(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			onRuntime := tc.to != ""
			if store.failReason != "" || store.rewritten != 1 || store.partnerRuntime != onRuntime || (store.tested.Model == nil) != onRuntime {
				t.Fatalf("copy rewritten %d times to %+v, runtime %v, %q", store.rewritten, store.tested, store.partnerRuntime, store.failReason)
			}
			if (len(store.skillVersions) == 0) != onRuntime {
				t.Fatalf("skill versions = %+v", store.skillVersions)
			}
		})
		t.Run(name+" mid-run", func(t *testing.T) {
			srv, store, args := start(t, tc.from, tc.from, tc.to)
			if err := srv.runAgentEval(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			if store.failReason != reasonRunAgentMoved || len(store.cases) != 1 {
				t.Fatalf("reason %q, cases %+v", store.failReason, store.cases)
			}
		})
	}
}

func TestHandleSubmitAgentEvalRun_KeepsACopy(t *testing.T) {
	access := othersAgent()
	store := &fakeAgentEvalStore{suite: judgedSuite(t), revision: 1}
	srv := submitServer(fakeAccessResolver{resp: access}, store, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
	if rec := submitEstimated(t, srv); rec.Code != http.StatusAccepted || len(store.inserted) != 1 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	got := store.inserted[0].Tested
	if got.Prompt != access.Agent.SystemPrompt || got.Model == nil || got.Model.Model == "" || len(got.Cases) != 1 {
		t.Fatalf("copy = %+v", got)
	}
}

func TestWarnOtherGraders(t *testing.T) {
	judged := &agentEvalTested{Cases: []evalCase{{ID: 1, Assertions: []string{"a"}}}}
	checked := &agentEvalTested{Cases: []evalCase{{ID: 1}}}
	run := func(model string, tested *agentEvalTested) agentRunListItem {
		return agentRunListItem{Vendor: "v", Model: model, runSource: runSource{tested: tested}}
	}
	// Newest first. Runs that nothing graded are passed over.
	runs := []agentRunListItem{run("b", judged), run("", judged), run("z", checked), run("a", judged), run("a", nil)}
	warnOtherGraders(runs)
	for i, r := range runs {
		if (r.GraderWarning != "") != (i == 0) {
			t.Errorf("run %d: warning %q", i, r.GraderWarning)
		}
	}
}

// A different grader does not make a result out of date.
func TestAgentRunMark_AnotherGrader(t *testing.T) {
	m := newMarkedAgent(t)
	m.srv.llmDispatch = nil
	run := m.read(t)
	run.Vendor, run.Model = "openai", "other-judge"
	got := m.srv.agentAsItIs(context.Background(), agentEvalScope{AgentID: vUUID, Agent: m.access.Agent}).
		mark("passed", runSource{tested: m.store.tested}, m.store.versions)
	if got.State != markCurrent {
		t.Fatalf("mark = %+v", got)
	}
}
