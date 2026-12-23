package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// registryServer fakes one registry endpoint, asserting the owner-token bearer
// auth the platformClient must forward on every call (the product-path posture
// — no ?caller= bare trust).
func registryServer(t *testing.T, handler http.HandlerFunc) *platformClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer owner-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return newPlatformClient(srv.URL+"/", "owner-tok")
}

func TestCreateCard(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	pc := registryServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.Method + " " + r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"card_id":"card-1"}`))
	})
	id, err := pc.CreateCard(context.Background(), "kai", "Dev the Florist", "dev@example.com", []string{"floristry"})
	if err != nil || id != "card-1" {
		t.Fatalf("CreateCard = (%q, %v), want (card-1, nil)", id, err)
	}
	if gotPath != "POST /v1/workspaces/kai/cards" {
		t.Fatalf("request = %q", gotPath)
	}
	if gotBody["name"] != "Dev the Florist" || gotBody["contact"] != "dev@example.com" {
		t.Fatalf("posted card wrong: %v", gotBody)
	}
}

func TestListCards(t *testing.T) {
	pc := registryServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cards":[{"card_id":"card-1","name":"Dev","status":"active"}]}`))
	})
	cards, err := pc.ListCards(context.Background(), "kai")
	if err != nil || len(cards) != 1 || cards[0].ID != "card-1" || cards[0].Status != "active" {
		t.Fatalf("ListCards = (%+v, %v)", cards, err)
	}
}

func TestCreateInvitation(t *testing.T) {
	var gotBody map[string]any
	pc := registryServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"invitation_id":"inv-1","token":"raw-tok"}`))
	})

	// Default TTL: the field must be absent so the registry default applies.
	id, raw, err := pc.CreateInvitation(context.Background(), "kai", "card-1", 0)
	if err != nil || id != "inv-1" || raw != "raw-tok" {
		t.Fatalf("CreateInvitation = (%q, %q, %v)", id, raw, err)
	}
	if _, present := gotBody["ttl_hours"]; present {
		t.Fatalf("ttl_hours should be omitted when 0, got %v", gotBody)
	}

	// Explicit TTL rides along.
	if _, _, err := pc.CreateInvitation(context.Background(), "kai", "card-1", 48); err != nil {
		t.Fatalf("CreateInvitation with ttl: %v", err)
	}
	if gotBody["ttl_hours"] != float64(48) {
		t.Fatalf("ttl_hours = %v, want 48", gotBody["ttl_hours"])
	}
}

func TestListInvitations(t *testing.T) {
	pc := registryServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"invitations":[{"invitation_id":"inv-1","status":"pending"}]}`))
	})
	invs, err := pc.ListInvitations(context.Background(), "kai")
	if err != nil || len(invs) != 1 || invs[0].ID != "inv-1" || invs[0].Status != "pending" {
		t.Fatalf("ListInvitations = (%+v, %v)", invs, err)
	}
}

func TestPlatformDo_Errors(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantSub string
	}{
		{"reason surfaced", http.StatusNotFound, `{"reason":"no such workspace"}`, "no such workspace"},
		{"error surfaced", http.StatusInternalServerError, `{"error":"boom"}`, "boom"},
		{"raw body fallback", http.StatusBadRequest, `bad request`, "bad request"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pc := registryServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			})
			err := pc.do(context.Background(), http.MethodGet, "/v1/x", nil, nil)
			if err == nil || !strings.Contains(err.Error(), c.wantSub) {
				t.Fatalf("expected error containing %q, got %v", c.wantSub, err)
			}
		})
	}

	t.Run("decode failure", func(t *testing.T) {
		pc := registryServer(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not-json`))
		})
		var out map[string]any
		if err := pc.do(context.Background(), http.MethodGet, "/v1/x", nil, &out); err == nil ||
			!strings.Contains(err.Error(), "decode") {
			t.Fatalf("expected decode error, got %v", err)
		}
	})

	t.Run("network failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srv.Close() // dead endpoint
		pc := newPlatformClient(srv.URL, "owner-tok")
		if err := pc.do(context.Background(), http.MethodGet, "/v1/x", nil, nil); err == nil {
			t.Fatalf("expected connection error")
		}
	})
}

func TestRegistryReason(t *testing.T) {
	long := strings.Repeat("y", 250)
	cases := []struct {
		name, body, want string
	}{
		{"reason wins", `{"reason":"nope","error":"e"}`, "nope"},
		{"error fallback", `{"error":"bad"}`, "bad"},
		{"raw fallback", `plain`, "plain"},
		{"long raw trimmed", long, long[:200] + "…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := registryReason([]byte(c.body)); got != c.want {
				t.Fatalf("registryReason = %q, want %q", got, c.want)
			}
		})
	}
}
