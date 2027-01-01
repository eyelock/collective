package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

func (f *fakeAgentEvalStore) SetAgentEvalSkillVersions(_ context.Context, _ string, v []agentEvalSkillVersion) error {
	f.skillVersions = v
	return nil
}

// republishingSkillStore makes a new version live after every load.
type republishingSkillStore struct {
	countingSkillStore
	loads int
	err   error
}

func (r *republishingSkillStore) EnabledSkillsForAgent(context.Context, string) ([]skillRuntimeRow, error) {
	if r.err != nil {
		return nil, r.err
	}
	r.loads++
	return []skillRuntimeRow{{ID: "skill-1", Name: "jokes", VersionID: "version", VersionSeq: r.loads}}, nil
}

func jokeRunArgs(t *testing.T) AgentEvalArgs {
	t.Helper()
	check := []evals.EvalCheck{{Type: "no_error"}}
	raw, err := json.Marshal(evals.EvalsDoc{Evals: []evalCase{
		{ID: 1, Prompt: "tell me a joke", Checks: check},
		{ID: 2, Prompt: "another one", Checks: check},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return AgentEvalArgs{
		RunID: "run-1", AgentID: allowedAccess("").Agent.ID, AgentName: "tell-me-a-joke", ResponseField: "answer",
		CollectiveID: "c-uuid", CollectiveSlug: vSlug, CallerID: vCaller, EvalsJSON: raw,
	}
}

func TestRunAgentEval_RecordsTheSkillVersionsItRan(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	skills := &republishingSkillStore{}
	srv.skillRuntime = skills
	srv.keyStore = staticKeyStore{key: make([]byte, 32)}

	if err := srv.runAgentEval(context.Background(), jokeRunArgs(t)); err != nil {
		t.Fatalf("runAgentEval: %v", err)
	}
	// Both cases ran what was loaded at the start, and that is what is recorded.
	if skills.loads != 1 {
		t.Fatalf("skills loaded %d times, want once per run", skills.loads)
	}
	want := []agentEvalSkillVersion{{SkillID: "skill-1", Name: "jokes", VersionID: "version", Seq: 1}}
	if !reflect.DeepEqual(store.skillVersions, want) {
		t.Fatalf("recorded %+v, want %+v", store.skillVersions, want)
	}
}

func TestRunAgentEval_NoSkillsIsNotTheSameAsNotRecorded(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	srv.skillRuntime = fakeSkillStore{}
	if err := srv.runAgentEval(context.Background(), jokeRunArgs(t)); err != nil {
		t.Fatalf("runAgentEval: %v", err)
	}
	for name, tc := range map[string]struct {
		versions []agentEvalSkillVersion
		want     string
	}{
		"ran with no skills": {store.skillVersions, `[]`},
		"not recorded":       {nil, `null`},
	} {
		raw, err := json.Marshal(agentRunDetail{SkillVersions: tc.versions})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if string(got["skill_versions"]) != tc.want {
			t.Errorf("%s: skill_versions = %s, want %s", name, got["skill_versions"], tc.want)
		}
	}
}

func TestRunAgentEval_PartnerRuntimeRecordsNoVersions(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: runtimeAccess("tell-me-a-joke", "http://runtime.local")})
	skills := &republishingSkillStore{}
	srv.skillRuntime = skills
	srv.runtime = okRuntime()
	srv.keyStore = staticKeyStore{key: make([]byte, 32)}
	args := jokeRunArgs(t)
	args.PartnerRuntime = true
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatalf("runAgentEval: %v", err)
	}
	if store.skillVersions != nil {
		t.Fatalf("recorded %+v for a Partner-runtime agent", store.skillVersions)
	}
}

func TestRunAgentEval_SkillLoadFailureRetries(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	srv.skillRuntime = &republishingSkillStore{err: errors.New("db down")}
	if err := srv.runAgentEval(context.Background(), jokeRunArgs(t)); err == nil {
		t.Fatal("want an error so River retries, got nil")
	}
	if store.skillVersions != nil || len(store.completed) != 0 {
		t.Fatalf("run recorded or completed: %+v %+v", store.skillVersions, store.completed)
	}
}
