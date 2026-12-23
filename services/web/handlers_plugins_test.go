package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSkillWarningsNotice(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string // "" means expect empty
	}{
		{
			name: "no warnings field",
			body: `{"id":"sk-1","name":"x"}`,
			want: "",
		},
		{
			name: "empty warnings array",
			body: `{"id":"sk-1","warnings":[]}`,
			want: "",
		},
		{
			name: "one warning is rendered field-keyed",
			body: `{"id":"sk-1","warnings":[{"field":"description","message":"is over 130 characters","severity":"warning"}]}`,
			want: "description: is over 130 characters",
		},
		{
			name: "multiple warnings joined",
			body: `{"warnings":[{"field":"description","message":"too long"},{"field":"x-key","message":"not recognised"}]}`,
			want: "description: too long; x-key: not recognised",
		},
		{
			name: "garbage body yields no notice",
			body: `{not json`,
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := skillWarningsNotice([]byte(tt.body))
			if tt.want == "" {
				if got != "" {
					t.Fatalf("expected empty notice, got %q", got)
				}
				return
			}
			if !strings.Contains(got, tt.want) {
				t.Fatalf("notice %q does not contain %q", got, tt.want)
			}
			if !strings.HasPrefix(got, "Skill saved with warnings") {
				t.Fatalf("notice should be prefixed for the banner, got %q", got)
			}
		})
	}
}

func TestRegistryError(t *testing.T) {
	// A registry error envelope's reason is surfaced verbatim.
	got := registryError([]byte(`{"status":"error","reason":"description: is required"}`), 400, nil, "create skill failed")
	if got != "description: is required" {
		t.Fatalf("expected the reason, got %q", got)
	}
	// No reason → fallback with status.
	got = registryError([]byte(`{}`), 500, nil, "create skill failed")
	if !strings.Contains(got, "create skill failed") || !strings.Contains(got, "500") {
		t.Fatalf("expected fallback with status, got %q", got)
	}
}

func TestFrontmatterKeys(t *testing.T) {
	// frontmatter arrives as a decoded map OR a JSON string (pgx/json round-trip);
	// both render as sorted, comma-joined keys — never the raw map[...] literal.
	tests := []struct {
		name string
		fm   any
		want string
	}{
		{"decoded map → sorted keys", map[string]any{"name": "x", "description": "y"}, "description, name"},
		{"json string → sorted keys", `{"name":"x","description":"y"}`, "description, name"},
		{"single key", map[string]any{"name": "x"}, "name"},
		{"empty map", map[string]any{}, ""},
		{"empty string", "", ""},
		{"nil", nil, ""},
		{"garbage string", `{not json`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := frontmatterKeys(tt.fm); got != tt.want {
				t.Fatalf("frontmatterKeys(%v) = %q, want %q", tt.fm, got, tt.want)
			}
		})
	}
}

func TestFrontmatterJSON(t *testing.T) {
	// A decoded map is re-marshalled to compact JSON (Go sorts map keys); a JSON
	// string passes through; absent/blank yields "{}" so the editor always parses.
	tests := []struct {
		name string
		fm   any
		want string
	}{
		{"decoded map → compact json", map[string]any{"name": "x", "description": "y"}, `{"description":"y","name":"x"}`},
		{"json string passthrough", `{"name":"x"}`, `{"name":"x"}`},
		{"empty string → {}", "", "{}"},
		{"blank string → {}", "   ", "{}"},
		{"nil → {}", nil, "{}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := frontmatterJSON(tt.fm); got != tt.want {
				t.Fatalf("frontmatterJSON(%v) = %q, want %q", tt.fm, got, tt.want)
			}
		})
	}
}

// TestHandleSkillBronzeRun verifies the web handler proxies the gateway Bronze
// endpoint and swaps the fragment result into the editor (ADR-0139).
func TestHandleSkillBronzeRun(t *testing.T) {
	t.Run("gateway 500 → renders error fragment", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/skills/sk-1/evals/runs", http.StatusInternalServerError, `{"status":"error"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/bronze", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSkillBronzeRun(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d, want 200 (fragments always 200)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "alert-destructive") {
			t.Errorf("error fragment expected, got: %s", rec.Body.String())
		}
	})

	t.Run("gateway returns bad JSON → renders error fragment", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/skills/sk-1/evals/runs", http.StatusOK, `{bad json`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/bronze", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSkillBronzeRun(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "alert-destructive") {
			t.Errorf("bad JSON from gateway should render error fragment, got: %s", rec.Body.String())
		}
	})

	t.Run("gateway passed result → renders result fragment with status", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/skills/sk-1/evals/runs", http.StatusOK,
			`{"status":"passed","skill_loaded":true,"prompt":"Do the thing.","output":"PANGOLIN","detail":"","model":"claude-haiku-4-5","total_tokens":8,"key_source":"platform"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/bronze", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSkillBronzeRun(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "passed") {
			t.Errorf("passed result should appear in fragment, got: %s", rec.Body.String())
		}
	})
}
