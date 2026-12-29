package integrations

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func patchCreds(t *testing.T, kind string, stored, submitted map[string]string) (*fakeStore, *httptest.ResponseRecorder) {
	t.Helper()
	id := uuid.New().String()
	store := &fakeStore{ownerFound: true, ownerPartner: vCaller, ownerAdapter: kind, credsResult: stored}
	body, err := json.Marshal(map[string]any{"credentials": submitted})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	integrationDeps(store, false).HandlePatchIntegration(rec, ctxReq(http.MethodPatch, "/v1/integrations/"+id, string(body), vCaller, vSlug, map[string]string{"id": id}))
	return store, rec
}

// Every kind that has an address: a change to it needs the secrets used there.
func TestPatchIntegration_NewAddressNeedsItsSecret(t *testing.T) {
	for name, tc := range map[string]struct {
		kind, address string
		secrets       []string
	}{
		"slack":         {"slack", "api_base", []string{"bot_token"}},
		"github":        {"github", "api_base", []string{"token"}},
		"jira site":     {"jira", "site_url", []string{"token"}},
		"jira form":     {"jira", "api_base", []string{"token"}},
		"jira oauth":    {"jira", "site_url", []string{"refresh_token"}},
		"s3":            {"s3", "endpoint_url", []string{"access_key", "secret_key"}},
		"email sending": {"email", "smtp_host", []string{"smtp_password"}},
		"email inbound": {"email", "imap_host", []string{"imap_password"}},
		"caldav":        {"caldav", "caldav_url", []string{"app_password"}},
	} {
		// The stored set may or may not already name an address.
		for label, before := range map[string]string{"replaced": "old.example.com", "first set": ""} {
			t.Run(name+" "+label, func(t *testing.T) {
				port, stop := countingListener(t)
				after := "http://127.0.0.1:" + port
				stored := map[string]string{}
				if before != "" {
					stored[tc.address] = before
				}
				for _, s := range tc.secrets {
					stored[s] = "stored-" + s
				}

				store, rec := patchCreds(t, tc.kind, stored, map[string]string{tc.address: after})
				if n := stop(); n != 0 {
					t.Errorf("the new address got %d connections", n)
				}
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
				}
				want := "changing " + tc.address + " needs " + strings.Join(tc.secrets, " and ") + " entered again"
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("body = %s, want reason %q", rec.Body.String(), want)
				}
				if store.lastUpdateID != "" {
					t.Error("a refused edit must not be saved")
				}

				submitted := map[string]string{tc.address: "new.example.com"}
				for _, s := range tc.secrets {
					submitted[s] = "entered-" + s
				}
				// slack looks its workspace up on save; point that at nothing real.
				if tc.kind == "slack" {
					submitted[tc.address] = "http://127.0.0.1:1"
				}
				store, rec = patchCreds(t, tc.kind, stored, submitted)
				if rec.Code != http.StatusOK {
					t.Fatalf("with the secrets: status = %d: %s", rec.Code, rec.Body.String())
				}
				if store.lastUpdateCreds[tc.address] != submitted[tc.address] {
					t.Errorf("%s = %q, want %q", tc.address, store.lastUpdateCreds[tc.address], submitted[tc.address])
				}
			})
		}
	}
}

func TestPatchIntegration_AllSecretsForAnAddressAreNeeded(t *testing.T) {
	stored := map[string]string{"endpoint_url": "https://old.example.com", "access_key": "a", "secret_key": "s"}
	store, rec := patchCreds(t, "s3", stored, map[string]string{"endpoint_url": "https://new.example.com", "secret_key": "s2"})
	if rec.Code != http.StatusBadRequest || store.lastUpdateID != "" {
		t.Fatalf("status = %d, saved = %q, want 400 and nothing saved", rec.Code, store.lastUpdateID)
	}
	if !strings.Contains(rec.Body.String(), "needs access_key entered again") {
		t.Errorf("body = %s, want the missing field named", rec.Body.String())
	}
}

func TestPatchIntegration_SameAddressIsNotAChange(t *testing.T) {
	stored := map[string]string{"smtp_host": "mail.example.com", "smtp_password": "p", "from_name": "old"}
	store, rec := patchCreds(t, "email", stored, map[string]string{"smtp_host": "mail.example.com", "from_name": "new"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.lastUpdateCreds["smtp_password"] != "p" || store.lastUpdateCreds["from_name"] != "new" {
		t.Errorf("creds = %v, want the password kept and the name changed", store.lastUpdateCreds)
	}
}

func TestPatchIntegration_NewAddressWithNoStoredSecretIsSaved(t *testing.T) {
	_, rec := patchCreds(t, "email", map[string]string{"smtp_password": "p"}, map[string]string{"imap_host": "mail.example.com"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

// An address the edit form prefills must be one the rule knows about.
func TestAddressSecrets_CoverEveryAddressField(t *testing.T) {
	var known []string
	for _, a := range addressSecrets {
		known = append(known, a.address)
	}
	for _, f := range nonSecretCredFields {
		if (strings.HasSuffix(f, "_host") || strings.HasSuffix(f, "_url") || strings.HasSuffix(f, "_base")) && !slices.Contains(known, f) {
			t.Errorf("%s is an address with no entry in addressSecrets", f)
		}
	}
}
