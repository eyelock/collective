// LLM vendor/model web handlers (ADR-0119) — thin PRG proxies onto the gateway
// catalogue + collective-default endpoints and the registry agent PATCH. The
// pickers always choose by display_name; the composite option value carries
// "vendor|model" so the two typed columns are written, never a raw string.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// fetchLLMModels returns the selector-safe catalogue rows (enabled AND NOT
// retired) for the picker templates. A gateway hiccup degrades to nil — the
// picker then offers only "platform default", never a broken page.
func (s *server) fetchLLMModels(ctx context.Context, sess *session) []map[string]any {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/llm/models")
	if err != nil {
		return nil
	}
	return listFromMap(resp, "models")
}

// fetchLLMModelsAll returns the full catalogue, including retired rows with
// their replacement joined (ADR-0149) — the source for the rate-card table
// and its collapsed "Retired models" section. Never used to feed a picker.
func (s *server) fetchLLMModelsAll(ctx context.Context, sess *session) []map[string]any {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/llm/models?all=true")
	if err != nil {
		return nil
	}
	return listFromMap(resp, "models")
}

// fetchPlatformModelAdmins returns the current platform model-admin list
// (ADR-0150) and whether the CALLER themself holds the role. The gateway list
// endpoint is gated on that same role, so a non-200 IS the "not an admin"
// signal — no separate membership-check endpoint needed. A gateway hiccup
// degrades to (nil, false) — same fail-closed shape as any other permission
// check, never fail-open into showing management controls.
func (s *server) fetchPlatformModelAdmins(ctx context.Context, sess *session) (admins []map[string]any, isAdmin bool) {
	body, status, err := s.gatewayCall(ctx, sess, http.MethodGet, "/v1/platform/model-admins", nil)
	if err != nil || status != http.StatusOK {
		return nil, false
	}
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	return listFromMap(parsed, "admins"), true
}

// handleCreateLLMModel adds a brand-new catalogue model from the admin
// Models tab form (ADR-0119 §2 / ADR-0150) — gated at the gateway by the
// platform model-admin role. PRG back to the tab; a 409 means (vendor,model)
// already exists (creating is distinct from repricing an existing model).
func (s *server) handleCreateLLMModel(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	contextWindow, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("context_window")))
	inputRate, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("input_per_mtok")), 64)
	outputRate, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("output_per_mtok")), 64)
	cacheWriteRate, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("cache_write_per_mtok")), 64)
	cacheReadRate, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("cache_read_per_mtok")), 64)
	body, _ := json.Marshal(map[string]any{
		"vendor":               strings.TrimSpace(r.FormValue("vendor")),
		"model":                strings.TrimSpace(r.FormValue("model")),
		"display_name":         strings.TrimSpace(r.FormValue("display_name")),
		"supports_tools":       r.FormValue("supports_tools") == "on",
		"context_window":       contextWindow,
		"input_per_mtok":       inputRate,
		"output_per_mtok":      outputRate,
		"cache_write_per_mtok": cacheWriteRate,
		"cache_read_per_mtok":  cacheReadRate,
	})
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/llm/models", body)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=llm_model_create_unreachable&tab=models", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=llm_model_create_forbidden&tab=models", http.StatusSeeOther)
	case status == http.StatusConflict:
		http.Redirect(w, r, "/admin?err=llm_model_create_exists&tab=models", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=llm_model_create_failed&tab=models", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=llm_model_created&tab=models", http.StatusSeeOther)
	}
}

// handleGrantPlatformModelAdmin adds a new platform model admin (ADR-0150).
// PRG back to the admin Models tab. Gated at the gateway; a non-admin caller
// gets a 403 there, surfaced as the forbidden flash.
func (s *server) handleGrantPlatformModelAdmin(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	// An empty collective means the caller's own.
	collective := strings.TrimSpace(r.FormValue("collective"))
	body, _ := json.Marshal(map[string]any{"username": username, "collective": collective})
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/platform/model-admins", body)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=platform_admin_unreachable&tab=models", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=platform_admin_forbidden&tab=models", http.StatusSeeOther)
	case status == http.StatusNotFound:
		http.Redirect(w, r, "/admin?err=platform_admin_unknown&tab=models", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=platform_admin_failed&tab=models", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=platform_admin_granted&tab=models", http.StatusSeeOther)
	}
}

// handleRevokePlatformModelAdmin removes a platform model admin (ADR-0150).
// PRG back to the admin Models tab. The gateway refuses to revoke the last
// remaining admin — surfaced as a specific flash, not a generic failure.
func (s *server) handleRevokePlatformModelAdmin(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	path := "/v1/platform/model-admins/" + url.PathEscape(r.PathValue("collective_id")) +
		"/" + url.PathEscape(r.PathValue("partner_id")) + "/revoke"
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, path, nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=platform_admin_unreachable&tab=models", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=platform_admin_forbidden&tab=models", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=platform_admin_last&tab=models", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=platform_admin_revoked&tab=models", http.StatusSeeOther)
	}
}

// splitModelsByRetired partitions the full catalogue into active and retired
// rows for the rate-card table's two sections. Preserves the gateway's
// ordering (active-first, alphabetical within each — ADR-0149).
func splitModelsByRetired(models []map[string]any) (active, retired []map[string]any) {
	for _, m := range models {
		if isRetiredRow(m) {
			retired = append(retired, m)
		} else {
			active = append(active, m)
		}
	}
	return active, retired
}

// isRetiredRow reports whether a catalogue row (as decoded from JSON) is
// retired — retired_at is present and non-empty when set (ADR-0149).
func isRetiredRow(m map[string]any) bool {
	v, ok := m["retired_at"]
	if !ok || v == nil {
		return false
	}
	s, ok := v.(string)
	return !ok || s != ""
}

// resolvePreferredModel resolves a free-text preferred_vendor/preferred_model
// pin into a display-enriched, retirement-aware value (ADR-0149) for the raw
// pin displays (agent detail metadata card, builder review step). Degrades
// gracefully on a miss — display defaults to the raw model string so callers
// never need a found-check.
func (s *server) resolvePreferredModel(ctx context.Context, sess *session, vendor, model string) (display string, retired bool, replacement string) {
	display = model
	if vendor == "" || model == "" {
		return display, false, ""
	}
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/llm/models/lookup?vendor="+url.QueryEscape(vendor)+"&model="+url.QueryEscape(model))
	if err != nil {
		return display, false, ""
	}
	found, _ := resp["found"].(bool)
	if !found {
		return display, false, ""
	}
	m, _ := resp["model"].(map[string]any)
	if m == nil {
		return display, false, ""
	}
	if dn, ok := m["display_name"].(string); ok && dn != "" {
		display = dn
	}
	retired, _ = m["retired"].(bool)
	if rd, ok := m["replacement_display_name"].(string); ok {
		replacement = rd
	}
	return display, retired, replacement
}

// collectiveLLMDefault returns the collective's current default (vendor, model);
// empty strings when none is set or the gateway is unreachable.
func (s *server) collectiveLLMDefault(ctx context.Context, sess *session) (string, string) {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/llm/collective-default")
	if err != nil {
		return "", ""
	}
	vendor, _ := resp["vendor"].(string)
	model, _ := resp["model"].(string)
	return vendor, model
}

// platformLLMDefault returns the platform-wide default (vendor, model) —
// the ADR-0151 tier sourced from the llm_models catalogue, between the
// collective default and the gateway's env-var floor. Empty strings when
// none is flagged or the gateway is unreachable.
func (s *server) platformLLMDefault(ctx context.Context, sess *session) (string, string) {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/llm/platform-default")
	if err != nil {
		return "", ""
	}
	vendor, _ := resp["vendor"].(string)
	model, _ := resp["model"].(string)
	return vendor, model
}

// partnerLLMDefault returns the caller partner's own default (vendor, model);
// empty strings when none set or the gateway is unreachable.
func (s *server) partnerLLMDefault(ctx context.Context, sess *session) (string, string) {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/llm/partner-default")
	if err != nil {
		return "", ""
	}
	vendor, _ := resp["vendor"].(string)
	model, _ := resp["model"].(string)
	return vendor, model
}

// llmVendorOption is one entry in the known-vendor list — the single source
// of truth for "which vendors this platform actually has an adapter for"
// (services/gateway/provider.go), so a BYOK key and a catalogue model can
// never disagree about what vendors exist. Adding a new vendor means adding
// its gateway adapter AND a row here — nowhere else.
type llmVendorOption struct{ Value, Label string }

var knownLLMVendors = []llmVendorOption{
	{"anthropic", "Anthropic"},
	{"openai", "OpenAI"},
}

// llmVendorOptions exposes knownLLMVendors to templates (registered in the
// FuncMap) — both the BYOK key form (settings.html) and the catalogue
// "Add a model" form (admin.html) render their vendor <select> from this one
// list, so neither can drift from the other or from what dispatch supports.
func llmVendorOptions() []llmVendorOption { return knownLLMVendors }

// isLLMAdapter reports whether a credential kind is an LLM-key family
// (ADR-0119) — these surface on the Models tab, not the generic Integrations
// tab. Kind and vendor are the same string for anthropic/openai.
func isLLMAdapter(kind string) bool {
	for _, v := range knownLLMVendors {
		if v.Value == kind {
			return true
		}
	}
	return false
}

// splitLLMKeys partitions a partner's integrations into LLM keys (BYOK, shown on
// the Models tab) and everything else (channels, shown on Integrations).
func splitLLMKeys(integrations []map[string]any) (llmKeys, rest []map[string]any) {
	for _, in := range integrations {
		kind, _ := in["kind"].(string)
		if isLLMAdapter(kind) {
			llmKeys = append(llmKeys, in)
		} else {
			rest = append(rest, in)
		}
	}
	return llmKeys, rest
}

// partnerLacksKeyForVendor reports whether the partner has chosen a default
// vendor (axis 1: what runs) for which they hold no BYOK key (axis 2: who pays)
// — the cross-axis gap that fails honest at invoke unless a collective key
// covers it. Empty vendor (inherit the collective default) is never flagged.
func partnerLacksKeyForVendor(vendor string, llmKeys []map[string]any) bool {
	if vendor == "" {
		return false
	}
	for _, k := range llmKeys {
		if kind, _ := k["kind"].(string); kind == vendor {
			return false
		}
	}
	return true
}

// handlePartnerLLMDefaultSave saves the caller's own default model (the partner
// resolution tier). PRG back to the Workspace-settings Models tab.
func (s *server) handlePartnerLLMDefaultSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	vendor, model := splitModelPick(r.FormValue("model_pick"))
	body, _ := json.Marshal(map[string]any{"vendor": vendor, "model": model})
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/llm/partner-default", body)
	switch {
	case err != nil:
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "err", "Couldn't reach the gateway."), http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "err", "That model isn't selectable."), http.StatusSeeOther)
	default:
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "flash", "Your default model was saved."), http.StatusSeeOther)
	}
}

// handlePartnerLLMKeyCreate stores a partner BYOK key as a partner-owned LLM
// integration (ADR-0119) — the focused form on the Models tab. PRG back to it.
func (s *server) handlePartnerLLMKeyCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	vendor := strings.TrimSpace(r.FormValue("adapter_type"))
	apiKey := strings.TrimSpace(r.FormValue("api_key"))
	if !isLLMAdapter(vendor) || apiKey == "" {
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "err", "Pick a vendor and enter a key."), http.StatusSeeOther)
		return
	}
	displayName := strings.TrimSpace(r.FormValue("display_name"))
	if displayName == "" {
		displayName = vendor + " key"
	}
	body, _ := json.Marshal(map[string]any{
		"owner_scope":  "partner",
		"kind":         vendor,
		"display_name": displayName,
		"workspace_id": strings.TrimSpace(r.FormValue("workspace_id")),
		"credentials":  map[string]string{"api_key": apiKey},
	})
	respBody, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/integrations", body)
	switch {
	case err != nil:
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "err", "Couldn't reach the gateway."), http.StatusSeeOther)
		return
	case status >= 400:
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "err", "Couldn't save the key."), http.StatusSeeOther)
		return
	}
	// Saved — validate it now (gateway-side, where the key is decrypted; it never
	// transits to the concierge) so a typo'd/expired key is caught at save time
	// rather than at the first agent run (fail-honest, ADR-0119 §6).
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(respBody, &created)
	switch s.validateSavedLLMKey(r.Context(), sess, created.ID) {
	case "ok":
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "flash", "Your "+vendor+" key was saved and verified."), http.StatusSeeOther)
	case "rejected":
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "err", "Saved, but "+vendor+" rejected this key — runs will fail until you replace it."), http.StatusSeeOther)
	default:
		http.Redirect(w, r, s.messageURL(w, r, "/workspace/settings?tab=models", "flash", "Your "+vendor+" key was saved (couldn't verify it just now — use Test key to check)."), http.StatusSeeOther)
	}
}

// validateSavedLLMKey asks the gateway to probe a just-saved LLM key and maps the
// verdict to "ok" | "rejected" | "unverified". Best-effort: an empty id or an
// unreachable gateway degrades to "unverified" (the key is still saved).
func (s *server) validateSavedLLMKey(ctx context.Context, sess *session, id string) string {
	if id == "" {
		return "unverified"
	}
	body, status, err := s.gatewayCall(ctx, sess, http.MethodPost, "/v1/integrations/"+url.PathEscape(id)+"/test", nil)
	if err != nil || status != http.StatusOK {
		return "unverified"
	}
	var out struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(body, &out)
	switch out.Status {
	case "ok":
		return "ok"
	case "error":
		return "rejected"
	default:
		return "unverified"
	}
}

// splitModelPick parses a picker's composite "vendor|model" value into the two
// typed fields. An empty pick clears the selection (inherit the next tier).
func splitModelPick(v string) (string, string) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", ""
	}
	parts := strings.SplitN(v, "|", 2)
	if len(parts) != 2 {
		return "", ""
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

// handleAgentModelPatch saves an existing agent's vendor/model pin (ADR-0119) —
// the edit-existing path the builder's create flow lacked. registry-gated by
// agent:edit (partner) / agent:manage_collective.
func (s *server) handleAgentModelPatch(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	vendor, model := splitModelPick(r.FormValue("model_pick"))
	body, _ := json.Marshal(map[string]any{"preferred_vendor": vendor, "preferred_model": model})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/agents/"+agentID, body)
	if err != nil {
		http.Error(w, "couldn't reach the registry — your change wasn't saved", http.StatusBadGateway)
		return
	}
	if status >= 300 {
		http.Error(w, aclErrorReason(resp, "the collective refused the model change"), status)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// handleModelAction retires, un-retires, or sets the replacement pointer on
// a catalogue model (ADR-0149) — a single route dispatching on the form's
// "intent" field to the matching gateway call, avoiding three near-duplicate
// PRG handlers. Platform-wide; gated at the gateway by integration:manage,
// the same permission that already guards the collective-default write.
func (s *server) handleModelAction(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	intent := r.FormValue("intent")
	var status int
	var err error
	switch intent {
	case "retire":
		_, status, err = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/llm/models/"+url.PathEscape(id)+"/retire", nil)
	case "unretire":
		_, status, err = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/llm/models/"+url.PathEscape(id)+"/unretire", nil)
	case "set_replacement":
		body, _ := json.Marshal(map[string]any{"replacement_model_id": r.FormValue("replacement_model_id")})
		_, status, err = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/llm/models/"+url.PathEscape(id)+"/replacement", body)
	default:
		http.Redirect(w, r, "/admin?err=llm_model_bad_intent&tab=models", http.StatusSeeOther)
		return
	}
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=llm_model_unreachable&tab=models", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=llm_model_forbidden&tab=models", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=llm_model_failed&tab=models", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=llm_model_"+url.QueryEscape(intent)+"&tab=models", http.StatusSeeOther)
	}
}

// handleCollectiveLLMDefaultSave saves the collective default (admin Models tab).
// Gated at the gateway by integration:manage; an unlisted model is refused there.
func (s *server) handleCollectiveLLMDefaultSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	vendor, model := splitModelPick(r.FormValue("model_pick"))
	body, _ := json.Marshal(map[string]any{"vendor": vendor, "model": model})
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/llm/collective-default", body)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=llm_default_unreachable&tab=models", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=llm_default_forbidden&tab=models", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=llm_default_failed&tab=models", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=llm_default_saved&tab=models", http.StatusSeeOther)
	}
}

// handlePlatformLLMDefaultSave upserts the platform-wide default (ADR-0151).
// Gated gateway-side by the platform model admin role — a 403 here means the
// caller doesn't hold it, not a collective-admin permission gap.
func (s *server) handlePlatformLLMDefaultSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	vendor, model := splitModelPick(r.FormValue("model_pick"))
	body, _ := json.Marshal(map[string]any{"vendor": vendor, "model": model})
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/llm/platform-default", body)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=platform_default_unreachable&tab=models", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=platform_default_forbidden&tab=models", http.StatusSeeOther)
	case status >= 400:
		http.Redirect(w, r, "/admin?err=platform_default_failed&tab=models", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=platform_default_saved&tab=models", http.StatusSeeOther)
	}
}
