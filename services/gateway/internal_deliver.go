// Outbound notification delivery (ADR-0122).
//
// The notifier owns the channel_deliveries queue, retries, and status — but it
// never holds credentials. To send one notification over one route it POSTs
// here; the gateway decrypts the route's integration creds (the same
// resolveCredentials path the forum fan-out uses), builds the adapter, sends,
// and returns the StatusOK/Retry/PermanentFailure verdict. Credentials never
// leave the gateway.
//
// Auth is call-token-only (ADR-0071), distinct audience from the inbound hop:
// the notifier mints a short-lived JWT for collective:internal/deliver; we
// verify signature + issuer + audience against our own JWKS. Fail closed.
// Network isolation (ADR-0031) keeps this endpoint off the public surface.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/adapters/channels"
	emailadapter "github.com/eyelock/collective/adapters/email"
	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

// internalDeliverAudience is the call-token `aud` for the outbound-delivery hop.
// Deliberately distinct from internalDispatchAudience (the inbound reply hop).
const internalDeliverAudience = "collective:internal/deliver"

// deliverRequest is the POST /v1/internal/deliver body sent by the notifier.
// integration_id names the carrier (the route's, already collective-scoped on
// the notifier side); the rest is the adapter payload. No credentials cross.
type deliverRequest struct {
	CollectiveID   string `json:"collective_id"`
	IntegrationID  string `json:"integration_id"`
	Adapter        string `json:"adapter"`
	Address        string `json:"address"`
	Type           string `json:"type"`
	SubjectID      string `json:"subject_id"`
	Preview        string `json:"preview"`
	RecipientName  string `json:"recipient_name"`
	CollectiveSlug string `json:"collective_slug"`
	DeepLink       string `json:"deep_link"`
	RecipientID    string `json:"recipient_id"` // the member, when the recipient is one
}

// deliverResponse returns the adapter verdict. Status is one of the
// channels.Status* values on a delivery attempt, or "denied" on auth/validation
// failure (the notifier treats non-Status* as a permanent failure).
type deliverResponse struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func (s *server) handleInternalDeliver(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, errMsg := auth.VerifyCallToken(rawToken, s.signer.PublicJWKS(), s.signer.Issuer(), internalDeliverAudience)
	if errMsg != "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, deliverResponse{Status: "denied", Error: "internal service auth failed"})
		return
	}

	var req deliverRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, deliverResponse{Status: "denied", Error: "invalid JSON body: " + err.Error()})
		return
	}
	if _, err := uuid.Parse(req.IntegrationID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, deliverResponse{Status: "denied", Error: "integration_id must be a UUID"})
		return
	}
	if req.Adapter == "" || req.Address == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, deliverResponse{Status: "denied", Error: "adapter and address are required"})
		return
	}
	// Tenant guard: the call-token's collective must own the dispatch. The
	// notifier only ever sends its own collective's routes, so a mismatch is a
	// bug or a forged token — fail closed.
	if claims.CollectiveID != "" && req.CollectiveID != "" && claims.CollectiveID != req.CollectiveID {
		httpx.RespondJSON(w, http.StatusForbidden, deliverResponse{Status: "denied", Error: "collective mismatch"})
		return
	}

	creds, err := s.partnerIntegrations.GetPartnerIntegrationCreds(r.Context(), req.IntegrationID)
	if err != nil {
		// A vanished carrier can't be fixed by retrying (re-enroll); a transient
		// store/decrypt error can. Classify so the notifier's attempt ceiling
		// doesn't burn retries on a permanently dead route.
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.RespondJSON(w, http.StatusOK, deliverResponse{Status: channels.StatusPermanentFailure, Error: "carrier integration not found"})
			return
		}
		if errors.Is(err, integrations.ErrOwnerDeactivated) {
			httpx.RespondJSON(w, http.StatusOK, deliverResponse{Status: channels.StatusPermanentFailure, Error: "carrier integration owner deactivated"})
			return
		}
		s.logger.Warn("deliver: creds resolve failed", "integration", req.IntegrationID, "err", err)
		httpx.RespondJSON(w, http.StatusOK, deliverResponse{Status: channels.StatusRetry, Error: "could not resolve carrier credentials"})
		return
	}

	// A member who is emailed about a thread gets the token their reply needs.
	var replyToken, replyTo string
	if req.RecipientID != "" && req.SubjectID != "" {
		collectiveID := claims.CollectiveID
		if collectiveID == "" {
			collectiveID = req.CollectiveID
		}
		replyToken = s.signer.ReplyToken(collectiveID, req.RecipientID, req.SubjectID)
		if req.Adapter == "email" && takesReply(req.Type) {
			replyTo = s.replyAddress(r.Context(), collectiveID, req.RecipientID, req.SubjectID)
		}
	}

	status, derr := s.delivery.Dispatch(r.Context(), req.Adapter, creds, channels.DeliveryRequest{
		Address:        req.Address,
		Type:           req.Type,
		SubjectID:      req.SubjectID,
		Preview:        req.Preview,
		RecipientName:  req.RecipientName,
		CollectiveSlug: req.CollectiveSlug,
		DeepLink:       req.DeepLink,
		ReplyToken:     replyToken,
		ReplyTo:        replyTo,
	})
	resp := deliverResponse{Status: status}
	if errors.Is(derr, outbound.ErrRefused) {
		derr = outbound.ErrRefused // never pass on what the address resolved to
	}
	if derr != nil {
		// A mail server may quote a header in what it refuses.
		resp.Error = auth.RedactReplyTags(derr.Error())
	}
	httpx.RespondJSON(w, http.StatusOK, resp)
}

// takesReply reports whether a member can post a reply about this kind of
// notification: its subject is a review, question or discussion that is waiting
// on them. A resolved review takes no more turns, the asker cannot answer their
// own question, and every other subject is not a thread.
func takesReply(notificationType string) bool {
	switch notificationType {
	case "review_opened", "review_turn", "question_received", "discussion_message", "discussion_mention":
		return true
	}
	return false
}

// replyAddress returns the Reply-To that routes this member's mail reply to the
// thread: a plus-address of the mailbox the collective's replies are read from,
// whichever credential sends the notification. It is "" when the collective
// reads no mailbox, or its address cannot carry the tag.
func (s *server) replyAddress(ctx context.Context, collectiveID, recipientID, subjectID string) string {
	creds, found, err := s.partnerIntegrations.GetNotificationSenderCreds(ctx, collectiveID)
	if err != nil {
		s.logger.Warn("deliver: no reply address, the notification sender could not be read", "collective", collectiveID, "err", err)
		return ""
	}
	if !found {
		return ""
	}
	mailbox := emailadapter.ConfigFromCreds(creds)
	if !mailbox.PollsInbound() {
		return ""
	}
	tag, err := s.signer.ReplyTag(collectiveID, recipientID, subjectID)
	if err != nil {
		return "" // the subject is not a thread
	}
	address, err := emailadapter.ReplyAddress(mailbox.FromAddress, tag)
	if err != nil {
		s.logger.Warn("deliver: no reply address, so replies to this notification by email will not arrive",
			"collective", collectiveID, "from_address", mailbox.FromAddress, "err", err)
	}
	return address
}
