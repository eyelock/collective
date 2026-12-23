// Package partyclient is the gateway client for the registry's internal
// parties read (ADR-0084 §5, first live caller — ADR-0087; extracted
// ADR-0176 Tier 1).
//
//	GET {REGISTRY_URL}/v1/internal/contexts/{kind}/{id}/parties
//
// Auth is a collective-signed call-token (ADR-0032/0038) minted for the
// `collective:internal/parties` audience; the registry resolves within the
// collective the token asserts (ADR-0014), so the caller passes the collective
// UUID into the claims, never a query param.
package partyclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/auth"
)

// Audience mirrors the registry's constant (party_internal.go) — exported so
// tests can verify a minted call-token registry-side without duplicating the
// literal.
const Audience = "collective:internal/parties"

// Checker answers "is this partner a party to this context?" via the central
// resolver (ADR-0084) — the seam handlers depend on so authorization can be
// unit-tested with a fake.
type Checker interface {
	// IsParty reports membership. An absent context (or unknown kind) is a clean
	// "not a party" — the silent-denial shape — not an error.
	IsParty(ctx context.Context, collectiveID, contextKind, contextID, partnerID string) (bool, error)
}

// Client is the HTTP-backed Checker.
type Client struct {
	BaseURL string
	Signer  *auth.Signer
	HTTP    *http.Client
}

// callTokenTTL bounds the token to the lifetime of one internal read.
const callTokenTTL = 30 * time.Second

func (pc *Client) IsParty(ctx context.Context, collectiveID, contextKind, contextID, partnerID string) (bool, error) {
	if partnerID == "" {
		return false, nil
	}
	// CollectiveID scopes the resolve (ADR-0014); CallerPartnerID names whose
	// membership is being asked — both REQUIRED by the call-token verifier.
	tok, err := pc.Signer.Mint(auth.CallTokenClaims{
		RequestID:       uuid.NewString(),
		CollectiveID:    collectiveID,
		CallerPartnerID: partnerID,
	}, Audience, callTokenTTL)
	if err != nil {
		return false, fmt.Errorf("parties call-token mint: %w", err)
	}
	u := fmt.Sprintf("%s/v1/internal/contexts/%s/%s/parties",
		strings.TrimRight(pc.BaseURL, "/"),
		url.PathEscape(contextKind), url.PathEscape(contextID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := pc.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		var out struct {
			Parties []string `json:"parties"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return false, fmt.Errorf("parties response decode: %w", err)
		}
		for _, p := range out.Parties {
			if p == partnerID {
				return true, nil
			}
		}
		return false, nil
	case http.StatusNotFound:
		// Absent context — admits no one (the registry's silent-denial shape).
		return false, nil
	default:
		return false, fmt.Errorf("registry parties read %d: %s", resp.StatusCode, string(body))
	}
}
