// The internal parties read (ADR-0084 §5).
//
//	GET /v1/internal/contexts/{kind}/{id}/parties  →  {"parties": ["<uuid>", ...]}
//
// One front door so gateway/notifier/web stop hand-rolling "who are the parties?".
// {id} is the PUBLIC context id for the kind (the resolver verifies the table +
// id-discipline per kind). 404 when the context does not exist (or carries no
// parties) — the same silent-denial shape the rest of the spine uses.
//
// Auth is call-token only (ADR-0026/ADR-0032), like the gateway's
// /v1/internal/dispatch: the caller presents a collective-signed call-token for the
// parties audience; the registry verifies it against the collective JWKS it caches.
// The endpoint bypasses the partner-JWT middleware (auth.go) and is never publicly
// routable (network isolation is the backstop, ADR-0031 invariant 4).
package main

import (
	"net/http"
	"strings"

	"github.com/eyelock/collective/libs/auth"
)

// internalPartiesAudience is the call-token `aud` for the internal parties read.
const internalPartiesAudience = "collective:internal/parties"

// callTokenVerifier verifies a collective-signed call-token for an audience,
// returning the claims + ok. Satisfied by *Authenticator; faked in tests.
type callTokenVerifier interface {
	VerifyCallToken(r *http.Request, raw, audience string) (auth.CallTokenClaims, bool)
}

// handleInternalParties is the service-to-service parties read. It is NOT behind the
// partner-JWT middleware — auth is the call-token. The collective_id comes from the
// verified token (not a query param), so a caller can only resolve within the
// collective its token asserts (ADR-0014 tenant isolation).
func (s *server) handleInternalParties(w http.ResponseWriter, r *http.Request) {
	if s.callTokens == nil {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal auth unavailable"})
		return
	}
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, ok := s.callTokens.VerifyCallToken(r, raw, internalPartiesAudience)
	if !ok {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal service auth failed"})
		return
	}
	kind := r.PathValue("kind")
	id := r.PathValue("id")
	parties, found, err := s.parties.Parties(r.Context(), claims.CollectiveID, kind, id)
	if err != nil {
		s.logger.Error("internal party resolution failed", "err", err, "kind", kind)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "resolution failed"})
		return
	}
	if !found {
		// Absent context / unknown kind — silent denial (404), never a 403 that
		// confirms the context exists.
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "not found"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"parties": parties})
}
