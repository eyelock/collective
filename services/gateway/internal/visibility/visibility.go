// Package visibility is the gateway client for the registry's internal
// visibility reads (ADR-0099 §4; extracted ADR-0176 Tier 1).
//
//	GET {REGISTRY_URL}/v1/internal/members/{id}/standing
//	GET {REGISTRY_URL}/v1/internal/members/{viewer}/visible/{target}
//
// Auth mirrors internal/partyclient: a collective-signed call-token
// (ADR-0032/0038) minted for the visibility audience; the registry resolves
// within the collective the token asserts (ADR-0014).
package visibility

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

// Audience mirrors the registry's constant (visibility_internal.go).
const Audience = "collective:internal/visibility"

// Checker answers ADR-0099 standing/visibility questions via the registry —
// the seam handlers depend on so guards can be unit-tested with a fake.
type Checker interface {
	// VisibleTo reports whether target is openable to viewer. Fail-closed:
	// errors deny.
	VisibleTo(ctx context.Context, collectiveID, viewerID, targetID string) (bool, error)
	// Standing reports 'partner', 'associate' or 'former' for a member.
	Standing(ctx context.Context, collectiveID, partnerID string) (string, error)
}

// Client is the HTTP-backed Checker.
type Client struct {
	BaseURL string
	Signer  *auth.Signer
	HTTP    *http.Client
}

// callTokenTTL bounds the token to the lifetime of one internal read.
const callTokenTTL = 30 * time.Second

func (vc *Client) get(ctx context.Context, collectiveID, callerID, path string, out any) error {
	tok, err := vc.Signer.Mint(auth.CallTokenClaims{
		RequestID:       uuid.NewString(),
		CollectiveID:    collectiveID,
		CallerPartnerID: callerID,
	}, Audience, callTokenTTL)
	if err != nil {
		return fmt.Errorf("visibility call-token mint: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(vc.BaseURL, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := vc.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry visibility read %d: %s", resp.StatusCode, string(body))
	}
	return json.Unmarshal(body, out)
}

func (vc *Client) VisibleTo(ctx context.Context, collectiveID, viewerID, targetID string) (bool, error) {
	if viewerID == "" || targetID == "" {
		return false, nil
	}
	if viewerID == targetID {
		return true, nil
	}
	var out struct {
		Visible bool `json:"visible"`
	}
	path := fmt.Sprintf("/v1/internal/members/%s/visible/%s", url.PathEscape(viewerID), url.PathEscape(targetID))
	if err := vc.get(ctx, collectiveID, viewerID, path, &out); err != nil {
		return false, err
	}
	return out.Visible, nil
}

func (vc *Client) Standing(ctx context.Context, collectiveID, partnerID string) (string, error) {
	if partnerID == "" {
		return "", fmt.Errorf("standing read: no partner id")
	}
	var out struct {
		Standing string `json:"standing"`
	}
	if err := vc.get(ctx, collectiveID, partnerID, "/v1/internal/members/"+url.PathEscape(partnerID)+"/standing", &out); err != nil {
		return "", err
	}
	return out.Standing, nil
}
