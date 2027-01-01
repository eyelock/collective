package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/memberoffboard"
	"github.com/eyelock/collective/services/gateway/internal/perms"
)

// Matches services/registry response shape.
type registryAgent struct {
	ID             string `json:"agent_id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	Classification string `json:"classification"`
	// OwnerScope is 'partner' or 'collective' (ADR-0094). A collective-owned
	// agent has an empty OwnerPartner/OwnerUsername — billing/attribution falls
	// to the CALLING partner and the approval gate is exempt.
	OwnerScope    string `json:"owner_scope"`
	OwnerPartner  string `json:"owner_partner"`
	OwnerUsername string `json:"owner_username"`
	// LLM behaviour. Empty SystemPrompt → fall back to canned invocation.
	SystemPrompt  string `json:"system_prompt"`
	ResponseField string `json:"response_field"`
	// Per-agent vendor/model pin (FR66, ADR-0119 §3). Empty → inherit the
	// collective default → platform env. The dispatch resolver consumes these;
	// before ADR-0119 the gateway never read them, so per-agent model was inert.
	PreferredVendor string `json:"preferred_vendor"`
	PreferredModel  string `json:"preferred_model"`
	// Partner-hosted runtime (ADR-0026/0038). Empty → local/concierge path;
	// set → dispatch to the Partner runtime instead of invokeAgent.
	RuntimeURL string `json:"runtime_url"`
	// Interaction approval gate (FR31, ADR-0054). When true, a qualifying
	// assistant/runtime interaction is parked as pending_approval instead of
	// invoked; the owner approves or stops it.
	RequiresApproval bool `json:"requires_approval"`
}

type registryAccessDecision struct {
	Allowed bool   `json:"allowed"`
	Level   string `json:"level"`
	Reason  string `json:"reason"`
}

type registryAccessResponse struct {
	Agent  registryAgent          `json:"agent"`
	Access registryAccessDecision `json:"access"`
	// Manages says the caller can edit the agent. Set only by ResolveEditor.
	Manages bool `json:"manages"`
	// MemberAccess says whether a member with no grant of their own can ask the
	// agent: "everyone", "named_members" or "nobody". Set only for an editor.
	MemberAccess string `json:"member_access,omitempty"`
}

var errAgentNotFound = errors.New("agent not found")

// accessResolver resolves agent metadata + the caller's ACL decision in one
// hop. The production implementation is *registryClient (an HTTP call to the
// registry service); handleInteract depends on this interface (ADR-0030) so
// its engagement-level routing can be unit-tested with a fake decision.
type accessResolver interface {
	ResolveAccess(ctx context.Context, collectiveSlug, agentID, callerID string) (*registryAccessResponse, error)
}

// agentEditorResolver answers whether the caller can edit the agent, with the
// registry's rule for who may read its prompt.
type agentEditorResolver interface {
	ResolveEditor(ctx context.Context, collectiveSlug, agentID, callerID string) (*registryAccessResponse, error)
}

// internalOffboardAudiencePrefix plus the action (deactivate, reactivate,
// purge) is the call-token aud for that offboard internal hop.
const internalOffboardAudiencePrefix = "collective:internal/offboard/"

// offboardCallTokenTTL bounds the token to one internal write.
const offboardCallTokenTTL = 30 * time.Second

// internalAgentRunAudience is the call-token aud of the registry's internal
// agent read; agentRunCallTokenTTL bounds the token to that one read.
const (
	internalAgentRunAudience = "collective:internal/agent-run"
	agentRunCallTokenTTL     = 30 * time.Second
)

type registryClient struct {
	baseURL string
	signer  *auth.Signer
	http    *http.Client
	// collectives turns the caller's collective slug into the id a call-token carries.
	collectives collective.Resolver
}

// registryClient satisfies perms.Checker structurally (internal/perms.go
// declares the interface; the implementation stays here since ResolveAccess's
// registryAgent-carrying signature is out of scope for that extraction).
var _ perms.Checker = (*registryClient)(nil)

// ResolveAccess reads the agent and the caller's ACL decision over the
// registry's internal route. The caller's own token does not earn the prompt or
// runtime address, so the gateway authenticates as itself with a call-token
// naming the collective and the caller. There is deliberately no fallback to the
// public read: an agent without its prompt would answer with the canned reply.
func (rc *registryClient) ResolveAccess(ctx context.Context, collectiveSlug, agentID, callerID string) (*registryAccessResponse, error) {
	return rc.readAgent(ctx, collectiveSlug, agentID, callerID, "")
}

// ResolveEditor is ResolveAccess that also sets Manages. A registry that does
// not answer it leaves Manages false, so the caller is refused.
func (rc *registryClient) ResolveEditor(ctx context.Context, collectiveSlug, agentID, callerID string) (*registryAccessResponse, error) {
	return rc.readAgent(ctx, collectiveSlug, agentID, callerID, "?editor=1")
}

func (rc *registryClient) readAgent(ctx context.Context, collectiveSlug, agentID, callerID, query string) (*registryAccessResponse, error) {
	collectiveID, err := rc.collectives.Resolve(ctx, collectiveSlug)
	if err != nil {
		return nil, fmt.Errorf("resolve collective: %w", err)
	}
	tok, err := rc.signer.Mint(auth.CallTokenClaims{
		RequestID:       uuid.NewString(),
		CollectiveID:    collectiveID,
		CollectiveSlug:  collectiveSlug,
		CallerPartnerID: callerID,
	}, internalAgentRunAudience, agentRunCallTokenTTL)
	if err != nil {
		return nil, fmt.Errorf("agent-run call-token mint: %w", err)
	}
	u := fmt.Sprintf("%s/v1/internal/agents/%s/access",
		strings.TrimRight(rc.baseURL, "/"),
		url.PathEscape(agentID)) + query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := rc.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		var ar registryAccessResponse
		if err := json.Unmarshal(body, &ar); err != nil {
			return nil, fmt.Errorf("registry response decode: %w", err)
		}
		return &ar, nil
	case http.StatusNotFound:
		// Only the handler's own 404 means the agent is missing; a bare one is a
		// registry without this route, which is an outage to report as one.
		if !strings.Contains(string(body), "agent not found") {
			return nil, fmt.Errorf("registry 404: %s", string(body))
		}
		return nil, errAgentNotFound
	default:
		return nil, fmt.Errorf("registry %d: %s", resp.StatusCode, string(body))
	}
}

// CollectiveAllowsNative asks the registry whether the collective permits Native
// runtime mode (its Partner-owning role grants skill:set-native). The live
// collective cap (ADR-0138): resolved each run, never stored. Forwards the
// caller's JWT (ADR-0031). Fail-open semantics are the CALLER's concern — the
// resolver fails CLOSED to Sovereign on any error, so a registry blip never
// silently promotes a skill to Native.
func (rc *registryClient) CollectiveAllowsNative(ctx context.Context, collectiveSlug string) (bool, error) {
	// Collective is derived from the forwarded JWT registry-side (ADR-0031), so
	// the slug rides only in the Authorization token, not the path.
	_ = collectiveSlug
	u := fmt.Sprintf("%s/v1/collectives/skills-native-allowed",
		strings.TrimRight(rc.baseURL, "/"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	if tok := authctx.Token(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := rc.http.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("registry native-allowed %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Allowed bool `json:"allowed"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return false, fmt.Errorf("registry native-allowed decode: %w", err)
	}
	return out.Allowed, nil
}

// HasPermission asks the registry's RBAC decision endpoint, forwarding the
// caller's verified JWT (ADR-0031) and naming subject + scope explicitly.
func (rc *registryClient) HasPermission(ctx context.Context, collectiveSlug, partnerID, permission, scopeType, scopeID string) (bool, error) {
	u := fmt.Sprintf("%s/v1/permissions/check?collective_id=%s&partner_id=%s&permission=%s&scope_type=%s&scope_id=%s",
		strings.TrimRight(rc.baseURL, "/"),
		url.QueryEscape(collectiveSlug), url.QueryEscape(partnerID),
		url.QueryEscape(permission), url.QueryEscape(scopeType), url.QueryEscape(scopeID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	if tok := authctx.Token(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := rc.http.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("registry permission check %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Allowed bool `json:"allowed"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return false, fmt.Errorf("registry permission response decode: %w", err)
	}
	return out.Allowed, nil
}

// registryClient satisfies memberoffboard.Offboarder structurally (the
// interface is declared in internal/memberoffboard — the gateway calls these
// after it has handled the Keycloak side, ADR-0142).
var _ memberoffboard.Offboarder = (*registryClient)(nil)

func (rc *registryClient) DeactivateMemberDB(ctx context.Context, collectiveID, actorID, partnerID, reasonCategory, reasonNote string) (int, error) {
	return rc.memberOffboardCall(ctx, http.MethodPost, partnerID, "deactivate", collectiveID, actorID, reasonCategory, reasonNote)
}

func (rc *registryClient) ReactivateMemberDB(ctx context.Context, collectiveID, actorID, partnerID string) (int, error) {
	return rc.memberOffboardCall(ctx, http.MethodPost, partnerID, "reactivate", collectiveID, actorID, "", "")
}

func (rc *registryClient) PurgeMemberDB(ctx context.Context, collectiveID, actorID, partnerID string) (int, error) {
	return rc.memberOffboardCall(ctx, http.MethodDelete, partnerID, "purge", collectiveID, actorID, "", "")
}

func (rc *registryClient) memberOffboardCall(ctx context.Context, method, partnerID, action, collectiveID, actorID, reasonCategory, reasonNote string) (int, error) {
	base := strings.TrimRight(rc.baseURL, "/") + "/v1/internal/members/" + url.PathEscape(partnerID)
	u := base
	if method != http.MethodDelete { // purge is DELETE on the member itself
		u = base + "/" + action
	}
	body, _ := json.Marshal(map[string]string{
		"collective_id":    collectiveID,
		"actor_partner_id": actorID,
		"reason_category":  reasonCategory,
		"reason_note":      reasonNote,
	})
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	// Internal hop requires a call-token so the registry auth middleware lets
	// the request through (same pattern as visibilityClient / partyClient).
	tok, err := rc.signer.Mint(auth.CallTokenClaims{
		RequestID:       uuid.NewString(),
		CollectiveID:    collectiveID,
		CallerPartnerID: partnerID,
	}, internalOffboardAudiencePrefix+action, offboardCallTokenTTL)
	if err != nil {
		return 0, fmt.Errorf("offboard call-token mint: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := rc.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, nil
}
