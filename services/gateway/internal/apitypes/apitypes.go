// Package apitypes holds the gateway's core wire-format types — the
// POST /v1/interactions and POST /v1/answer request/response contracts, and the
// Safeguards envelope every assistant-level interaction carries. Extracted
// (ADR-0176) as a pure data-shape leaf: no methods, no *server dependency,
// used across ~20 files (interact, answer, review, consultancy, tickets,
// safeguards). This is the shared_types domain flagged early in the ADR-0176
// coupling data as a clean, one-directional leaf — many domains depend on
// it, nothing depends back.
package apitypes

import "encoding/json"

// InteractRequest is the body of POST /v1/interactions.
type InteractRequest struct {
	AgentID         string          `json:"agent_id"`
	EngagementLevel string          `json:"engagement_level"`
	Payload         json.RawMessage `json:"payload" swaggertype:"object"`
	// PrimarySkillID is an optional classifier hint (ADR-0159 slice 2, #504):
	// the id of the ONE enabled skill this request is really about, proposed
	// by a caller (typically the concierge broker) that has already bound the
	// request to a skill via intent classification. The gateway VERIFIES this
	// against the target agent's enabled skills before ever using it — never
	// trust it blind. A missing, foreign, or disabled-skill hint is silently
	// ignored (falls back to slice 1's most-conservative-among-enabled-skills
	// behaviour), never an error.
	PrimarySkillID string `json:"primary_skill_id,omitempty"`
}

// InteractResponse is the reply for every engagement level.
type InteractResponse struct {
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
	InteractionID   string `json:"interaction_id,omitempty"`
	EngagementLevel string `json:"engagement_level,omitempty"`
	AgentName       string `json:"agent_name,omitempty"`
	OwnerPartner    string `json:"owner_partner,omitempty"`
	// OwnerUsername is who's copy this is (ADR-0095: agent names are not
	// unique across Partners) — never OwnerPartner (a UUID); house rule is
	// names in the UI, never ids. Empty for a collective-owned agent (no
	// individual owner).
	OwnerUsername string          `json:"owner_username,omitempty"`
	Result        json.RawMessage `json:"result,omitempty" swaggertype:"object"`
	// Safeguards is populated only when engagement_level=assistant AND
	// status=ok. PRD architectural principle "Safety is a Gateway
	// Behaviour" (FR35, FR36, FR37) — the gateway always wraps the
	// agent's reply with these blocks; no agent can disable them.
	Safeguards *Safeguards `json:"safeguards,omitempty"`
	// QuestionID populated only for engagement_level=question.
	QuestionID string `json:"question_id,omitempty"`
	// ThreadID + TurnID populated for engagement_level=review.
	ThreadID string `json:"thread_id,omitempty"`
	TurnID   string `json:"turn_id,omitempty"`
	// EngagementID populated for engagement_level=consultancy (ADR-0044).
	EngagementID string `json:"engagement_id,omitempty"`
}

// Safeguards is the consumer-facing safety wrapper for every assistant-level
// interaction. PRD: "All consumer-facing safeguards — AI declaration, guidance
// disclaimer, source attribution, escalation path — are enforced at the MCP
// gateway for assistant-level interactions. No Partner can disable them."
type Safeguards struct {
	AIDeclaration      string               `json:"ai_declaration"`
	GuidanceDisclaimer string               `json:"guidance_disclaimer"`
	SourceAttribution  SafeguardAttribution `json:"source_attribution"`
	EscalationPath     SafeguardEscalation  `json:"escalation_path"`
}

// SafeguardAttribution names the agent and who owns it.
type SafeguardAttribution struct {
	Agent         string `json:"agent"`
	OwnerPartner  string `json:"owner_partner"`
	OwnerUsername string `json:"owner_username"`
	// OwnerScope is "collective" for an agent the collective owns, whose
	// owner_partner and owner_username are empty. Omitted otherwise.
	OwnerScope string `json:"owner_scope,omitempty"`
}

// SafeguardEscalation points consumers at the escalation path.
type SafeguardEscalation struct {
	Method      string `json:"method"` // "consultancy", or "none" for a collective-owned agent
	AgentID     string `json:"agent_id"`
	Description string `json:"description"`
}

// AnswerRequest is the POST /v1/questions/{id}/answers body — the target
// Partner replying to a question that was asked of their agent. The question
// id is the path's {id}, not a body field.
type AnswerRequest struct {
	Answer string `json:"answer"`
}

// AnswerResponse is the reply for POST /v1/questions/{id}/answers.
type AnswerResponse struct {
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
}
