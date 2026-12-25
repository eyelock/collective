// Inbound-channel dispatch (ADR-0028 / ADR-0031 item 3, resolved by ADR-0038,
// simplified by ADR-0071).
//
// The notifier verifies an inbound email/Slack reply's sender against the
// channels table, then POSTs it here for the gateway to act on. Auth is
// call-token-only (ADR-0071): the notifier mints a short-lived JWT asserting
// the verified sender; the gateway verifies signature + issuer + audience
// against its own JWKS. COLLECTIVE_SIGNING_KEY_PEM must be set on both
// services and must carry the same key.
//
// Network isolation (ADR-0031 invariant 4) remains the backstop — this
// endpoint is never publicly routable.
//
// The actual write reuses the same cores the partner-JWT handlers use
// (answerQuestionCore / postTurnCore), so there is one source of truth for the
// review-turn and question-answer writes.
package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/httpx"
)

// internalDispatchAudience is the call-token `aud` for the inbound-dispatch hop.
const internalDispatchAudience = "collective:internal/dispatch"

// dispatchRequest is the POST /v1/internal/dispatch body sent by the notifier.
type dispatchRequest struct {
	CollectiveID  string              `json:"collective_id"`  // UUID, resolved by the notifier
	CallerPartner string              `json:"caller_partner"` // the verified inbound sender (UUID)
	Kind          string              `json:"kind"`           // "review" | "question" | "discussion"
	SubjectID     string              `json:"subject_id"`     // thread_id (review) / question_id / discussion_id
	Text          string              `json:"text"`           // the reply body
	Provenance    *dispatchProvenance `json:"provenance,omitempty"`
}

// dispatchProvenance carries RFC 2822 threading headers from inbound email so
// the gateway can persist them on discussion_messages.attributes (ADR-0102 §4).
// All fields are optional — absent means the inbound transport doesn't provide them.
type dispatchProvenance struct {
	// Neutral keys — a renderer threads any adapter by joining external_parent_id → external_message_id.
	ExternalMessageID  string `json:"external_message_id,omitempty"`  // Message-ID
	ExternalParentID   string `json:"external_parent_id,omitempty"`   // In-Reply-To
	ExternalMessageRef string `json:"external_message_ref,omitempty"` // References (first)
	AdapterType        string `json:"adapter_type,omitempty"`         // "email"
	RawPayload         string `json:"raw_payload,omitempty"`          // headers blob for inbound_event_log
}

type dispatchResponse struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// handleInternalDispatch is the gateway side of inbound-channel routing. It is
// NOT behind the partner-JWT middleware — it is a service-to-service endpoint
// that must never be publicly routable.
//
// Auth (ADR-0071): call-token signed by the collective key is the sole
// mechanism. The notifier mints one per request asserting the verified sender;
// we verify the signature + issuer + audience against our own JWKS. Fail
// closed — no token, no dispatch.
func (s *server) handleInternalDispatch(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, errMsg := auth.VerifyCallToken(rawToken, s.signer.PublicJWKS(), s.signer.Issuer(), internalDispatchAudience)
	if errMsg != "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, dispatchResponse{Status: "denied", Reason: "internal service auth failed"})
		return
	}

	var req dispatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, dispatchResponse{Status: "denied", Reason: "invalid JSON body: " + err.Error()})
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if _, err := uuid.Parse(req.CollectiveID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, dispatchResponse{Status: "denied", Reason: "collective_id must be a UUID"})
		return
	}
	if _, err := uuid.Parse(req.CallerPartner); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, dispatchResponse{Status: "denied", Reason: "caller_partner must be a UUID"})
		return
	}
	if _, err := uuid.Parse(req.SubjectID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, dispatchResponse{Status: "denied", Reason: "subject_id must be a UUID"})
		return
	}
	if req.Text == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, dispatchResponse{Status: "denied", Reason: "text is required"})
		return
	}

	// Resolve caller identity. Call-token path: claims already verified above.
	switch req.Kind {
	case "question":
		if code, reason := s.questionsDeps.AnswerCore(r.Context(), req.CollectiveID, claims.CallerPartnerID, req.SubjectID, req.Text); code != 0 {
			httpx.RespondJSON(w, code, dispatchResponse{Status: dispatchStatus(code), Reason: reason})
			return
		}
	case "review":
		// expectedAgentID "" — the thread's own agent is authoritative; the
		// inbound reply doesn't carry an agent_id to cross-check. agentName ""
		// — the event's display label is unused on this path (the question
		// answer path already records an empty agent_name).
		_, _, code, reason := s.postTurnCore(r.Context(), req.CollectiveID, claims.CallerPartnerID, req.SubjectID, "", "", req.Text, json.RawMessage(`{"source":"inbound"}`))
		if code != 0 {
			httpx.RespondJSON(w, code, dispatchResponse{Status: dispatchStatus(code), Reason: reason})
			return
		}
	case "discussion":
		// Email round-trip into a discussion thread (ADR-0050 §3). subject_id is
		// the discussion id; the reply is recorded as a Partner message.
		// Provenance carries RFC 2822 threading headers (ADR-0102 §4) when present.
		// The same access rule as posting from the web.
		if code, reason := s.discussionAccess(r.Context(), req.CollectiveID, req.SubjectID, claims.CallerPartnerID); code != 0 {
			httpx.RespondJSON(w, code, dispatchResponse{Status: dispatchStatus(code), Reason: reason})
			return
		}
		var provenanceAttrs map[string]string
		if p := req.Provenance; p != nil && p.ExternalMessageID != "" {
			provenanceAttrs = map[string]string{
				"external_message_id":  p.ExternalMessageID,
				"external_parent_id":   p.ExternalParentID,
				"external_message_ref": p.ExternalMessageRef,
			}
		}
		if code, reason := s.postDiscussionReplyWithProvenance(r.Context(), req.CollectiveID, claims.CallerPartnerID, req.SubjectID, req.Text, provenanceAttrs); code != 0 {
			httpx.RespondJSON(w, code, dispatchResponse{Status: dispatchStatus(code), Reason: reason})
			return
		}
		if req.Provenance != nil && req.Provenance.RawPayload != "" {
			s.logInboundEvent(r.Context(), req.CollectiveID, req.Provenance.AdapterType, "", []byte(req.Provenance.RawPayload))
		}
	default:
		httpx.RespondJSON(w, http.StatusBadRequest, dispatchResponse{Status: "denied", Reason: "kind must be 'review', 'question', or 'discussion'"})
		return
	}

	s.logger.Info("inbound dispatched", "kind", req.Kind, "subject_id", req.SubjectID, "caller_partner", claims.CallerPartnerID)
	httpx.RespondJSON(w, http.StatusOK, dispatchResponse{Status: "ok"})
}

// dispatchStatus maps an HTTP code to the response's status string.
func dispatchStatus(code int) string {
	if code >= 500 {
		return "error"
	}
	return "denied"
}
