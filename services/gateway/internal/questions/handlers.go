package questions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// Deps holds exactly the dependencies the questions handlers need.
type Deps struct {
	Store       Store
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// Agent is the minimal agent shape HandleSubmission needs from the caller's
// resolved registry access response — main's handleInteract switch builds
// this from its own registryAgent, since that type lives in package main and
// this package can't import it.
type Agent struct {
	ID, Name, OwnerPartner string
}

// SubmissionArgs carries the interact-dispatch context HandleSubmission
// needs, passed by main's handleInteract switch (engagement_level=="question").
type SubmissionArgs struct {
	CollectiveID string
	CallerID     string
	Agent        Agent
	Req          apitypes.InteractRequest
}

// extractQuestion pulls the `question` field out of the payload. Pure function.
func extractQuestion(payload json.RawMessage) (string, error) {
	var p struct {
		Question string `json:"question"`
	}
	if len(payload) == 0 {
		return "", errors.New("payload missing — expected {\"question\":\"...\"}")
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return "", fmt.Errorf("payload not JSON: %w", err)
	}
	q := strings.TrimSpace(p.Question)
	if q == "" {
		return "", errors.New("payload.question is required and must be non-empty")
	}
	return q, nil
}

// HandleSubmission records a question (FR27) in the questions table in the
// same transaction as its outbox event. No agent invocation — the target
// Partner answers later via POST /v1/answer.
func (d *Deps) HandleSubmission(ctx context.Context, w http.ResponseWriter, args SubmissionArgs) {
	questionText, err := extractQuestion(args.Req.Payload)
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: err.Error()})
		return
	}

	outboxID := uuid.New().String()
	questionID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)

	resultBody, _ := json.Marshal(map[string]any{
		"question_id": questionID,
		"message":     "question recorded; the partner will be notified",
	})

	payload := map[string]any{
		"outbox_id":        outboxID,
		"collective_id":    args.CollectiveID,
		"caller_partner":   args.CallerID,
		"agent_id":         args.Agent.ID,
		"agent_name":       args.Agent.Name,
		"owner_partner":    args.Agent.OwnerPartner,
		"engagement_level": "question",
		"status":           "ok",
		"request_payload":  args.Req.Payload,
		"response_payload": json.RawMessage(resultBody),
		"occurred_at":      occurredAt,
		"question_id":      questionID,
	}
	payloadJSON, _ := json.Marshal(payload)

	if err := d.Store.SubmitQuestion(ctx, Insert{
		ID:            questionID,
		CollectiveID:  args.CollectiveID,
		OutboxID:      outboxID,
		AskerPartner:  args.CallerID,
		TargetPartner: args.Agent.OwnerPartner,
		AgentID:       args.Agent.ID,
		Question:      questionText,
	}, payloadJSON); err != nil {
		d.Logger.Error("question submission failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "question submission failed"})
		return
	}

	d.Logger.Info("question recorded", "question_id", questionID, "asker", args.CallerID, "target", args.Agent.OwnerPartner, "agent", args.Agent.Name)

	httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
		Status:          "ok",
		InteractionID:   outboxID,
		EngagementLevel: "question",
		AgentName:       args.Agent.Name,
		OwnerPartner:    args.Agent.OwnerPartner,
		Result:          json.RawMessage(resultBody),
		QuestionID:      questionID,
	})
}

// HandleGetQuestion returns one question if the caller is the asker or target.
//
//	@Summary      Get a question
//	@Tags         questions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Question UUID"
//	@Success      200  {object}  QuestionView
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/questions/{id} [get]
func (d *Deps) HandleGetQuestion(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid question id"})
		return
	}
	results, err := d.Store.GetQuestion(r.Context(), collectiveID, id)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if len(results) == 0 {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "question not found"})
		return
	}
	q := results[0]
	if q.AskerPartner != callerID && q.TargetPartner != callerID {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "question not found"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, q)
}

// HandleAnswer — the target Partner replying to a question.
//
//	@Summary      Answer a question
//	@Description  Posts the owner's reply to a pending question. The caller must be the question's target.
//	@Tags         questions
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                  true  "question id"
//	@Param        body  body      apitypes.AnswerRequest  true  "Answer payload"
//	@Success      200   {object}  apitypes.AnswerResponse
//	@Failure      400   {object}  apitypes.AnswerResponse
//	@Failure      403   {object}  apitypes.AnswerResponse
//	@Failure      404   {object}  apitypes.AnswerResponse
//	@Router       /v1/questions/{id}/answers [post]
func (d *Deps) HandleAnswer(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.AnswerResponse{Status: "error", Reason: "no caller identity in context"})
		return
	}
	if _, err := uuid.Parse(callerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.AnswerResponse{Status: "denied", Reason: "partner_id claim is not a valid UUID"})
		return
	}
	questionID := r.PathValue("id")
	if _, err := uuid.Parse(questionID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.AnswerResponse{Status: "denied", Reason: "question id is not a valid UUID"})
		return
	}
	var req apitypes.AnswerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.AnswerResponse{Status: "denied", Reason: "invalid JSON body: " + err.Error()})
		return
	}
	answer := strings.TrimSpace(req.Answer)
	if answer == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.AnswerResponse{Status: "denied", Reason: "answer is required and must be non-empty"})
		return
	}

	ctx := r.Context()
	collectiveID := collective.CallerUUID(ctx, w, d.Collectives, authctx.CollectiveSlug(ctx))
	if collectiveID == "" {
		return
	}

	if code, reason := d.AnswerCore(ctx, collectiveID, callerID, questionID, answer); code != 0 {
		status := "denied"
		if code >= 500 {
			status = "error"
		}
		httpx.RespondJSON(w, code, apitypes.AnswerResponse{Status: status, Reason: reason})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, apitypes.AnswerResponse{Status: "ok", QuestionID: questionID})
}

// AnswerCore validates and records an answer. Shared by HandleAnswer and the
// gateway's inbound-channel dispatch (ADR-0038, internal_dispatch.go), which
// reuses this core so review-turn and question-answer writes share one source
// of truth. Returns HTTP status code + reason; code 0 = success.
func (d *Deps) AnswerCore(ctx context.Context, collectiveID, callerID, questionID, answer string) (int, string) {
	target, askerID, agentID, currentStatus, err := d.Store.LoadQuestionForAnswer(ctx, collectiveID, questionID)
	if err != nil {
		return http.StatusNotFound, "question not found"
	}
	if target != callerID {
		return http.StatusForbidden, "only the question's target partner can answer it"
	}
	if currentStatus != "open" {
		return http.StatusConflict, "question is already " + currentStatus
	}

	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)

	payload := map[string]any{
		"outbox_id":        outboxID,
		"collective_id":    collectiveID,
		"caller_partner":   callerID,
		"agent_id":         agentID,
		"agent_name":       "",
		"owner_partner":    callerID,
		"engagement_level": "question",
		"status":           "answered",
		"request_payload":  json.RawMessage(`{}`),
		"response_payload": json.RawMessage(fmt.Sprintf(`{"question_id":%q,"answered_for":%q}`, questionID, askerID)),
		"occurred_at":      occurredAt,
		"question_id":      questionID,
	}
	payloadJSON, _ := json.Marshal(payload)

	affected, err := d.Store.AnswerQuestion(ctx, collectiveID, questionID, answer, outboxID, payloadJSON)
	if err != nil {
		d.Logger.Error("answer write failed", "err", err)
		return http.StatusInternalServerError, "write failed"
	}
	if affected == 0 {
		return http.StatusConflict, "question is no longer open"
	}

	d.Logger.Info("question answered", "question_id", questionID, "answerer", callerID)
	return 0, ""
}
