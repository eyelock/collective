package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// jwtClaims is the subset of a partner token we verify after minting in direct
// mode — the three attributes that must be present (ADR-0010) plus the username.
type jwtClaims struct {
	PartnerID     string `json:"partner_id"`
	PartnerRole   string `json:"partner_role"`
	CollectiveID  string `json:"collective_id"`
	PreferredUser string `json:"preferred_username"`
}

// decodeJWTClaims reads the claim set out of a JWT WITHOUT verifying its
// signature. This is sound for verify-after: the tool just minted this token
// from Keycloak over TLS-or-localhost and only needs to confirm the attribute
// MAPPERS fired (i.e. the user's attributes reached the token). Trust is not
// being established here — correctness of our own write is.
func decodeJWTClaims(token string) (jwtClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return jwtClaims{}, fmt.Errorf("not a JWT (expected 3 dot-separated parts, got %d)", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return jwtClaims{}, fmt.Errorf("decode JWT payload: %w", err)
	}
	var c jwtClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return jwtClaims{}, fmt.Errorf("parse JWT payload: %w", err)
	}
	return c, nil
}

// missingAttrs reports which of the three required attributes are absent from a
// freshly-minted token. Used by direct mode to PROVE the mappers fired; a
// non-empty result is a hard failure (the user would be a phantom — a Keycloak
// login that the platform rejects, exactly the priya failure mode).
func missingAttrs(c jwtClaims, wantPartnerID, wantCollectiveSlug string) []string {
	var missing []string
	if c.PartnerID == "" {
		missing = append(missing, "partner_id")
	} else if c.PartnerID != wantPartnerID {
		missing = append(missing, fmt.Sprintf("partner_id (got %q, want %q)", c.PartnerID, wantPartnerID))
	}
	if c.PartnerRole == "" {
		missing = append(missing, "partner_role")
	}
	if c.CollectiveID == "" {
		missing = append(missing, "collective_id")
	} else if c.CollectiveID != wantCollectiveSlug {
		missing = append(missing, fmt.Sprintf("collective_id (got %q, want %q)", c.CollectiveID, wantCollectiveSlug))
	}
	return missing
}
