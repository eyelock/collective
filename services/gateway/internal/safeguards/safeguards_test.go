package safeguards

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestApplySafeguards_PopulatesAllFourBlocks(t *testing.T) {
	agent := Agent{
		ID:            "10000000-0000-0000-0000-000000000001",
		Name:          "tell-me-a-joke",
		OwnerPartner:  "00000000-0000-0000-0000-000000000001",
		OwnerUsername: "kai",
	}
	sg := ApplySafeguards(agent)

	if sg.AIDeclaration == "" {
		t.Error("ai_declaration must not be empty (FR35)")
	}
	if !strings.Contains(sg.AIDeclaration, "AI agent") {
		t.Errorf("ai_declaration should mention 'AI agent', got %q", sg.AIDeclaration)
	}
	if !strings.Contains(sg.AIDeclaration, "kai") {
		t.Errorf("ai_declaration should attribute to owner, got %q", sg.AIDeclaration)
	}

	if sg.GuidanceDisclaimer == "" {
		t.Error("guidance_disclaimer must not be empty (FR36)")
	}
	if !strings.Contains(sg.GuidanceDisclaimer, "general guidance") {
		t.Errorf("guidance_disclaimer should match PRD phrasing, got %q", sg.GuidanceDisclaimer)
	}
	if !strings.Contains(sg.GuidanceDisclaimer, "professional advice") {
		t.Errorf("guidance_disclaimer should mention 'professional advice', got %q", sg.GuidanceDisclaimer)
	}

	if sg.SourceAttribution.Agent != "tell-me-a-joke" ||
		sg.SourceAttribution.OwnerUsername != "kai" {
		t.Errorf("source_attribution mismatch: %+v", sg.SourceAttribution)
	}

	if sg.EscalationPath.Method != "consultancy" {
		t.Errorf("escalation_path.method should be 'consultancy', got %q", sg.EscalationPath.Method)
	}
	if sg.EscalationPath.AgentID != agent.ID {
		t.Errorf("escalation_path.agent_id should match the source agent, got %q", sg.EscalationPath.AgentID)
	}
	if sg.EscalationPath.Description == "" {
		t.Error("escalation_path.description must not be empty (FR37)")
	}
}

func TestApplySafeguards_FallsBackToOwnerUUIDWhenNoUsername(t *testing.T) {
	agent := Agent{
		ID:           "10000000-0000-0000-0000-000000000001",
		Name:         "tell-me-a-joke",
		OwnerPartner: "00000000-0000-0000-0000-000000000001",
		// OwnerUsername intentionally empty
	}
	sg := ApplySafeguards(agent)
	if !strings.Contains(sg.AIDeclaration, agent.OwnerPartner) {
		t.Errorf("with no username, should fall back to UUID; got %q", sg.AIDeclaration)
	}
}

func TestApplySafeguards_IsDeterministic(t *testing.T) {
	// Calling twice on the same agent produces byte-identical output. Pins
	// that there's no time-dependent or random component.
	agent := Agent{
		ID: "x", Name: "y", OwnerPartner: "z", OwnerUsername: "w",
	}
	a, _ := json.Marshal(ApplySafeguards(agent))
	b, _ := json.Marshal(ApplySafeguards(agent))
	if string(a) != string(b) {
		t.Errorf("safeguards should be deterministic\n  a: %s\n  b: %s", a, b)
	}
}

func TestApplySafeguards_OwnerNameOnlyReferencedOnce_PerField(t *testing.T) {
	// Sanity that the formatting doesn't accidentally double-mention the
	// owner inside a single string in an awkward way.
	agent := Agent{
		ID: "x", Name: "y", OwnerPartner: "p", OwnerUsername: "uniqueownername",
	}
	sg := ApplySafeguards(agent)
	// AI declaration mentions the owner twice by design ("operated by X, not from X directly")
	if strings.Count(sg.AIDeclaration, "uniqueownername") != 2 {
		t.Errorf("ai_declaration should mention owner exactly twice, got: %q", sg.AIDeclaration)
	}
	// Disclaimer mentions once.
	if strings.Count(sg.GuidanceDisclaimer, "uniqueownername") != 1 {
		t.Errorf("guidance_disclaimer should mention owner exactly once, got: %q", sg.GuidanceDisclaimer)
	}
}
