// The internal check the gateway makes of an evals:run token (ADR-0198).
//
//	POST /v1/internal/evals-tokens/check {"token": "cpt_…"}
//
// Auth is call-token only. The token rides in the body, so that it is in no
// address and no log. The member and the collective are the token owner's, never
// the caller's claim. Nothing is cached, so a revoked token or a deactivated
// member is refused at the next request.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// internalEvalsTokenAudience is the call-token `aud` for this check.
const internalEvalsTokenAudience = "collective:internal/evals-token"

func (s *server) handleInternalEvalsTokenCheck(w http.ResponseWriter, r *http.Request) {
	if s.callTokens == nil {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal auth unavailable"})
		return
	}
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if _, ok := s.callTokens.VerifyCallToken(r, raw, internalEvalsTokenAudience); !ok {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal service auth failed"})
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || !strings.HasPrefix(req.Token, tokenPrefix) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "no usable evals token"})
		return
	}
	sum := sha256.Sum256([]byte(req.Token))
	owner, err := s.tokens.LookupEvalsToken(r.Context(), hex.EncodeToString(sum[:]))
	if err != nil {
		s.logger.Error("evals token lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if owner == nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "no usable evals token"})
		return
	}
	respondJSON(w, http.StatusOK, owner)
}
