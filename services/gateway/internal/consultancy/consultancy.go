// Package consultancy implements the consultancy engagement level (FR26 4th
// level + FR28, ADR-0044; extracted ADR-0176 Tier 1).
//
// File layout:
//
//	consultancy.go   types, propose + turn logic, Deps
//	handlers.go      accept/decline/resolve/list/get
//	store.go         the Postgres-backed Store
//
// Agent/SupersessionChecker are narrow, locally-defined seams onto package
// main's registryAgent/*registryAccessResponse (dispatch) and the transitions
// domain's rungSupersededError/CountEdge/Insert (kept out-of-package
// regardless of whether transitions itself has moved yet) — main.go's
// composition root adapts between them.
package consultancy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/partyclient"
	"github.com/eyelock/collective/services/gateway/internal/visibility"
)

const consultancyTopicMaxLen = 200

// Agent is the narrow agent shape consultancy needs from an access decision —
// mirrors package main's registryAgent (which carries much more: LLM dispatch
// fields, runtime fields, approval fields).
type Agent struct {
	ID           string
	Name         string
	OwnerPartner string
}

// GraduationEdge carries the columns for recording the free→paid depth
// transition when a consultancy graduates from a review (ADR-0074 slice 3).
// Mirrors package main's transitionInsert.
type GraduationEdge struct {
	CollectiveID string
	FromKind     string
	FromID       string
	ToKind       string
	ToID         string
	Dial         string
	FromValue    string
	ToValue      string
	ActorKind    string
	ActorID      string
	Reason       string
}

// SupersessionChecker is the narrow seam onto the transitions domain's
// supersession check and free→paid graduation recording (kept out-of-package
// regardless of whether transitions itself has moved yet).
type SupersessionChecker interface {
	// RungSupersededError mirrors package main's rungSupersededError — the
	// ADR-0074 freeze gate: a rung that already deepened cannot source another
	// graduation.
	RungSupersededError(ctx context.Context, collectiveID, kind, id string) (superseded bool, reason string, err error)
	// CountEdge answers the graduation idempotency check (has this exact edge
	// already been logged).
	CountEdge(ctx context.Context, collectiveID, fromKind, fromID, toKind, toID, dial string) (int, error)
	// InsertTransition records one transition edge.
	InsertTransition(ctx context.Context, t GraduationEdge) error
}

// ConsultancySummary is the read projection of one engagement (no turns).
type ConsultancySummary struct {
	ID                   string `json:"engagement_id"`
	ProviderPartner      string `json:"provider_partner"`
	ProviderUsername     string `json:"provider_username"`
	ClientPartner        string `json:"client_partner"`
	ClientUsername       string `json:"client_username"`
	AgentID              string `json:"agent_id"`
	AgentName            string `json:"agent_name"`
	Topic                string `json:"topic"`
	Scope                string `json:"scope"`
	CompensationAmount   string `json:"compensation_amount"`
	CompensationCurrency string `json:"compensation_currency"`
	CompensationNote     string `json:"compensation_note,omitempty"`
	SLANote              string `json:"sla_note,omitempty"`
	SLAResponseWindow    string `json:"sla_response_window,omitempty"`
	Status               string `json:"status"`
	ProposedAt           string `json:"proposed_at"`
	LastActivityAt       string `json:"last_activity_at"`
	RespondedAt          string `json:"responded_at,omitempty"`
	ResolvedAt           string `json:"resolved_at,omitempty"`
	TurnCount            int    `json:"turn_count"`
	// Source* (ADR-0074 slice 3) is the optional linkage back to the review this
	// consultancy graduated from. Empty for a standalone consultancy. The unified
	// stream reads it to hide the superseded review (the deepest rung wins).
	SourceKind string `json:"source_kind,omitempty"`
	SourceID   string `json:"source_id,omitempty"`
}

type TurnView struct {
	ID             string `json:"turn_id"`
	AuthorPartner  string `json:"author_partner"`
	AuthorUsername string `json:"author_username"`
	Body           string `json:"body"`
	PostedAt       string `json:"posted_at"`
}

// SLABreach is one recorded per-turn SLA breach (ADR-0052).
type SLABreach struct {
	OwingPartner    string `json:"owing_partner"`
	OwingUsername   string `json:"owing_username"`
	WaitingPartner  string `json:"waiting_partner"`
	WaitingUsername string `json:"waiting_username"`
	DueAt           string `json:"due_at"`
	DetectedAt      string `json:"detected_at"`
}

type consultancyDetail struct {
	ConsultancySummary
	Turns    []TurnView  `json:"turns"`
	Breaches []SLABreach `json:"breaches"`
}

// consultancyPayload is the contract under apitypes.InteractRequest.Payload when
// engagement_level=consultancy.
//
// SourceKind/SourceID (ADR-0074 slice 3) are the optional linkage back to the
// rung this consultancy graduated out of — today only a review
// (source_kind='review', source_id=the review thread id). Both-or-neither.
// Propose records the linkage on the engagement row; the free→paid transition
// is written on ACCEPT (accept is the boundary — propose is visible intent on
// the row itself and does not get a transition).
type consultancyPayload struct {
	EngagementID         string `json:"engagement_id,omitempty"`
	Text                 string `json:"text,omitempty"`
	ClientPartner        string `json:"client_partner,omitempty"`
	Topic                string `json:"topic,omitempty"`
	Scope                string `json:"scope,omitempty"`
	CompensationAmount   string `json:"compensation_amount,omitempty"`
	CompensationCurrency string `json:"compensation_currency,omitempty"`
	CompensationNote     string `json:"compensation_note,omitempty"`
	SLANote              string `json:"sla_note,omitempty"`
	SLAResponseWindow    string `json:"sla_response_window,omitempty"`
	IntentID             string `json:"intent_id,omitempty"`
	SourceKind           string `json:"source_kind,omitempty"`
	SourceID             string `json:"source_id,omitempty"`
}

// Deps holds exactly the dependencies the consultancy handlers need.
type Deps struct {
	Store        Store
	Parties      partyclient.Checker
	Visibility   visibility.Checker
	Collectives  collective.Resolver
	Supersession SupersessionChecker
	Logger       *slog.Logger
}

// HandleConsultancyInteraction routes a consultancy /v1/interactions call.
func (d *Deps) HandleConsultancyInteraction(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	agent Agent,
	callerID string,
	req apitypes.InteractRequest,
) {
	var cp consultancyPayload
	if err := json.Unmarshal(req.Payload, &cp); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "invalid consultancy payload: " + err.Error()})
		return
	}
	if cp.EngagementID == "" {
		d.proposeConsultancy(ctx, w, collectiveID, agent, callerID, req, cp)
	} else {
		d.postConsultancyTurn(ctx, w, collectiveID, agent, callerID, req, cp)
	}
}

// proposeConsultancy creates a new engagement in 'proposed'.
func (d *Deps) proposeConsultancy(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	agent Agent,
	callerID string,
	req apitypes.InteractRequest,
	cp consultancyPayload,
) {
	if callerID != agent.OwnerPartner {
		httpx.RespondJSON(w, http.StatusForbidden, apitypes.InteractResponse{Status: "denied", Reason: "only the agent owner can propose consultancy terms"})
		return
	}
	cp.ClientPartner = strings.TrimSpace(cp.ClientPartner)
	if _, err := uuid.Parse(cp.ClientPartner); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "client_partner is required and must be a UUID"})
		return
	}
	if cp.ClientPartner == callerID {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "client_partner must differ from the proposing provider"})
		return
	}
	// Initiation guard (ADR-0099 §4): proposing terms opens a context with the
	// client — they must be in the proposer's visibility set. Fail-closed.
	visible, err := d.Visibility.VisibleTo(ctx, collectiveID, callerID, cp.ClientPartner)
	if err != nil {
		d.Logger.Error("visibility check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "visibility check failed"})
		return
	}
	if !visible {
		httpx.RespondJSON(w, http.StatusForbidden, apitypes.InteractResponse{Status: "denied", Reason: "no active relationship with this member"})
		return
	}
	cp.Topic = strings.TrimSpace(cp.Topic)
	if cp.Topic == "" || len(cp.Topic) > consultancyTopicMaxLen {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: fmt.Sprintf("topic is required and must be 1..%d chars", consultancyTopicMaxLen)})
		return
	}
	cp.Scope = strings.TrimSpace(cp.Scope)
	if cp.Scope == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "scope (the proposed terms) is required"})
		return
	}
	amount, ok := normalizeAmount(cp.CompensationAmount)
	if !ok {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "compensation_amount must be a non-negative number"})
		return
	}
	currency := strings.TrimSpace(cp.CompensationCurrency)
	if currency == "" {
		currency = "USD"
	}
	slaWindow, ok := normalizeSLAWindow(cp.SLAResponseWindow)
	if !ok {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "sla_response_window must be a positive duration, e.g. \"48h\""})
		return
	}

	// Optional source linkage (ADR-0074 slice 3 — the free→paid graduation). Today
	// only a review can graduate to a consultancy. Both-or-neither; the free→paid
	// transition itself is written on ACCEPT, not here.
	cp.SourceKind = strings.TrimSpace(cp.SourceKind)
	cp.SourceID = strings.TrimSpace(cp.SourceID)
	if cp.SourceKind != "" || cp.SourceID != "" {
		if cp.SourceKind == "" || cp.SourceID == "" {
			httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "source_kind and source_id must be provided together"})
			return
		}
		if cp.SourceKind != "review" {
			httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "only source_kind='review' is supported"})
			return
		}
		if _, err := uuid.Parse(cp.SourceID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "source_id must be the review thread id (a UUID)"})
			return
		}
		// Freeze gate (ADR-0074): a review the dial already turned out of cannot
		// source another graduation — the chain has one free→paid boundary.
		if superseded, freezeReason, err := d.Supersession.RungSupersededError(ctx, collectiveID, "review", cp.SourceID); err != nil {
			d.Logger.Error("review supersession check failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "supersession check failed"})
			return
		} else if superseded {
			httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: freezeReason})
			return
		}
	}

	engagementID := uuid.New().String()
	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)

	ins := EngagementInsert{
		EngagementID:         engagementID,
		CollectiveID:         collectiveID,
		ProviderPartner:      callerID,
		ClientPartner:        cp.ClientPartner,
		AgentID:              agent.ID,
		IntentID:             optionalUUID(cp.IntentID),
		Topic:                cp.Topic,
		Scope:                cp.Scope,
		CompensationAmount:   amount,
		CompensationCurrency: currency,
		CompensationNote:     optionalString(cp.CompensationNote),
		SLANote:              optionalString(cp.SLANote),
		SLAResponseWindow:    slaWindow,
		OutboxID:             outboxID,
		SourceKind:           cp.SourceKind,
		SourceID:             cp.SourceID,
	}

	resultBody, _ := json.Marshal(map[string]any{
		"engagement_id":  engagementID,
		"client_partner": cp.ClientPartner,
		"topic":          cp.Topic,
		"message":        "consultancy proposed; the client will be notified",
	})
	payload := consultancyEvent(outboxID, collectiveID, callerID, agent, callerID, "proposed", req.Payload, resultBody, occurredAt)

	if err := d.Store.ProposeEngagement(ctx, ins, payload); err != nil {
		d.Logger.Error("consultancy propose failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "propose failed"})
		return
	}
	d.Logger.Info("consultancy proposed", "engagement_id", engagementID, "provider", callerID, "client", cp.ClientPartner, "agent", agent.Name)
	httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
		Status:          "ok",
		InteractionID:   outboxID,
		EngagementLevel: "consultancy",
		AgentName:       agent.Name,
		OwnerPartner:    agent.OwnerPartner,
		Result:          resultBody,
		EngagementID:    engagementID,
	})
}

// postConsultancyTurn appends a turn to an accepted engagement.
func (d *Deps) postConsultancyTurn(
	ctx context.Context,
	w http.ResponseWriter,
	collectiveID string,
	agent Agent,
	callerID string,
	req apitypes.InteractRequest,
	cp consultancyPayload,
) {
	if _, err := uuid.Parse(cp.EngagementID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "engagement_id must be a UUID"})
		return
	}
	cp.Text = strings.TrimSpace(cp.Text)
	if cp.Text == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "payload.text is required and must be non-empty"})
		return
	}

	provider, client, agentID, status, err := d.Store.LoadEngagementForTurn(ctx, collectiveID, cp.EngagementID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, apitypes.InteractResponse{Status: "denied", Reason: "engagement not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "lookup failed"})
		return
	}
	// Party guard via the central resolver (ADR-0084/0089); provider/client
	// from the load still route the turn notification to the other party.
	isParty, err := d.Parties.IsParty(ctx, collectiveID, "consultancy", cp.EngagementID, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "permission check failed"})
		return
	}
	if !isParty {
		httpx.RespondJSON(w, http.StatusForbidden, apitypes.InteractResponse{Status: "denied", Reason: "only engagement participants can post turns"})
		return
	}
	if status != "accepted" {
		httpx.RespondJSON(w, http.StatusConflict, apitypes.InteractResponse{Status: "denied", Reason: "engagement is " + status + " (turns require an accepted engagement)"})
		return
	}
	if agentID != agent.ID {
		httpx.RespondJSON(w, http.StatusBadRequest, apitypes.InteractResponse{Status: "denied", Reason: "agent_id does not match the engagement's agent"})
		return
	}

	turnID := uuid.New().String()
	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	otherParty := client
	if callerID == client {
		otherParty = provider
	}
	resultBody, _ := json.Marshal(map[string]any{"engagement_id": cp.EngagementID, "turn_id": turnID, "other_party": otherParty, "message": "turn posted"})
	payload := consultancyEvent(outboxID, collectiveID, callerID, agent, provider, "turn", req.Payload, resultBody, occurredAt)

	if err := d.Store.PostTurn(ctx, collectiveID, cp.EngagementID, turnID, callerID, cp.Text, outboxID, payload); err != nil {
		d.Logger.Error("consultancy turn post failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, apitypes.InteractResponse{Status: "error", Reason: "turn post failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, apitypes.InteractResponse{
		Status:          "ok",
		InteractionID:   outboxID,
		EngagementLevel: "consultancy",
		AgentName:       agent.Name,
		OwnerPartner:    agent.OwnerPartner,
		Result:          resultBody,
		EngagementID:    cp.EngagementID,
	})
}

// consultancyEvent builds the interaction.executed outbox payload.
func consultancyEvent(outboxID, collectiveID, callerID string, agent Agent, ownerPartner, status string, requestPayload, responsePayload json.RawMessage, occurredAt string) []byte {
	out, _ := json.Marshal(map[string]any{
		"outbox_id":        outboxID,
		"collective_id":    collectiveID,
		"caller_partner":   callerID,
		"agent_id":         agent.ID,
		"agent_name":       agent.Name,
		"owner_partner":    ownerPartner,
		"engagement_level": "consultancy",
		"status":           status,
		"request_payload":  requestPayload,
		"response_payload": responsePayload,
		"occurred_at":      occurredAt,
	})
	return out
}

func normalizeAmount(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "0", true
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return "", false
	}
	return s, true
}

func normalizeSLAWindow(s string) (*string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, true
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return nil, false
	}
	secs := fmt.Sprintf("%d seconds", int64(d.Seconds()))
	return &secs, true
}

func optionalString(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func optionalUUID(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if _, err := uuid.Parse(s); err != nil {
		return nil
	}
	return &s
}
