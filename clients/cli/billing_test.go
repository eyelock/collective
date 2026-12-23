package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// billingTestServer answers every request with a 2xx JSON body, points the
// registry + meter env at it, and writes a token — so the cmdBilling* functions
// run their full flag-parse → call → print path without a live stack.
func billingTestServer(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"method":"usage_proportional","markup_multiplier":1.0,"currency":"USD","partners":[]}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("METER_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0"})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
}

func TestCmdBillingDispatch(t *testing.T) {
	billingTestServer(t)
	t.Run("missing subcommand", func(t *testing.T) {
		if err := cmdBilling(nil); err == nil {
			t.Error("expected error for missing subcommand")
		}
	})
	t.Run("unknown subcommand", func(t *testing.T) {
		if err := cmdBilling([]string{"frobnicate"}); err == nil {
			t.Error("expected error for unknown subcommand")
		}
	})
}

func TestCmdBillingHappyPaths(t *testing.T) {
	billingTestServer(t)
	cases := []struct {
		name string
		args []string
	}{
		{"policy read", []string{"policy"}},
		{"policy set", []string{"policy", "set", "-method", "usage_proportional", "-markup", "1.2", "-collective-key-markup", "0.1", "-partner-key-markup", "0.05", "-concierge-allocation", "per_caller", "-currency", "USD"}},
		{"policy set defaults currency", []string{"policy", "set", "-method", "even"}},
		{"distribution", []string{"distribution"}},
		{"distribution since", []string{"distribution", "-since", "2026-05-01"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := cmdBilling(tc.args); err != nil {
				t.Errorf("cmdBilling(%v) = %v, want nil", tc.args, err)
			}
		})
	}
}

func TestCmdBillingValidation(t *testing.T) {
	billingTestServer(t)
	t.Run("policy set needs method", func(t *testing.T) {
		if err := cmdBilling([]string{"policy", "set"}); err == nil {
			t.Error("expected error when -method omitted")
		}
	})
}

// With no cached token, every verb should error rather than call out.
func TestCmdBillingRequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	for _, args := range [][]string{
		{"policy"},
		{"policy", "set", "-method", "even"},
		{"distribution"},
	} {
		if err := cmdBilling(args); err == nil {
			t.Errorf("cmdBilling(%v) = nil, want not-logged-in error", args)
		}
	}
}
