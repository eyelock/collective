package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// makeToken builds an unsigned-but-well-formed JWT (header.payload.sig) carrying
// the given claims — enough to exercise decodeJWTClaims, which never checks the
// signature.
func makeToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	pj, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(pj)
	return hdr + "." + payload + ".sig"
}

func TestDecodeJWTClaims(t *testing.T) {
	tok := makeToken(t, map[string]any{
		"partner_id":         "pid-1",
		"partner_role":       "partner",
		"collective_id":      "c0",
		"preferred_username": "priya",
	})
	c, err := decodeJWTClaims(tok)
	if err != nil {
		t.Fatalf("decodeJWTClaims: %v", err)
	}
	if c.PartnerID != "pid-1" || c.PartnerRole != "partner" || c.CollectiveID != "c0" || c.PreferredUser != "priya" {
		t.Fatalf("decoded claims wrong: %+v", c)
	}
}

func TestDecodeJWTClaims_Malformed(t *testing.T) {
	for _, bad := range []string{"", "onlyonepart", "two.parts", "a.!!!.c"} {
		if _, err := decodeJWTClaims(bad); err == nil {
			t.Fatalf("decodeJWTClaims(%q) expected error", bad)
		}
	}
}

func TestMissingAttrs(t *testing.T) {
	full := jwtClaims{PartnerID: "pid-1", PartnerRole: "partner", CollectiveID: "c0"}
	if got := missingAttrs(full, "pid-1", "c0"); len(got) != 0 {
		t.Fatalf("expected no missing attrs, got %v", got)
	}

	// Missing each attribute is flagged.
	if got := missingAttrs(jwtClaims{PartnerRole: "partner", CollectiveID: "c0"}, "pid-1", "c0"); !contains(got, "partner_id") {
		t.Fatalf("expected partner_id missing, got %v", got)
	}
	if got := missingAttrs(jwtClaims{PartnerID: "pid-1", CollectiveID: "c0"}, "pid-1", "c0"); !contains(got, "partner_role") {
		t.Fatalf("expected partner_role missing, got %v", got)
	}
	if got := missingAttrs(jwtClaims{PartnerID: "pid-1", PartnerRole: "partner"}, "pid-1", "c0"); !contains(got, "collective_id") {
		t.Fatalf("expected collective_id missing, got %v", got)
	}

	// Wrong values are flagged with a mismatch note (catches a stale/cross-wired token).
	got := missingAttrs(jwtClaims{PartnerID: "other", PartnerRole: "partner", CollectiveID: "c0"}, "pid-1", "c0")
	if len(got) == 0 || !strings.Contains(got[0], "partner_id") {
		t.Fatalf("expected partner_id mismatch flagged, got %v", got)
	}
}

func contains(ss []string, sub string) bool {
	for _, s := range ss {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
