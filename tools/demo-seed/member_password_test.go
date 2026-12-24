package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// mintedPassword runs the mint flow for one member against a stub installation
// and returns the password sent at activation.
func mintedPassword(t *testing.T, ref string) string {
	t.Helper()
	var password string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/v1/invitations/accept" {
			var body struct {
				Password string `json:"password"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode accept body: %v", err)
			}
			password = body.Password
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	r := newRunner(&Scenario{Services: Services{Registry: srv.URL, Gateway: srv.URL}})
	r.st.tokens["sam"] = "token"
	a := MintAssoc{Ref: ref, Introducer: "sam", Username: "ds_" + ref}
	if err := r.mintAssociate(context.Background(), a); err != nil {
		t.Fatalf("mint %s: %v", ref, err)
	}
	return password
}

func TestMemberPasswordIsGeneratedPerMember(t *testing.T) {
	t.Setenv("DEMO_TOM_PASSWORD", "")
	t.Setenv("DEMO_PRITI_PASSWORD", "")

	tom, priti, again := mintedPassword(t, "tom"), mintedPassword(t, "priti"), mintedPassword(t, "tom")

	// ADR-0121: activation needs at least 8 characters.
	if len(tom) < 20 || len(priti) < 20 {
		t.Fatalf("generated passwords are too short: %d and %d characters", len(tom), len(priti))
	}
	if tom == priti || tom == again {
		t.Fatal("each minted member should get a freshly generated password")
	}
}

func TestMemberPasswordFromEnvironment(t *testing.T) {
	t.Setenv("DEMO_TOM_PASSWORD", "chosen-by-operator")

	if got := mintedPassword(t, "tom"); got != "chosen-by-operator" {
		t.Fatalf("password = %q, want the value of DEMO_TOM_PASSWORD", got)
	}
}
