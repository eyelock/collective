package onboarding

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestInvokeOnboardingCanned(t *testing.T) {
	t.Run("each level returns ok with its progress_level", func(t *testing.T) {
		for level := 0; level <= 3; level++ {
			body, status := InvokeCanned(level, "guidance")
			if status != "ok" {
				t.Errorf("level %d status = %q", level, status)
			}
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				t.Fatalf("level %d body not JSON: %v", level, err)
			}
			if int(m["progress_level"].(float64)) != level {
				t.Errorf("level %d: progress_level = %v", level, m["progress_level"])
			}
			if s, _ := m["guidance"].(string); s == "" {
				t.Errorf("level %d: empty guidance", level)
			}
		}
	})

	t.Run("unknown level falls back", func(t *testing.T) {
		body, status := InvokeCanned(99, "guidance")
		if status != "ok" {
			t.Errorf("status = %q", status)
		}
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		if s, _ := m["guidance"].(string); !strings.Contains(s, "collective workspace agent list") {
			t.Errorf("fallback message = %q", s)
		}
	})

	t.Run("empty field defaults to guidance", func(t *testing.T) {
		body, _ := InvokeCanned(1, "")
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		if _, ok := m["guidance"]; !ok {
			t.Errorf("expected guidance key, got %v", m)
		}
	})

	t.Run("custom field is used as the key", func(t *testing.T) {
		body, _ := InvokeCanned(1, "answer")
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		if _, ok := m["answer"]; !ok {
			t.Errorf("expected answer key, got %v", m)
		}
	})
}

func TestOnboardingProgressHint(t *testing.T) {
	for level := 0; level <= 3; level++ {
		hint := ProgressHint(level)
		if !strings.Contains(hint, "progress_level=") {
			t.Errorf("level %d hint missing progress_level: %q", level, hint)
		}
	}
}
