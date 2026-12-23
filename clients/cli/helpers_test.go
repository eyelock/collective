package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"testing"
)

func makeJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(payload) + ".sig"
}

func TestEnv(t *testing.T) {
	const key = "COLLECTIVE_CLI_ENV_TEST"
	t.Run("unset returns default", func(t *testing.T) {
		if got := env(key, "def"); got != "def" {
			t.Errorf("env = %q, want def", got)
		}
	})
	t.Run("empty returns default", func(t *testing.T) {
		t.Setenv(key, "")
		if got := env(key, "def"); got != "def" {
			t.Errorf("env = %q, want def", got)
		}
	})
	t.Run("set returns value", func(t *testing.T) {
		t.Setenv(key, "val")
		if got := env(key, "def"); got != "val" {
			t.Errorf("env = %q, want val", got)
		}
	})
}

func TestURLHelpers(t *testing.T) {
	// Overrides win and trailing slashes are trimmed where the helper trims.
	t.Run("trimmed overrides", func(t *testing.T) {
		t.Setenv("CONCIERGE_URL", "http://c:7200/")
		t.Setenv("METER_URL", "http://m:7300/")
		t.Setenv("REGISTRY_URL", "http://r:7101/")
		if got := conciergeURL(); got != "http://c:7200" {
			t.Errorf("conciergeURL = %q", got)
		}
		if got := meterURL(); got != "http://m:7300" {
			t.Errorf("meterURL = %q", got)
		}
		if got := registryURL(); got != "http://r:7101" {
			t.Errorf("registryURL = %q", got)
		}
	})
	t.Run("plain overrides", func(t *testing.T) {
		t.Setenv("KEYCLOAK_URL", "http://kc:8080")
		t.Setenv("REALM", "myrealm")
		t.Setenv("CLIENT_ID", "mycli")
		if keycloakURL() != "http://kc:8080" || realm() != "myrealm" || clientID() != "mycli" {
			t.Errorf("url helpers: %q %q %q", keycloakURL(), realm(), clientID())
		}
	})
	t.Run("defaults are non-empty", func(t *testing.T) {
		for name, fn := range map[string]func() string{
			"keycloakURL": keycloakURL, "realm": realm, "clientID": clientID,
			"conciergeURL": conciergeURL, "meterURL": meterURL, "registryURL": registryURL,
		} {
			if fn() == "" {
				t.Errorf("%s default is empty", name)
			}
		}
	})
}

func TestConfigDirAndTokenPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("COLLECTIVE_CONFIG_DIR", dir)
	if got := configDir(); got != dir {
		t.Errorf("configDir = %q, want %q", got, dir)
	}
	if got := tokenPath(); got != dir+"/token" {
		t.Errorf("tokenPath = %q, want %q/token", got, dir)
	}
}

func TestSaveLoadToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	t.Run("not logged in", func(t *testing.T) {
		if _, err := loadToken(); err == nil {
			t.Error("expected error when no token file exists")
		}
	})
	t.Run("round trip with trim", func(t *testing.T) {
		if err := saveToken("  abc.def.ghi  \n"); err != nil {
			t.Fatalf("saveToken: %v", err)
		}
		got, err := loadToken()
		if err != nil {
			t.Fatalf("loadToken: %v", err)
		}
		if got != "abc.def.ghi" {
			t.Errorf("loadToken = %q, want trimmed token", got)
		}
	})
}

func TestCliIdentity(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())

	t.Run("valid token", func(t *testing.T) {
		tok := makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0"})
		if err := saveToken(tok); err != nil {
			t.Fatal(err)
		}
		pid, cid, err := cliIdentity()
		if err != nil || pid != "p-1" || cid != "c0" {
			t.Errorf("cliIdentity = (%q,%q,%v)", pid, cid, err)
		}
	})
	t.Run("missing claims", func(t *testing.T) {
		_ = saveToken(makeJWT(t, map[string]any{"partner_id": "p-1"})) // no collective_id
		if _, _, err := cliIdentity(); err == nil {
			t.Error("expected error for missing collective_id")
		}
	})
	t.Run("malformed token", func(t *testing.T) {
		_ = saveToken("not.a.jwt.with.too.many.parts")
		if _, _, err := cliIdentity(); err == nil {
			t.Error("expected error for malformed token")
		}
	})
}

func TestCliUsername(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	t.Run("present", func(t *testing.T) {
		_ = saveToken(makeJWT(t, map[string]any{"preferred_username": "sam"}))
		u, err := cliUsername()
		if err != nil || u != "sam" {
			t.Errorf("cliUsername = (%q,%v)", u, err)
		}
	})
	t.Run("absent", func(t *testing.T) {
		_ = saveToken(makeJWT(t, map[string]any{"partner_id": "p-1"}))
		if _, err := cliUsername(); err == nil {
			t.Error("expected error when preferred_username missing")
		}
	})
}

func TestPrintOrFail(t *testing.T) {
	tests := []struct {
		name    string
		body    []byte
		status  int
		wantErr bool
	}{
		{"2xx json ok", []byte(`{"ok":true}`), 200, false},
		{"201 ok", []byte(`{"id":1}`), 201, false},
		{"non-json 2xx ok", []byte(`plain text`), 200, false},
		{"4xx errors", []byte(`{"error":"bad"}`), 400, true},
		{"5xx errors", []byte(`{}`), 503, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := printOrFail(tt.body, tt.status); (err != nil) != tt.wantErr {
				t.Errorf("printOrFail(status=%d) err=%v, wantErr=%v", tt.status, err, tt.wantErr)
			}
		})
	}
}

func TestFlagWasSet(t *testing.T) {
	mk := func() *flag.FlagSet {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.String("name", "", "")
		fs.Bool("force", false, "")
		return fs
	}
	t.Run("set flag detected", func(t *testing.T) {
		fs := mk()
		_ = fs.Parse([]string{"-name", "x"})
		if !flagWasSet(fs, "name") {
			t.Error("expected name to be set")
		}
		if flagWasSet(fs, "force") {
			t.Error("force was not passed")
		}
	})
	t.Run("zero-value set still detected", func(t *testing.T) {
		fs := mk()
		_ = fs.Parse([]string{"-name", ""}) // explicitly passed, empty value
		if !flagWasSet(fs, "name") {
			t.Error("explicitly-passed empty flag should count as set")
		}
	})
}
