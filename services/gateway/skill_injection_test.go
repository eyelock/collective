package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

// fakeCap is a nativeCapChecker double.
type fakeCap struct {
	allowed bool
	err     error
}

func (f fakeCap) CollectiveAllowsNative(context.Context, string) (bool, error) {
	return f.allowed, f.err
}

// staticKeyStore is an in-memory skills.KeyStore returning one fixed 32-byte key.
type staticKeyStore struct{ key []byte }

func (s staticKeyStore) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) {
	return s.key, nil
}

// TestResolveSkillMode covers the load-bearing live-resolution rule (ADR-0138):
// effective = chosen, capped by the collective's skill:set-native grant, and
// FAIL-CLOSED to Sovereign on chosen!=native, cap-denied, or any cap error.
func TestResolveSkillMode(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		chosen string
		cap    fakeCap
		want   string
	}{
		{"sovereign chosen stays sovereign (cap irrelevant)", "sovereign", fakeCap{allowed: true}, skillModeSovereign},
		{"empty chosen defaults sovereign", "", fakeCap{allowed: true}, skillModeSovereign},
		{"native + allowed resolves native", "native", fakeCap{allowed: true}, skillModeNative},
		{"native + denied fails closed to sovereign", "native", fakeCap{allowed: false}, skillModeSovereign},
		{"native + cap error fails closed to sovereign", "native", fakeCap{err: errors.New("registry down")}, skillModeSovereign},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveSkillMode(ctx, tc.chosen, "c0", tc.cap)
			if got != tc.want {
				t.Fatalf("resolveSkillMode(%q) = %q, want %q", tc.chosen, got, tc.want)
			}
		})
	}
}

// fakeSkillStore is a skillRuntimeStore double.
type fakeSkillStore struct {
	rows       []skillRuntimeRow
	summary    []skillSummaryRow
	err        error
	summaryErr error
}

func (f fakeSkillStore) EnabledSkillsForAgent(context.Context, string) ([]skillRuntimeRow, error) {
	return f.rows, f.err
}

func (f fakeSkillStore) EnabledSkillSummariesForAgent(context.Context, string) ([]skillSummaryRow, error) {
	return f.summary, f.summaryErr
}

// newTestServer wires the minimum a composeSkillsContext call needs.
func newTestServer(store skillRuntimeStore, ks skills.KeyStore, cap nativeCapChecker) *server {
	return &server{
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		skillRuntime: store,
		keyStore:     ks,
		nativeCap:    cap,
	}
}

// encSkill encrypts a body with the static key store so composeSkillsContext can
// decrypt it back, returning a row with the given chosen mode.
func encSkill(t *testing.T, ks staticKeyStore, ws, name, body, mode string) skillRuntimeRow {
	t.Helper()
	ct, iv, err := skills.Encrypt(context.Background(), uuid.MustParse(ws), []byte(body), ks)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return skillRuntimeRow{ID: uuid.NewString(), Name: name, BodyEncrypted: ct, BodyIV: iv, WorkspaceID: ws, RuntimeMode: mode}
}

func TestComposeSkillsContext(t *testing.T) {
	ks := staticKeyStore{key: make([]byte, 32)}
	ws := uuid.NewString()

	t.Run("sovereign skill is decrypted and composed", func(t *testing.T) {
		row := encSkill(t, ks, ws, "property-law", "Always cite the statute.", "sovereign")
		srv := newTestServer(fakeSkillStore{rows: []skillRuntimeRow{row}}, ks, fakeCap{allowed: true})
		got := srv.composeSkillsContext(context.Background(), "agent-1", "c0")
		if !strings.Contains(got, "Always cite the statute.") {
			t.Fatalf("composed context missing skill body: %q", got)
		}
		if !strings.Contains(got, `name="property-law"`) {
			t.Fatalf("composed context missing skill attribution: %q", got)
		}
	})

	t.Run("native skill is NOT injected in S2a even when allowed", func(t *testing.T) {
		row := encSkill(t, ks, ws, "secret-skill", "VENDOR-ONLY BODY", "native")
		srv := newTestServer(fakeSkillStore{rows: []skillRuntimeRow{row}}, ks, fakeCap{allowed: true})
		got := srv.composeSkillsContext(context.Background(), "agent-1", "c0")
		if got != "" {
			t.Fatalf("native skill must not be injected in S2a, got: %q", got)
		}
	})

	t.Run("native skill resolves sovereign and IS injected when cap denied", func(t *testing.T) {
		// The fail-closed path: a Sovereign-only collective forces the body in.
		row := encSkill(t, ks, ws, "capped-skill", "CAPPED BODY", "native")
		srv := newTestServer(fakeSkillStore{rows: []skillRuntimeRow{row}}, ks, fakeCap{allowed: false})
		got := srv.composeSkillsContext(context.Background(), "agent-1", "c0")
		if !strings.Contains(got, "CAPPED BODY") {
			t.Fatalf("capped native skill should fail closed to sovereign and inject, got: %q", got)
		}
	})

	t.Run("no enabled skills yields empty context", func(t *testing.T) {
		srv := newTestServer(fakeSkillStore{}, ks, fakeCap{allowed: true})
		if got := srv.composeSkillsContext(context.Background(), "agent-1", "c0"); got != "" {
			t.Fatalf("want empty, got %q", got)
		}
	})

	t.Run("store error is swallowed (run never breaks)", func(t *testing.T) {
		srv := newTestServer(fakeSkillStore{err: errors.New("db down")}, ks, fakeCap{allowed: true})
		if got := srv.composeSkillsContext(context.Background(), "agent-1", "c0"); got != "" {
			t.Fatalf("want empty on store error, got %q", got)
		}
	})

	t.Run("bad workspace UUID is skipped, good skill still composed", func(t *testing.T) {
		good := encSkill(t, ks, ws, "good-skill", "Good body.", "sovereign")
		bad := skillRuntimeRow{ID: "x", Name: "bad-ws", BodyEncrypted: []byte("x"), BodyIV: []byte("y"), WorkspaceID: "not-a-uuid", RuntimeMode: "sovereign"}
		srv := newTestServer(fakeSkillStore{rows: []skillRuntimeRow{bad, good}}, ks, fakeCap{allowed: true})
		got := srv.composeSkillsContext(context.Background(), "agent-1", "c0")
		if !strings.Contains(got, "Good body.") {
			t.Fatalf("good skill missing after bad-UUID skip: %q", got)
		}
		if strings.Contains(got, "bad-ws") {
			t.Fatalf("bad-UUID skill must be skipped, got: %q", got)
		}
	})

	t.Run("decrypt failure is skipped, good skill still composed", func(t *testing.T) {
		good := encSkill(t, ks, ws, "good-skill", "Good body.", "sovereign")
		// BodyEncrypted/IV are garbage — decrypt will fail.
		bad := skillRuntimeRow{ID: "x", Name: "corrupt-skill", BodyEncrypted: []byte("garbage"), BodyIV: make([]byte, 12), WorkspaceID: ws, RuntimeMode: "sovereign"}
		srv := newTestServer(fakeSkillStore{rows: []skillRuntimeRow{bad, good}}, ks, fakeCap{allowed: true})
		got := srv.composeSkillsContext(context.Background(), "agent-1", "c0")
		if !strings.Contains(got, "Good body.") {
			t.Fatalf("good skill missing after decrypt-failure skip: %q", got)
		}
		if strings.Contains(got, "corrupt-skill") {
			t.Fatalf("corrupt skill must be skipped, got: %q", got)
		}
	})
}

// TestInvokeAgentCarriesSkillsContext proves the gap-closer end-to-end at the
// dispatch seam: an enabled Sovereign skill reaches the provider call as
// SkillsContext, kept SEPARATE from the persona SystemPrompt (ADR-0062). This is
// the deterministic, CI-safe stand-in for "the agent demonstrably USES its skill"
// (a true model round-trip needs a live key, gated in the shell e2e).
func TestInvokeAgentCarriesSkillsContext(t *testing.T) {
	prov := &fakeLLMProvider{vendor: anthropicVendor}
	llm := clientWithProvider(prov)
	agent := registryAgent{Name: "kai", SystemPrompt: "You are Kai.", ResponseField: "answer"}
	resolved := &resolvedLLM{Vendor: anthropicVendor, Model: defaultModel, APIKey: "plat", KeySource: keySourcePlatform}

	const skillCtx = "<skill name=\"property-law\">Always cite the statute.</skill>"
	_, status, _ := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{"query":"hi"}`), resolved, skillCtx)
	if status != "ok" {
		t.Fatalf("status=%q, want ok", status)
	}
	if prov.gotReq.SkillsContext != skillCtx {
		t.Fatalf("provider SkillsContext=%q, want the composed skill", prov.gotReq.SkillsContext)
	}
	// The skill must NOT have been baked into the persona prompt (ADR-0062).
	if strings.Contains(prov.gotReq.SystemPrompt, "property-law") {
		t.Fatalf("skill leaked into persona system_prompt: %q", prov.gotReq.SystemPrompt)
	}
}

// TestAnthropicSystemSeparation verifies skills land as a SEPARATE, cache-marked
// system block ahead of the persona (ADR-0062 + ADR-0138), not concatenated.
func TestAnthropicSystemSeparation(t *testing.T) {
	t.Run("no skills → plain persona string", func(t *testing.T) {
		out := anthropicSystem("You are Kai.", "")
		if s, ok := out.(string); !ok || s != "You are Kai." {
			t.Fatalf("want plain persona string, got %#v", out)
		}
	})

	t.Run("skills → [skills(cached), persona] blocks", func(t *testing.T) {
		out := anthropicSystem("You are Kai.", "SKILLS HERE")
		blocks, ok := out.([]anthropicSystemBlock)
		if !ok || len(blocks) != 2 {
			t.Fatalf("want 2 system blocks, got %#v", out)
		}
		if blocks[0].Text != "SKILLS HERE" || blocks[0].CacheControl == nil {
			t.Fatalf("skills block must be first and cache-marked: %#v", blocks[0])
		}
		if blocks[1].Text != "You are Kai." {
			t.Fatalf("persona must be the second block: %#v", blocks[1])
		}
		// The persona must NOT carry the skills text — they are distinct (ADR-0062).
		raw, _ := json.Marshal(blocks)
		if !strings.Contains(string(raw), "ephemeral") {
			t.Fatalf("expected an ephemeral cache breakpoint on the skills prefix: %s", raw)
		}
	})
}
