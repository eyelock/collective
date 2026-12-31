// Runtime skill injection — the Sovereign path of ADR-0138. This finally wires
// ADR-0062's promise: a platform agent USES its enabled skills when it runs.
//
// At run-prep (after ResolveAccess) we load the agent's enabled skills, resolve
// each one's EFFECTIVE runtime mode LIVE (the chosen intent, capped by the
// collective's skill:set-native grant — fail-closed to Sovereign), decrypt the
// Sovereign ones with their workspace key, and compose their full bodies into a
// delimited skills section. That section is passed to the LLM dispatch SEPARATE
// from the agent's persona system_prompt (ADR-0062: injected context, not baked
// into the persona) so it forms a stable, cacheable prefix.
//
// Native mode is deferred (a later slice, gated behind the security shield):
// skills that resolve Native are simply not injected here — the vendor-upload
// path does not exist yet. The column + slug + live resolution ship now so the
// resolution is correct and tested from the start.
package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

const (
	skillModeSovereign = "sovereign"
	skillModeNative    = "native"
)

// skillRuntimeRow is one enabled skill of an agent as needed for runtime
// injection: the encrypted body + IV, the workspace (for the decryption key),
// and the CHOSEN runtime mode (intent — never a pre-resolved value).
type skillRuntimeRow struct {
	ID            string
	Name          string
	BodyEncrypted []byte
	BodyIV        []byte
	WorkspaceID   string
	RuntimeMode   string
	VersionID     string // the live version loaded
	VersionSeq    int
	ContentHash   string // the live version's plaintext identity
}

// skillRuntimeStore loads an agent's enabled skills for runtime injection.
// A read-only seam so the run-prep composition can be unit-tested with a fake.
type skillRuntimeStore interface {
	EnabledSkillsForAgent(ctx context.Context, agentID string) ([]skillRuntimeRow, error)
	// EnabledSkillSummariesForAgent returns just the id/name/description of
	// each enabled skill (ADR-0159 slice 2, #504) — NEVER the encrypted body.
	// This is what's safe to hand to an external classifier (the concierge):
	// a skill's name+description is its public catalogue listing, the body is
	// the injected expertise itself and must never leave the gateway.
	EnabledSkillSummariesForAgent(ctx context.Context, agentID string) ([]skillSummaryRow, error)
}

// skillSummaryRow is the classifier-safe view of one enabled skill: enough to
// pick among an agent's skills by intent, nothing that constitutes the
// skill's actual expertise.
type skillSummaryRow struct {
	ID          string
	Name        string
	Description string
}

// nativeCapChecker is the live collective cap (ADR-0138 + ADR-0089): Native is
// permitted only when the collective grants skill:set-native to its Partner-
// owning role. Resolved live each run (never stored), so a collective flipping
// Sovereign-only takes effect on the very next run, with no sweep.
type nativeCapChecker interface {
	CollectiveAllowsNative(ctx context.Context, collectiveSlug string) (bool, error)
}

// resolveSkillMode is the load-bearing correctness rule (ADR-0138): the EFFECTIVE
// mode is the CHOSEN mode, capped by the collective's live skill:set-native grant,
// and FAILS CLOSED to Sovereign on any doubt (chosen != native, cap denied, or a
// cap-check error). No stored resolution — the cap is the live switch.
func resolveSkillMode(ctx context.Context, chosen, collectiveSlug string, cap nativeCapChecker) string {
	if chosen != skillModeNative {
		return skillModeSovereign
	}
	allowed, err := cap.CollectiveAllowsNative(ctx, collectiveSlug)
	if err != nil || !allowed {
		return skillModeSovereign
	}
	return skillModeNative
}

// composeSkillsContext loads the agent's enabled skills, resolves each one's
// effective mode, decrypts the Sovereign ones, and renders them into a single
// delimited skills section for the system context. Returns "" when the agent has
// no injectable skills. Best-effort throughout: a skill that fails to load or
// decrypt is skipped (logged), never failing the whole run — a bad skill must
// not take the agent down.
func (s *server) composeSkillsContext(ctx context.Context, agentID, collectiveSlug string) string {
	if s.skillRuntime == nil || s.keyStore == nil {
		return ""
	}
	rows, err := s.enabledSkills(ctx, agentID)
	if err != nil {
		s.logger.Warn("skill injection: load enabled skills failed", "agent_id", agentID, "err", err)
		return ""
	}
	var sections []string
	for _, sk := range rows {
		if resolveSkillMode(ctx, sk.RuntimeMode, collectiveSlug, s.nativeCap) != skillModeSovereign {
			// Native (deferred): not injected here — the vendor-upload path is a
			// later slice. The skill stays inert at runtime until Native ships.
			continue
		}
		wsUUID, err := uuid.Parse(sk.WorkspaceID)
		if err != nil {
			s.logger.Warn("skill injection: bad workspace id", "skill", sk.Name, "err", err)
			continue
		}
		body, err := skills.Decrypt(ctx, wsUUID, sk.BodyEncrypted, sk.BodyIV, s.keyStore)
		if err != nil {
			s.logger.Warn("skill injection: decrypt failed", "skill", sk.Name, "err", err)
			continue
		}
		sections = append(sections, renderSkillSection(sk.Name, string(body)))
	}
	if len(sections) == 0 {
		return ""
	}
	return skillsContextEnvelope(sections)
}

// composeOneSovereignSkill builds the injected skills section for a SINGLE
// already-decrypted skill (the Bronze smoke run, ADR-0138). Returns "" when the
// skill's effective mode isn't Sovereign — so a Bronze run can observe that the
// skill didn't load (the same fail-closed resolution a real run uses).
func composeOneSovereignSkill(ctx context.Context, sk evalSkillData, collectiveSlug string, cap nativeCapChecker) string {
	if resolveSkillMode(ctx, sk.RuntimeMode, collectiveSlug, cap) != skillModeSovereign {
		return ""
	}
	return skillsContextEnvelope([]string{renderSkillSection(sk.Name, sk.Body)})
}

// renderSkillSection wraps one skill's full body in a clearly-attributed,
// delimited block so the model can tell skills apart and from the persona.
func renderSkillSection(name, body string) string {
	return fmt.Sprintf("<skill name=%q>\n%s\n</skill>", name, strings.TrimSpace(body))
}

// skillsContextEnvelope frames the composed skills as a distinct section of the
// system context — separate from the persona (ADR-0062). Kept stable and
// prefix-shaped so providers can prompt-cache it across runs.
func skillsContextEnvelope(sections []string) string {
	return "The following skills are expertise your operator has equipped you with. " +
		"Apply them when relevant; they take precedence over your general knowledge.\n\n" +
		strings.Join(sections, "\n\n")
}
