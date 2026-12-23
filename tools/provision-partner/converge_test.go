package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnerEnvKey(t *testing.T) {
	cases := map[string]string{"c0": "C0", "c1": "C1", "dedicated-tenant": "DEDICATED_TENANT"}
	for in, want := range cases {
		if got := ownerEnvKey(in); got != want {
			t.Errorf("ownerEnvKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadManifestBytes(t *testing.T) {
	t.Setenv("COLLECTIVES_MANIFEST", `{"x":1}`)
	if b, err := loadManifestBytes(""); err != nil || string(b) != `{"x":1}` {
		t.Fatalf("env source: got %q err %v", b, err)
	}
	t.Setenv("COLLECTIVES_MANIFEST", "")
	if _, err := loadManifestBytes(""); err == nil {
		t.Fatalf("expected an error when env empty and no --manifest")
	}
	p := filepath.Join(t.TempDir(), "m.json")
	if err := os.WriteFile(p, []byte(`{"y":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := loadManifestBytes(p); err != nil || string(b) != `{"y":2}` {
		t.Fatalf("file source: got %q err %v", b, err)
	}
}

func TestSetRealmEnv_SetsAndRestores(t *testing.T) {
	t.Setenv("KEYCLOAK_REALM", "orig")
	_ = os.Unsetenv("OIDC_ISSUER_URL")
	restore := setRealmEnv("c1", "http://kc:8080/auth")
	if got := os.Getenv("KEYCLOAK_REALM"); got != "c1" {
		t.Fatalf("KEYCLOAK_REALM = %q, want c1", got)
	}
	if got := os.Getenv("OIDC_ISSUER_URL"); got != "http://kc:8080/auth/realms/c1" {
		t.Fatalf("OIDC_ISSUER_URL = %q", got)
	}
	restore()
	if got := os.Getenv("KEYCLOAK_REALM"); got != "orig" {
		t.Fatalf("KEYCLOAK_REALM not restored: %q", got)
	}
	if _, ok := os.LookupEnv("OIDC_ISSUER_URL"); ok {
		t.Fatalf("OIDC_ISSUER_URL should be unset again")
	}
}

// c0Manifest builds a single-collective manifest matching the fakeKeycloak's
// hardcoded c0 realm, so the whole orchestration (birth → harden → owner) runs
// against the fakes.
func c0Manifest(owner bool) string {
	o := ""
	if owner {
		o = `,"owner":{"username":"priya","email":"priya@example.com","display_name":"Priya Nadkarni"}`
	}
	return `{"collectives":[{"slug":"c0","name":"Demo","hostname":"c0.collectives.eyelock.net"` + o + `}]}`
}

func TestResolveHostname(t *testing.T) {
	// Explicit hostname in the manifest wins.
	if hn, err := resolveHostname(config{installationDomain: "x.net"},
		CollectiveSpec{Slug: "c1", Hostname: "c1.explicit.net"}); err != nil || hn != "c1.explicit.net" {
		t.Fatalf("explicit hostname: got %q err %v", hn, err)
	}
	// Omitted hostname → derived from INSTALLATION_DOMAIN.
	if hn, err := resolveHostname(config{installationDomain: "collectives.eyelock.net"},
		CollectiveSpec{Slug: "c1"}); err != nil || hn != "c1.collectives.eyelock.net" {
		t.Fatalf("derived hostname: got %q err %v", hn, err)
	}
	// A leading dot on the domain is tolerated (no double dot).
	if hn, err := resolveHostname(config{installationDomain: ".eyelock.net"},
		CollectiveSpec{Slug: "c2"}); err != nil || hn != "c2.eyelock.net" {
		t.Fatalf("derived with leading dot: got %q err %v", hn, err)
	}
	// Neither hostname nor domain → a loud error, not a malformed host.
	if _, err := resolveHostname(config{}, CollectiveSpec{Slug: "c1"}); err == nil {
		t.Fatalf("expected an error when neither hostname nor INSTALLATION_DOMAIN is set")
	}
}

func TestRunConverge_HappyPath(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	t.Setenv("OWNER_C0_PASSWORD", "s3cret-pass")
	t.Setenv("COLLECTIVES_MANIFEST", c0Manifest(true))

	cs := &fakeCollectiveStore{}
	withFakeCollectiveStore(t, cs)
	ps := &fakeStore{}
	withFakeStore(t, ps)
	fk := newFakeKeycloak(t)

	if err := runConverge(context.Background(), []string{"--keycloak-base", fk.srv.URL}); err != nil {
		t.Fatalf("runConverge: %v", err)
	}
	if cs.insertedSlug != "c0" {
		t.Fatalf("collective was not birthed: %+v", cs)
	}
	if fk.created == nil || fk.created.Username != "priya" {
		t.Fatalf("owner Keycloak user not created: %+v", fk.created)
	}
	if ps.provisioned == nil || !ps.verified {
		t.Fatalf("owner not provisioned/verified (provisioned=%v verified=%v)", ps.provisioned, ps.verified)
	}
	// converge provisions owners with --force-password-reset, so the owner must
	// set their own password at first login (no operator-held permanent secret).
	if len(fk.updatedActions) != 1 || fk.updatedActions[0] != "UPDATE_PASSWORD" {
		t.Fatalf("converge must arm the owner's first-login password reset, got %v", fk.updatedActions)
	}
	if cs.motdForumCalledFor != cs.insertedID {
		t.Fatalf("MOTD forum step did not run for the owned collective: called for %q, want %q", cs.motdForumCalledFor, cs.insertedID)
	}
}

func TestRunConverge_OwnerAlreadyExists_Skips(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	t.Setenv("OWNER_C0_PASSWORD", "s3cret-pass")
	t.Setenv("COLLECTIVES_MANIFEST", c0Manifest(true))

	cs := &fakeCollectiveStore{}
	withFakeCollectiveStore(t, cs)
	ps := &fakeStore{existing: &partnerRow{PartnerID: "p-existing"}} // owner already present
	withFakeStore(t, ps)
	fk := newFakeKeycloak(t)

	// An existing owner is the success case for converge — it must NOT error.
	if err := runConverge(context.Background(), []string{"--keycloak-base", fk.srv.URL}); err != nil {
		t.Fatalf("runConverge should skip an existing owner, got: %v", err)
	}
	if ps.provisioned != nil {
		t.Fatalf("nothing should be (re)provisioned when the owner already exists")
	}
}

func TestRunConverge_NoOwner_BirthsOnly(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	t.Setenv("COLLECTIVES_MANIFEST", c0Manifest(false))

	cs := &fakeCollectiveStore{}
	withFakeCollectiveStore(t, cs)
	ps := &fakeStore{}
	withFakeStore(t, ps)
	fk := newFakeKeycloak(t)

	if err := runConverge(context.Background(), []string{"--keycloak-base", fk.srv.URL}); err != nil {
		t.Fatalf("runConverge: %v", err)
	}
	if cs.insertedSlug != "c0" {
		t.Fatalf("collective should be birthed even without an owner")
	}
	if ps.provisioned != nil {
		t.Fatalf("no owner declared — nothing should be provisioned")
	}
	// Regression: an owner-less (seed) collective like c0 must still reach the
	// MOTD forum step — it was previously short-circuited by the no-owner
	// early return, so c0 never got an announcements forum even though its
	// baseline-seeded admin (Kai) exists (converge.go convergeCollective).
	if cs.motdForumCalledFor != cs.insertedID {
		t.Fatalf("MOTD forum step did not run for the owner-less collective: called for %q, want %q", cs.motdForumCalledFor, cs.insertedID)
	}
}
