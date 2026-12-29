package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

const localModel = "llama3.1:8b"

// localServer is a stub OpenAI-compatible model server. It records what reached
// it and answers each kind of call a Silver run makes. Like some local servers,
// its replies name no model.
type localServer struct {
	*httptest.Server
	mu     sync.Mutex
	auth   []string
	paths  []string
	judged int
}

func newLocalServer(t *testing.T) *localServer {
	t.Helper()
	l := &localServer{}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req openAIReq
		_ = json.Unmarshal(raw, &req)
		var all strings.Builder
		for _, m := range req.Messages {
			all.WriteString(m.Content)
		}
		text := all.String()
		reply := "Lay the table fork on the left."
		l.mu.Lock()
		l.auth = append(l.auth, r.Header.Get("Authorization"))
		l.paths = append(l.paths, r.URL.Path)
		if strings.Contains(text, "You are grading") {
			l.judged++
			// The skill's answer passes and the baseline does not.
			reply = `{"with":[{"index":0,"passed":true,"evidence":"left"}],"without":[{"index":0,"passed":false,"evidence":"none"}]}`
		}
		if strings.Contains(text, "generating test fixtures") {
			reply = `{"decoys":["How to fold a napkin","How to pour wine"]}`
		}
		if strings.Contains(text, "routing layer deciding") {
			reply = `{"index":0,"evidence":"about the table"}`
		}
		l.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": reply}}},
			"usage":   map[string]any{"prompt_tokens": 7, "completion_tokens": 3},
		})
	}))
	t.Cleanup(l.Close)
	return l
}

// localLLM is a gateway LLM client with no vendor key, pointed at base.
func localLLM(t *testing.T, base, key string) *LLMClient {
	t.Helper()
	llm := NewLLMClient("", "")
	if err := llm.useOpenAIServer(base, key); err != nil {
		t.Fatalf("useOpenAIServer: %v", err)
	}
	return llm
}

// localDefault is a catalogue whose platform default is the local server's model.
func localDefault() fakeLLMDispatchStore {
	return fakeLLMDispatchStore{platVendor: openAIVendor, platModel: localModel, platFound: true}
}

func TestOperatorServer_AgentAnswersWithNoVendorKey(t *testing.T) {
	for name, agent := range map[string]registryAgent{
		"the platform default": {Name: "host", SystemPrompt: "You set tables."},
		"the agent's own pin":  {Name: "host", SystemPrompt: "You set tables.", PreferredVendor: openAIVendor, PreferredModel: localModel},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newLocalServer(t)
			s := &server{logger: quietLogger(), llm: localLLM(t, srv.URL+"/v1/", ""), llmDispatch: localDefault()}

			resolved := s.resolveLLM(context.Background(), agent, vSlug, vCaller, "")
			body, status, resp := invokeAgent(context.Background(), s.llm, s.logger, agent, json.RawMessage(`{"query":"Where does the fork go?"}`), resolved, "")

			if status != "ok" || !strings.Contains(string(body), "fork on the left") {
				t.Fatalf("status %q body %s", status, body)
			}
			if resp.Model != localModel || resp.KeySource != keySourcePlatform {
				t.Errorf("metered as model %q key source %q", resp.Model, resp.KeySource)
			}
			if len(srv.paths) != 1 || srv.paths[0] != "/v1/chat/completions" || srv.auth[0] != "" {
				t.Errorf("paths %v authorization %q, want one call with no Authorization header", srv.paths, srv.auth)
			}
		})
	}
}

// A key a member or collective saved for OpenAI is OpenAI's: the operator's
// server gets the operator's key or none.
func TestOperatorServer_SavedKeysAreNotSentToIt(t *testing.T) {
	for name, operatorKey := range map[string]string{"with no key": "", "with its own key": "operator-key"} {
		t.Run(name, func(t *testing.T) {
			srv := newLocalServer(t)
			store := localDefault()
			store.keys = map[string]struct{ key, src string }{openAIVendor: {key: "sk-members-own", src: keySourcePartner}}
			s := &server{logger: quietLogger(), llm: localLLM(t, srv.URL+"/v1", operatorKey), llmDispatch: store}
			agent := registryAgent{Name: "host", SystemPrompt: "You set tables."}

			resolved := s.resolveLLM(context.Background(), agent, vSlug, vCaller, "")
			_, status, _ := invokeAgent(context.Background(), s.llm, s.logger, agent, json.RawMessage(`{"query":"hi"}`), resolved, "")

			want := ""
			if operatorKey != "" {
				want = "Bearer " + operatorKey
			}
			if status != "ok" || len(srv.auth) != 1 || srv.auth[0] != want {
				t.Errorf("status %q authorization %q, want %q", status, srv.auth, want)
			}
			// Nor to check it.
			if err := s.llm.validateKey(context.Background(), openAIVendor, "sk-members-own"); err == nil {
				t.Error("validating a saved key must be refused")
			}
			if len(srv.auth) != 1 {
				t.Errorf("the key check reached the server: %q", srv.auth)
			}
		})
	}
}

func TestOperatorServer_SilverEvalRunsAndIsJudged(t *testing.T) {
	srv := newLocalServer(t)
	store := &fakeSilverStore{
		evals:   json.RawMessage(`{"evals":[{"id":1,"prompt":"Where does the fork go?","expected_output":"On the left.","assertions":["Says the left side"]}]}`),
		evalsOK: true,
	}
	s := silverServer(store, &fakeEvalJobs{})
	s.llm = localLLM(t, srv.URL+"/v1", "")
	s.llmDispatch = localDefault()
	s.evalLoader = fakeEvalLoader{ok: true, data: evalSkillData{
		ID: "skill-1", Name: "table-setting", Body: "Forks go on the left.",
		Frontmatter: json.RawMessage(`{"description":"How to lay a table"}`),
		Evals:       store.evals,
	}}

	if err := s.runSilver(context.Background(), SilverEvalArgs{RunID: "run-1", SkillID: "skill-1", CollectiveID: vSlug, CallerID: vCaller, AppliedThreshold: 0.6}); err != nil {
		t.Fatalf("runSilver: %v", err)
	}

	if srv.judged != 1 {
		t.Errorf("judge calls = %d, want 1", srv.judged)
	}
	// Passing needs the judge's verdicts: only they separate the two answers.
	if len(store.completed) != 1 || store.completed[0].status != evals.StatusPassed || store.completed[0].model != localModel {
		t.Errorf("completed %+v, want one passed run on %s", store.completed, localModel)
	}
	if len(store.cases) != 1 || store.cases[0].Results.DispatchError != "" || store.cases[0].WithPasses != 1 || store.cases[0].WithoutPasses != 0 {
		t.Errorf("cases %+v, want one judged case with no failed call", store.cases)
	}
	for _, a := range srv.auth {
		if a != "" {
			t.Errorf("sent Authorization %q with no key set", a)
		}
	}
}

func TestOperatorServer_Embeddings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "" {
			t.Errorf("path %q authorization %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0]}]}`))
	}))
	t.Cleanup(srv.Close)

	resp, err := localLLM(t, srv.URL+"/v1", "").embed(context.Background(), openAIVendor, EmbedRequest{Model: "nomic-embed-text", Inputs: []string{"fork"}})

	if err != nil || len(resp.Vectors) != 1 {
		t.Fatalf("embed: %v %+v", err, resp)
	}
}

func TestUseOpenAIServer_RefusesAnUnusableAddress(t *testing.T) {
	for _, bad := range []string{"localhost:11434/v1", "ftp://models/v1", "http://", "http://user:secret@models/v1", "http://models/v1?key=secret"} {
		llm := NewLLMClient("", "")
		err := llm.useOpenAIServer(bad, "")
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("the error repeats the address: %v", err)
		}
		if llm.operatorServes(openAIVendor) {
			t.Errorf("%q left the vendor repointed", bad)
		}
	}
}

func TestOperatorServer_EmbedMeteredWithNoKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		vectors, _ := json.Marshal(vec(1536))
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":` + string(vectors) + `}]}`))
	}))
	t.Cleanup(srv.Close)
	ob := &fakeOutboxStore{}
	s := &server{logger: quietLogger(), outbox: ob, llm: localLLM(t, srv.URL+"/v1", ""), llmDispatch: fakeLLMDispatchStore{models: []LLMModel{embSmall}}}

	resp, err := s.embedMetered(context.Background(), "c1", "caller-1", openAIVendor, embSmall.Model, []string{"fork"})

	if err != nil || len(resp.Vectors) != 1 || resp.KeySource != keySourcePlatform {
		t.Fatalf("embedMetered: %v %+v", err, resp)
	}
	if len(ob.events) != 1 {
		t.Errorf("events %+v, want the call metered", ob.events)
	}
}

// A keyless operator server is not a missing key, so a failure there keeps its
// own result and is not reported as an agent that is not set up.
func TestOperatorServer_FailureIsNotReportedAsAMissingKey(t *testing.T) {
	agent := setupAgent("", "").Agent
	agent.SystemPrompt = "You set tables."
	s := &server{logger: quietLogger(), llm: localLLM(t, "http://models.example/v1", "")}
	in := json.RawMessage(`{"error":"down"}`)

	result, reason := s.explainSetupGap(context.Background(), agent, "c-uuid", vSlug, setupOwner, &resolvedLLM{Vendor: openAIVendor}, in, "error")

	if reason != "" || string(result) != string(in) {
		t.Errorf("reason %q result %s, want the result untouched", reason, result)
	}
}

// Without the operator's server, a keyless openai call still fails honestly.
func TestNoOperatorServer_OpenAINeedsAKey(t *testing.T) {
	s := &server{logger: quietLogger(), llm: NewLLMClient("", ""), llmDispatch: fakeLLMDispatchStore{}}
	agent := registryAgent{Name: "host", SystemPrompt: "x", PreferredVendor: openAIVendor, PreferredModel: localModel}

	resolved := s.resolveLLM(context.Background(), agent, vSlug, vCaller, "")

	if resolved.honestErr == "" {
		t.Error("want the honest no-key failure")
	}
}
