// The evals:run access token (ADR-0198): the one way into the gateway with a
// token that isn't a sign-in. It opens the eval run routes and no other, so it
// has its own wrapper and the shared sign-in check does not know it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

const (
	accessTokenPrefix = "cpt_"

	// internalEvalsTokenAudience is the call-token aud of the registry's check.
	internalEvalsTokenAudience = "collective:internal/evals-token"
	evalsTokenCheckTTL         = 30 * time.Second
	// evalsSessionTTL is the life of the sign-in the gateway makes for its own
	// calls on behalf of the token's member. It never leaves the platform.
	evalsSessionTTL = 5 * time.Minute

	evalsTokenRefused   = "this token can't be used to run evals: it may be revoked or ended, or not an evals:run token"
	evalsTokenNeedsMax  = "The run didn't start: a run started with an evals token needs max_cost_usd."
	evalsTokenNotWired  = "evals tokens aren't available"
	evalsTokenCheckFail = "could not check the token"
)

var errEvalsTokenRefused = errors.New("no usable evals token")

// evalsTokenOwner is a usable token and the member who made it.
type evalsTokenOwner struct {
	TokenID        string `json:"token_id"`
	TokenName      string `json:"token_name"`
	PartnerID      string `json:"partner_id"`
	Username       string `json:"username"`
	CollectiveID   string `json:"collective_id"`
	CollectiveSlug string `json:"collective_slug"`
}

type evalsTokenChecker interface {
	CheckEvalsToken(ctx context.Context, token string) (evalsTokenOwner, error)
}

// evalRoute serves one of the eval run routes to a signed-in member, as every
// other route does, or to an evals token. Wrap nothing else in it: the routes it
// wraps are the whole of what a stolen evals token can do.
func (s *server) evalRoute(signedIn func(http.Handler) http.Handler, next http.HandlerFunc) http.Handler {
	member := signedIn(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, errMsg := auth.ExtractBearer(r.Header.Get("Authorization"))
		if errMsg != "" || !strings.HasPrefix(raw, accessTokenPrefix) {
			member.ServeHTTP(w, r)
			return
		}
		deny := func(status int, why string) {
			httpx.RespondJSON(w, status, map[string]string{"status": "denied", "reason": why, "error": why})
		}
		if s.evalsTokens == nil || s.signer == nil {
			deny(http.StatusServiceUnavailable, evalsTokenNotWired)
			return
		}
		owner, err := s.evalsTokens.CheckEvalsToken(r.Context(), raw)
		if errors.Is(err, errEvalsTokenRefused) {
			deny(http.StatusUnauthorized, evalsTokenRefused)
			return
		}
		if err != nil {
			s.logger.Error("evals token check failed", "err", err)
			deny(http.StatusServiceUnavailable, evalsTokenCheckFail)
			return
		}
		session, err := s.signer.MintMemberToken(auth.MemberTokenClaims{
			PartnerID: owner.PartnerID, CollectiveID: owner.CollectiveID, CollectiveSlug: owner.CollectiveSlug,
			Username: owner.Username, Tier: "associate",
		}, evalsSessionTTL)
		if err != nil {
			s.logger.Error("evals token sign-in mint failed", "err", err)
			deny(http.StatusServiceUnavailable, evalsTokenCheckFail)
			return
		}
		// From here the request is the member's, through the same sign-in check,
		// and marked so that the handlers hold it to the token's limits.
		as := r.Clone(authctx.WithEvalsToken(r.Context(), authctx.EvalsTokenRef{ID: owner.TokenID, Name: owner.TokenName}))
		as.Header.Set("Authorization", "Bearer "+session)
		member.ServeHTTP(w, as)
	})
}

// requireMaxCost refuses a run started with an evals token that states no
// maximum cost, so that a script can't skip it (ADR-0198).
func requireMaxCost(w http.ResponseWriter, r *http.Request, sent runStart) bool {
	if _, byToken := authctx.EvalsToken(r.Context()); byToken && sent.MaxCost.usd == nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": evalsTokenNeedsMax})
		return false
	}
	return true
}

// CheckEvalsToken asks the registry who an evals token belongs to. The token
// goes in the body, never in the address, and no error carries it.
func (rc *registryClient) CheckEvalsToken(ctx context.Context, token string) (evalsTokenOwner, error) {
	var owner evalsTokenOwner
	// The collective is not known before the token is: the registry takes it
	// from the token's owner and ignores this one.
	call, err := rc.signer.Mint(auth.CallTokenClaims{
		RequestID: uuid.NewString(), CollectiveID: uuid.Nil.String(),
	}, internalEvalsTokenAudience, evalsTokenCheckTTL)
	if err != nil {
		return owner, fmt.Errorf("evals-token call-token mint: %w", err)
	}
	body, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return owner, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(rc.baseURL, "/")+"/v1/internal/evals-tokens/check", bytes.NewReader(body))
	if err != nil {
		return owner, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+call)
	resp, err := rc.http.Do(req)
	if err != nil {
		return owner, err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return owner, err
	}
	// Only the check's own 404 refuses the token; a bare one is a registry
	// without the route.
	if resp.StatusCode == http.StatusNotFound && bytes.Contains(answer, []byte("no usable evals token")) {
		return owner, errEvalsTokenRefused
	}
	if resp.StatusCode != http.StatusOK {
		return owner, fmt.Errorf("registry evals-token check %d", resp.StatusCode)
	}
	if err := json.Unmarshal(answer, &owner); err != nil {
		return owner, fmt.Errorf("registry evals-token decode: %w", err)
	}
	if owner.PartnerID == "" || owner.CollectiveSlug == "" {
		return owner, errors.New("registry evals-token check named no member")
	}
	return owner, nil
}

// runToken is the evals token a run was started with, both empty for a run a
// member signed in to start or a scheduled one. The run keeps it, so that a
// member can see which token spent the money, also after it is revoked.
type runToken struct {
	TokenID   string `json:"token_id,omitempty"`
	TokenName string `json:"token_name,omitempty"`
}

func tokenOfRun(ctx context.Context) runToken {
	ref, _ := authctx.EvalsToken(ctx)
	return runToken{TokenID: ref.ID, TokenName: ref.Name}
}
