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

// A collective-owned agent has no owner to name: every sentence must still be
// complete, and no engagement may be offered.
func TestApplySafeguards_CollectiveOwned(t *testing.T) {
	sg := ApplySafeguards(Agent{ID: "a", Name: "tell-me-a-joke", OwnerScope: "collective"})

	for field, c := range map[string]struct{ got, want string }{
		"ai_declaration":      {sg.AIDeclaration, "This response is from an AI agent run by the collective, not by a person."},
		"guidance_disclaimer": {sg.GuidanceDisclaimer, "This is general guidance only and does not constitute professional advice."},
		"escalation_path.description": {sg.EscalationPath.Description,
			"The collective runs this agent, so there is no individual owner to request a consultancy engagement with."},
		"escalation_path.method":         {sg.EscalationPath.Method, "none"},
		"escalation_path.agent_id":       {sg.EscalationPath.AgentID, "a"},
		"source_attribution.agent":       {sg.SourceAttribution.Agent, "tell-me-a-joke"},
		"source_attribution.owner_scope": {sg.SourceAttribution.OwnerScope, "collective"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", field, c.got, c.want)
		}
	}
}

// A member's agent reads as it did: no owner_scope in the JSON.
func TestApplySafeguards_MemberOwnedOmitsOwnerScope(t *testing.T) {
	b, err := json.Marshal(ApplySafeguards(Agent{ID: "a", Name: "n", OwnerPartner: "p", OwnerUsername: "kai", OwnerScope: "partner"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "owner_scope") {
		t.Errorf("owner_scope must be omitted for a member's agent: %s", b)
	}
}
