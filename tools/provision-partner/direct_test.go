package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeStore implements partnerStore in memory. Error fields force the failure
// branches; provisioned/verified capture what runDirect actually wrote.
type fakeStore struct {
	existing     *partnerRow
	existingErr  error
	provisionErr error
	verifyErr    error

	provisioned                             *partnerRow
	provisionedUsername, provisionedDisplay string
	provisionedAdmin                        bool
	verified                                bool
	verifiedAdmin                           bool
	closed                                  bool
}

func (f *fakeStore) ExistingPartner(_ context.Context, _, _ string) (*partnerRow, error) {
	return f.existing, f.existingErr
}

func (f *fakeStore) ProvisionPartner(_ context.Context, _, partnerID, username, displayName string, collectiveAdmin bool) (partnerRow, error) {
	if f.provisionErr != nil {
		return partnerRow{}, f.provisionErr
	}
	row := partnerRow{PartnerID: partnerID, WorkspaceID: "ws-1"}
	f.provisioned = &row
	f.provisionedUsername, f.provisionedDisplay = username, displayName
	f.provisionedAdmin = collectiveAdmin
	return row, nil
}

func (f *fakeStore) VerifyPartner(_ context.Context, _, _ string, collectiveAdmin bool) error {
	f.verified = f.verifyErr == nil
	f.verifiedAdmin = collectiveAdmin
	return f.verifyErr
}

func (f *fakeStore) Close() { f.closed = true }

// withFakeStore swaps the openStore seam for the duration of a test.
func withFakeStore(t *testing.T, fs *fakeStore) {
	t.Helper()
	prev := openStore
	openStore = func(_ context.Context, _ string) (partnerStore, error) { return fs, nil }
	t.Cleanup(func() { openStore = prev })
}

// fakeKeycloak is the admin + token surface direct mode touches. The created
// user is captured so the realm token endpoint can echo its attributes back as
// JWT claims — the mapper round-trip the verify-after step checks.
type fakeKeycloak struct {
	srv            *httptest.Server
	existingUserID string  // UserByUsername answer; "" = absent
	created        *kcUser // captured create payload
	deleted        []string
	updatedActions []string // requiredActions from the last PUT /users/{id} (ArmPasswordReset)
	deleteStatus   int      // 0 → 204
	dropAttrs      bool     // mint the user token WITHOUT attributes (mapper failure)
}

func newFakeKeycloak(t *testing.T) *fakeKeycloak {
	t.Helper()
	f := &fakeKeycloak{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == http.MethodPost && p == "/realms/master/protocol/openid-connect/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "admin-tok"})
		case r.Method == http.MethodPost && p == "/realms/c0/protocol/openid-connect/token":
			claims := map[string]any{}
			if f.created != nil {
				claims["preferred_username"] = f.created.Username
				if !f.dropAttrs {
					for k, v := range f.created.Attributes {
						claims[k] = v[0]
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": makeToken(t, claims)})
		case r.Method == http.MethodGet && p == "/admin/realms/c0/users/profile":
			_ = json.NewEncoder(w).Encode(map[string]any{"unmanagedAttributePolicy": "ADMIN_EDIT"})
		case r.Method == http.MethodGet && strings.HasSuffix(p, "/clients"):
			// ADR-0121 realm reconcile (runRealmInit, called by converge): no clients
			// → the collective_id mapper migration is a clean no-op, and the
			// provisioner-client reconcile is skipped (no secret set in these tests).
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && p == "/admin/realms/c0/users":
			if f.existingUserID != "" {
				_ = json.NewEncoder(w).Encode([]map[string]string{{"id": f.existingUserID}})
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && p == "/admin/realms/c0/users":
			var u kcUser
			_ = json.NewDecoder(r.Body).Decode(&u)
			f.created = &u
			w.Header().Set("Location", f.srv.URL+"/admin/realms/c0/users/kc-1")
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/admin/realms/c0/users/"):
			// GET a single user — ArmPasswordReset reads it before the merge-PUT.
			_ = json.NewEncoder(w).Encode(map[string]any{"id": p[strings.LastIndex(p, "/")+1:], "username": "priya"})
		case r.Method == http.MethodPut && strings.HasPrefix(p, "/admin/realms/c0/users/"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.updatedActions = nil
			if ra, ok := body["requiredActions"].([]any); ok {
				for _, a := range ra {
					f.updatedActions = append(f.updatedActions, a.(string))
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(p, "/admin/realms/c0/users/"):
			f.deleted = append(f.deleted, p[strings.LastIndex(p, "/")+1:])
			status := f.deleteStatus
			if status == 0 {
				status = http.StatusNoContent
			}
			w.WriteHeader(status)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// directArgs builds a runDirect invocation pointed at the fake Keycloak.
func directArgs(f *fakeKeycloak, extra ...string) []string {
	return append([]string{
		"-username", "priya", "-display-name", "Priya Nadkarni", "-email", "priya@example.com",
		"-keycloak-base", f.srv.URL, "-collective-slug", "c0"}, extra...)
}

func TestRunDirect_HappyPath(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fs := &fakeStore{}
	withFakeStore(t, fs)

	if err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret-pass")); err != nil {
		t.Fatalf("runDirect: %v", err)
	}

	// The Keycloak user carries lastName + the three attributes + the password,
	// all in the single create call.
	u := fk.created
	if u == nil {
		t.Fatalf("no Keycloak user was created")
	}
	if u.Username != "priya" || u.FirstName != "Priya" || u.LastName != "Nadkarni" || !u.Enabled || !u.EmailVerified {
		t.Fatalf("created user wrong: %+v", u)
	}
	if len(u.Credentials) != 1 || u.Credentials[0].Value != "s3cret-pass" || u.Credentials[0].Temporary {
		t.Fatalf("credentials wrong: %+v", u.Credentials)
	}
	if u.Attributes["partner_role"][0] != "partner" || u.Attributes["collective_id"][0] != "c0" {
		t.Fatalf("attributes wrong: %v", u.Attributes)
	}

	// The SAME partner_id must be the Keycloak attribute and the partners row PK
	// — the link the whole identity rests on.
	if fs.provisioned == nil {
		t.Fatalf("no partner rows were provisioned")
	}
	if got, want := u.Attributes["partner_id"][0], fs.provisioned.PartnerID; got != want {
		t.Fatalf("partner_id mismatch: Keycloak %q vs store %q", got, want)
	}
	if fs.provisionedUsername != "priya" || fs.provisionedDisplay != "Priya Nadkarni" {
		t.Fatalf("provisioned identity wrong: %q / %q", fs.provisionedUsername, fs.provisionedDisplay)
	}
	if !fs.verified || !fs.closed {
		t.Fatalf("verify-after must run and the store must be closed (verified=%v closed=%v)", fs.verified, fs.closed)
	}
	if len(fk.deleted) != 0 {
		t.Fatalf("nothing should be rolled back on success, deleted %v", fk.deleted)
	}
	// Without --force-password-reset the credential is permanent — no required action armed.
	if u.Credentials[0].Temporary || len(fk.updatedActions) != 0 {
		t.Fatalf("default must not arm a password reset: temporary=%v armed=%v", u.Credentials[0].Temporary, fk.updatedActions)
	}
}

func TestRunDirect_ForcePasswordReset(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fs := &fakeStore{}
	withFakeStore(t, fs)

	if err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret", "-force-password-reset")); err != nil {
		t.Fatalf("runDirect: %v", err)
	}
	// verify-after must have run (it mints a token with the password, which the
	// UPDATE_PASSWORD required action would block — so arming has to come after).
	if !fs.verified {
		t.Fatalf("verify-after must run before the reset is armed")
	}
	if len(fk.updatedActions) != 1 || fk.updatedActions[0] != "UPDATE_PASSWORD" {
		t.Fatalf("expected UPDATE_PASSWORD armed after verify, got %v", fk.updatedActions)
	}
}

func TestRunDirect_RefusesExistingKeycloakUser(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fk.existingUserID = "u-1"
	fs := &fakeStore{}
	withFakeStore(t, fs)

	err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret"))
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected already-exists refusal, got %v", err)
	}
	if fk.created != nil || fs.provisioned != nil {
		t.Fatalf("nothing must be created on refusal")
	}
}

func TestRunDirect_RefusesExistingPartner(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fs := &fakeStore{existing: &partnerRow{PartnerID: "p-1"}}
	withFakeStore(t, fs)

	err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret"))
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected already-exists refusal, got %v", err)
	}
	if fk.created != nil {
		t.Fatalf("no Keycloak user must be created when the partner row exists")
	}
}

func TestRunDirect_RollsBackKeycloakUserWhenDBFails(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fs := &fakeStore{provisionErr: errors.New("insert partner: boom")}
	withFakeStore(t, fs)

	path := filepath.Join(t.TempDir(), "password")
	err := runDirect(context.Background(), directArgs(fk, "-password-file", path))
	if err == nil || !strings.Contains(err.Error(), "rolled back the Keycloak user") {
		t.Fatalf("expected rollback message, got %v", err)
	}
	// The half-created user must be gone — a login the platform rejects is the
	// exact failure mode this tool exists to prevent.
	if len(fk.deleted) != 1 || fk.deleted[0] != "kc-1" {
		t.Fatalf("deleted = %v, want the created user rolled back", fk.deleted)
	}
	// The password belonged to an account that no longer exists.
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("password file must be removed after a rollback, stat: %v", err)
	}
}

func TestRunDirect_DoubleFailureDemandsManualCleanup(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fk.deleteStatus = http.StatusInternalServerError
	fs := &fakeStore{provisionErr: errors.New("insert partner: boom")}
	withFakeStore(t, fs)

	err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret"))
	if err == nil || !strings.Contains(err.Error(), "manual cleanup needed") {
		t.Fatalf("expected manual-cleanup message, got %v", err)
	}
}

func TestRunDirect_VerifyAfterFailsWhenMappersDidNotFire(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fk.dropAttrs = true // token mints, but without the three attributes
	fs := &fakeStore{}
	withFakeStore(t, fs)

	err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret"))
	if err == nil || !strings.Contains(err.Error(), "verify-after failed") ||
		!strings.Contains(err.Error(), "missing/incorrect attributes") {
		t.Fatalf("expected attribute verify failure, got %v", err)
	}
}

func TestOpenStore_DefaultFailsFastOnBadURL(t *testing.T) {
	// The default seam opens a real pgx pool — a malformed URL must fail at
	// parse time, before any database is involved.
	if _, err := openStore(context.Background(), "://not-a-url"); err == nil {
		t.Fatalf("expected a connect error for a malformed DATABASE_URL")
	}
}

func TestRunDirect_StoreConnectFailureIsFatal(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	prev := openStore
	openStore = func(_ context.Context, _ string) (partnerStore, error) {
		return nil, errors.New("connect to database: refused")
	}
	t.Cleanup(func() { openStore = prev })

	err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret"))
	if err == nil || !strings.Contains(err.Error(), "connect to database") {
		t.Fatalf("expected store connect error, got %v", err)
	}
}

func TestRunDirect_ValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		envPass string
		wantSub string
	}{
		{"bad username", []string{"-username", "Priya!", "-email", "p@x"}, "pw", "lowercase"},
		{"missing email", []string{"-username", "priya"}, "pw", "--email is required"},
		{"missing admin password", []string{"-username", "priya", "-email", "p@x", "-password", "s3cret"}, "", "KEYCLOAK_ADMIN_PASSWORD"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("KEYCLOAK_ADMIN_PASSWORD", c.envPass)
			err := runDirect(context.Background(), c.args)
			if err == nil || !strings.Contains(err.Error(), c.wantSub) {
				t.Fatalf("expected error containing %q, got %v", c.wantSub, err)
			}
		})
	}
}

func TestRunDirect_CollectiveAdminFlag(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fs := &fakeStore{}
	withFakeStore(t, fs)

	if err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret", "-collective-admin")); err != nil {
		t.Fatalf("runDirect: %v", err)
	}
	if !fs.provisionedAdmin {
		t.Fatalf("expected collective.admin to be requested in ProvisionPartner")
	}
	if !fs.verifiedAdmin {
		t.Fatalf("expected collective.admin=true forwarded to VerifyPartner")
	}
}

func TestRunDirect_NoCollectiveAdminByDefault(t *testing.T) {
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	fk := newFakeKeycloak(t)
	fs := &fakeStore{}
	withFakeStore(t, fs)

	if err := runDirect(context.Background(), directArgs(fk, "-password", "s3cret")); err != nil {
		t.Fatalf("runDirect: %v", err)
	}
	if fs.provisionedAdmin {
		t.Fatalf("collective.admin must NOT be requested in ProvisionPartner without the flag")
	}
	if fs.verifiedAdmin {
		t.Fatalf("collective.admin must NOT be forwarded to VerifyPartner without the flag")
	}
}

// captureStdout returns everything fn prints.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = prev }()
	fn()
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRunDirect_GeneratedPasswordGoesToFileNotOutput(t *testing.T) {
	for name, extra := range map[string][]string{"permanent": nil, "one-time": {"-force-password-reset"}} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
			fk := newFakeKeycloak(t)
			withFakeStore(t, &fakeStore{})
			path := filepath.Join(t.TempDir(), "password")

			var err error
			out := captureStdout(t, func() {
				err = runDirect(context.Background(), directArgs(fk, append(extra, "-password-file", path)...))
			})
			if err != nil {
				t.Fatalf("runDirect: %v", err)
			}
			want := fk.created.Credentials[0].Value
			got, err := os.ReadFile(path)
			if err != nil || string(got) != want+"\n" {
				t.Fatalf("password file does not hold the account's password (err %v)", err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("mode = %v (err %v), want 0600", info.Mode().Perm(), err)
			}
			if strings.Contains(out, want) {
				t.Fatalf("the generated password was printed")
			}
			if !strings.Contains(out, path) {
				t.Fatalf("output must say where the password is:\n%s", out)
			}
		})
	}
}

// Nothing may be created when there is nowhere safe to put the password.
func TestRunDirect_PasswordFileRefusals(t *testing.T) {
	existing := filepath.Join(t.TempDir(), "taken")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"generated without a file", nil, "--password-file is required"},
		{"file with a supplied password", []string{"-password", "s3cret", "-password-file", existing}, "only for a generated password"},
		{"file already exists", []string{"-password-file", existing}, "create password file"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
			fk := newFakeKeycloak(t)
			withFakeStore(t, &fakeStore{})

			err := runDirect(context.Background(), directArgs(fk, c.args...))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if fk.created != nil {
				t.Fatalf("no user may be created")
			}
			if got, _ := os.ReadFile(existing); string(got) != "keep" {
				t.Fatalf("an existing file must be left alone")
			}
		})
	}
}

func TestGeneratePassword(t *testing.T) {
	a, err := generatePassword()
	if err != nil {
		t.Fatalf("generatePassword: %v", err)
	}
	b, _ := generatePassword()
	if len(a) != 32 { // 24 random bytes, base64url, no padding
		t.Fatalf("len = %d, want 32", len(a))
	}
	if a == b {
		t.Fatalf("two generated passwords were identical")
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("password %q is not URL-safe", a)
	}
}

func TestDisplayNameOrUser(t *testing.T) {
	if got := displayNameOrUser("  Priya Nadkarni  ", "priya"); got != "Priya Nadkarni" {
		t.Fatalf("got %q", got)
	}
	if got := displayNameOrUser("   ", "priya"); got != "priya" {
		t.Fatalf("got %q, want the username fallback", got)
	}
}
