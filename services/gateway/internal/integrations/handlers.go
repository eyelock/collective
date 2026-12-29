// handlers.go — the unified integration-instance API (ADR-0097,
// consolidating ADR-0070/0086/0091 onto the one `integrations` table of
// ADR-0086). ONE resource serves both owner scopes; authorization derives
// from the LOADED ROW's owner_scope, never the URL: partner-owned rows answer
// only to their owning partner, collective-owned rows to integration:manage
// (checked through the registry — ADR-0015/0037, never local role SQL).
//
// Routes:
//
//	GET    /v1/integrations                 — caller's own instances, plus the
//	                                          collective's for admins (ADR-0091)
//	POST   /v1/integrations                 — register an instance; the body's
//	                                          owner_scope picks the scope
//	PATCH  /v1/integrations/{id}            — edit display_name / credentials
//	                                          (blank keeps, non-empty overwrites)
//	DELETE /v1/integrations/{id}            — remove an instance
//	POST   /v1/integrations/{id}/test       — live ListContainers probe
//	GET    /v1/integrations/{id}/containers — internal/containers (ADR-0179
//	                                          slice 3)
//
// Cross-domain dependencies (ADR-0179 Tier 2 slice 4): Collectives/Perms are
// the ordinary narrow seams every domain uses; Signer (libs/auth, a leaf) and
// Schedule/ScheduleDeps (internal/schedule, Tier 1) are concrete/already-
// exported types, imported directly, no adapter needed. LLM is the one real
// narrow interface this domain defines onto a not-yet-moved domain — the
// credential probe's single call into the llm/llm_core domain (package main).
package integrations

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

	emailadapter "github.com/eyelock/collective/adapters/email"
	slackadapter "github.com/eyelock/collective/adapters/slack"
	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/containers"
	"github.com/eyelock/collective/services/gateway/internal/perms"
	"github.com/eyelock/collective/services/gateway/internal/schedule"
)

// personalOnlyKinds are always partner-owned — a calendar credential is
// inherently a personal grant; the collective itself has no calendar to
// connect, so registering one at collective scope is rejected outright
// rather than silently accepted and never usable.
var personalOnlyKinds = map[string]bool{
	"ical":   true,
	"caldav": true,
}

// isScheduleCalendarAdapter names the adapter types the Schedule spine's
// poll loop, test probe, and disconnect hook special-case (ADR-0162 §6).
func isScheduleCalendarAdapter(adapterType string) bool {
	return adapterType == "ical" || adapterType == "caldav"
}

// isLLMVendor reports whether a vendor/adapter_type is an LLM-key family
// (ADR-0119) — the adapters that carry a validatable BYOK key. Leaf-
// duplicated from the llm/llm_core domain (package main, not moved): a fixed
// two-vendor set baked into ADR-0119, zero domain logic, same shape as Stage
// 0's rowScanner/newUUID duplication.
func isLLMVendor(v string) bool {
	return v == "anthropic" || v == "openai"
}

// KeyValidator is the narrow seam onto the llm/llm_core domain (package
// main, not yet moved) — the credential probe's one call for an LLM BYOK
// vendor key: a cheap, no-spend auth probe run gateway-side where the key is
// decrypted, so it never leaves the gateway (ADR-0119 BYOK invariant).
type KeyValidator interface {
	ValidateKey(ctx context.Context, vendor, apiKey string) error
}

// Deps holds exactly the dependencies the integrations handlers need.
type Deps struct {
	Store        Store
	Collectives  collective.Resolver
	Perms        perms.Checker
	Logger       *slog.Logger
	Signer       *auth.Signer
	Schedule     schedule.Store
	ScheduleDeps *schedule.Deps
	LLM          KeyValidator
}

// RequireIntegrationManage gates collective-scope integration operations on
// the integration:manage permission at collective scope, via the registry.
// The reason is the denial message — context-specific at each call site.
// Exported — bindings (package main, not yet moved) calls this directly for
// its own lender-rule checks on a collective-owned credential.
func (d *Deps) RequireIntegrationManage(w http.ResponseWriter, r *http.Request, collectiveID, callerID, reason string) bool {
	if d.Perms == nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission checker unavailable"})
		return false
	}
	ok, err := d.Perms.HasPermission(r.Context(), authctx.CollectiveSlug(r.Context()), callerID, "integration:manage", "collective", collectiveID)
	if err != nil {
		d.Logger.Error("integration manage check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return false
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": reason})
		return false
	}
	return true
}

// integrationRowGuard loads an instance and authorizes the caller for
// write-level access per the ROW's scope: a partner-owned row answers only to
// its owner (someone else's row and a missing row are the same 404 —
// indistinguishable); a collective-owned row requires integration:manage.
// Writes the error response itself when !ok.
func (d *Deps) integrationRowGuard(w http.ResponseWriter, r *http.Request, collectiveID, callerID, id string) (IntegrationHead, bool) {
	notFound := func() (IntegrationHead, bool) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "integration not found"})
		return IntegrationHead{}, false
	}
	if _, err := uuid.Parse(id); err != nil {
		return notFound()
	}
	head, found, err := d.Store.IntegrationHead(r.Context(), collectiveID, id)
	if err != nil {
		d.Logger.Error("integration lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return IntegrationHead{}, false
	}
	if !found || (head.OwnerScope == OwnerScopePartner && head.PartnerID != callerID) {
		return notFound()
	}
	if head.OwnerScope == OwnerScopeCollective &&
		!d.RequireIntegrationManage(w, r, collectiveID, callerID, "missing permission: integration:manage") {
		return IntegrationHead{}, false
	}
	return head, true
}

// slackEnrich captures workspace identity via auth.test so channel/message
// deep-links resolve. Non-fatal — a transient failure shouldn't block saving
// valid credentials; deep-links fall back to app_redirect. Returns the meta
// patch when the workspace URL was learned, nil otherwise.
func (d *Deps) slackEnrich(ctx context.Context, creds map[string]string) map[string]any {
	// The team id is what auth.test says of this token, never what was stored or
	// submitted: absent means the workspace is not confirmed.
	delete(creds, "team_id")
	client := slackadapter.NewClient(creds["api_base"], creds["bot_token"], outbound.Client(10*time.Second))
	ws, err := client.AuthTest(ctx)
	if err != nil {
		d.Logger.Warn("slack auth.test failed during save; deep-links will use app_redirect fallback", "err", err)
		return nil
	}
	var meta map[string]any
	if ws.URL != "" {
		creds["workspace_url"] = ws.URL
		meta = map[string]any{"workspace_url": ws.URL}
	}
	if ws.TeamID != "" {
		creds["team_id"] = ws.TeamID
	}
	return meta
}

// ---- GET /v1/integrations ----------------------------------------------------

// HandleListIntegrations returns every instance visible to the caller in one
// list (rows carry owner_scope): their own partner-owned rows always, the
// collective-owned rows only when they hold integration:manage (ADR-0091 —
// only admins bind collective instances, so nobody else has a use for them).
// The permission read is best-effort: a registry failure omits the collective
// rows rather than failing the caller's own list.
//
//	@Summary      List integrations
//	@Description  Returns the caller's partner-owned integration instances. Collective-owned instances are included for members with integration:manage.
//	@Tags         integrations
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/integrations [get]
func (d *Deps) HandleListIntegrations(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	list, err := d.Store.ListPartnerIntegrations(r.Context(), collectiveID, callerID)
	if err != nil {
		d.Logger.Error("list integrations failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if d.Perms != nil {
		ok, perr := d.Perms.HasPermission(r.Context(), authctx.CollectiveSlug(r.Context()), callerID, "integration:manage", "collective", collectiveID)
		switch {
		case perr != nil:
			d.Logger.Warn("integration manage check failed; omitting collective rows", "err", perr)
		case ok:
			clist, cerr := d.Store.ListCollectiveIntegrations(r.Context(), collectiveID)
			if cerr != nil {
				d.Logger.Error("list collective integrations failed", "err", cerr)
				httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
				return
			}
			list = append(list, clist...)
		}
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"integrations": list})
}

// ---- POST /v1/integrations ---------------------------------------------------

type createIntegrationRequest struct {
	OwnerScope  string `json:"owner_scope"`
	Kind        string `json:"kind"`
	DisplayName string `json:"display_name"`
	WorkspaceID string `json:"workspace_id"`
	// Credentials holds the kind's fields. Jira with an API token takes
	// site_url, token and account_email (the account that made the token).
	Credentials map[string]string `json:"credentials"`
	Meta        map[string]any    `json:"meta,omitempty"`
	// EnabledSpines must be a subset of spinesForKind[kind] (validated below);
	// an explicit empty slice is a credential that backs no spine at all
	// (email, anthropic, openai).
	EnabledSpines []string `json:"enabled_spines"`
}

// HandleCreateIntegration registers a new integration instance.
//
//	@Summary      Create integration
//	@Description  Registers an external-system integration. Set owner_scope to "partner" (default) or "collective" (requires integration:manage).
//	@Tags         integrations
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      createIntegrationRequest  true  "Integration payload"
//	@Success      201   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      403   {object}  map[string]string
//	@Router       /v1/integrations [post]
func (d *Deps) HandleCreateIntegration(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	var req createIntegrationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	if req.OwnerScope == "" {
		req.OwnerScope = OwnerScopePartner
	}
	if req.OwnerScope != OwnerScopePartner && req.OwnerScope != OwnerScopeCollective {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "owner_scope must be partner or collective"})
		return
	}
	if _, ok := spinesForKind[req.Kind]; !ok {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "unknown kind"})
		return
	}
	if personalOnlyKinds[req.Kind] && req.OwnerScope == OwnerScopeCollective {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "a calendar integration is always personal — connect it from your own Workspace settings"})
		return
	}
	if req.DisplayName == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "display_name is required"})
		return
	}
	if req.Credentials == nil {
		req.Credentials = map[string]string{}
	}
	if req.Meta == nil {
		req.Meta = map[string]any{}
	}

	spines, err := validateEnabledSpines(req.Kind, req.EnabledSpines)
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": err.Error()})
		return
	}

	req.Credentials = canonicalCreds(req.Kind, req.Credentials)

	params := CreatePartnerIntegrationParams{
		CollectiveID:  collectiveID,
		OwnerScope:    req.OwnerScope,
		Kind:          req.Kind,
		EnabledSpines: spines,
		DisplayName:   req.DisplayName,
		Credentials:   req.Credentials,
		Meta:          req.Meta,
	}
	if req.OwnerScope == OwnerScopeCollective {
		if !d.RequireIntegrationManage(w, r, collectiveID, callerID, "missing permission: integration:manage") {
			return
		}
	} else {
		wsID, err := uuid.Parse(req.WorkspaceID)
		if err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "workspace_id must be a valid UUID"})
			return
		}
		params.PartnerID = callerID
		params.WorkspaceID = wsID
	}

	if req.Kind == "slack" {
		if meta := d.slackEnrich(r.Context(), req.Credentials); meta != nil {
			for k, v := range meta {
				req.Meta[k] = v
			}
		}
	}

	id, err := d.Store.CreatePartnerIntegration(r.Context(), params)
	if err != nil {
		d.Logger.Error("integration create failed", "err", err, "kind", req.Kind, "scope", req.OwnerScope)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusCreated, map[string]string{"status": "ok", "id": id, "kind": req.Kind})
}

// ---- PATCH /v1/integrations/{id} ----------------------------------------------

type patchIntegrationRequest struct {
	DisplayName string `json:"display_name"`
	// Credentials holds the fields to change; a blank one keeps the stored value,
	// except webhook_secret when the edit points a GitHub or JIRA integration at
	// another server: then it is cleared unless a different one is sent.
	Credentials map[string]string `json:"credentials"`
	// EnabledSpines is nil to leave the capability set untouched; a non-nil
	// (including empty) slice replaces it, validated against
	// spinesForKind[head.Kind] (ADR-0180).
	EnabledSpines []string `json:"enabled_spines,omitempty"`
}

// mergeCreds overlays submitted credential fields onto the stored set:
// non-empty values overwrite, blank fields keep the stored value. Secrets are
// write-only — the edit form can't round-trip them, so blank means "unchanged".
func mergeCreds(stored, overlay map[string]string) map[string]string {
	out := make(map[string]string, len(stored)+len(overlay))
	for k, v := range stored {
		out[k] = v
	}
	for k, v := range overlay {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// addressSecrets pairs each credential field that names a server with the
// write-only fields that are presented to that server.
var addressSecrets = []struct {
	address string
	secrets []string
}{
	{"api_base", []string{"bot_token", "token"}},
	{"site_url", []string{"token", "refresh_token"}},
	{"endpoint_url", []string{"access_key", "secret_key"}},
	{"smtp_host", []string{"smtp_password"}},
	{"imap_host", []string{"imap_password"}},
	{"caldav_url", []string{"app_password"}},
}

// secretsToReenter reports the first address the overlay changes whose stored
// secrets it does not also submit, and those secrets. A stored secret goes only
// to the address it was saved with unless the caller enters it again.
func secretsToReenter(stored, overlay map[string]string) (address string, missing []string) {
	for _, a := range addressSecrets {
		if overlay[a.address] == "" || overlay[a.address] == stored[a.address] {
			continue
		}
		for _, secret := range a.secrets {
			if stored[secret] != "" && overlay[secret] == "" {
				missing = append(missing, secret)
			}
		}
		if len(missing) > 0 {
			return a.address, missing
		}
	}
	return "", nil
}

// HandlePatchIntegration edits an instance in place: display_name and/or
// credential fields. kind is immutable (a different system is a
// different instance — Remove covers that), and the id never changes, so
// bindings survive the edit by construction.
//
//	@Summary      Update integration
//	@Description  Edit display_name and/or credentials. Blank credential fields keep the stored value (secrets are write-only). Changing an address (api_base, site_url, endpoint_url, smtp_host, imap_host, caldav_url) needs the secrets used with it in the same request.
//	@Tags         integrations
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string                    true  "Integration UUID"
//	@Param        body  body      patchIntegrationRequest   true  "Fields to update"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Router       /v1/integrations/{id} [patch]
func (d *Deps) HandlePatchIntegration(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	head, ok := d.integrationRowGuard(w, r, collectiveID, callerID, id)
	if !ok {
		return
	}
	var req patchIntegrationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON"})
		return
	}
	if req.DisplayName == "" && len(req.Credentials) == 0 && req.EnabledSpines == nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "nothing to update"})
		return
	}

	var spines []string
	if req.EnabledSpines != nil {
		validated, err := validateEnabledSpines(head.Kind, req.EnabledSpines)
		if err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": err.Error()})
			return
		}
		spines = validated
	}

	// Merge = decrypt stored set, overlay non-empty fields, re-encrypt the
	// whole map — a partial credential set is never stored.
	stored, err := d.Store.GetPartnerIntegrationCreds(r.Context(), id)
	if err != nil {
		d.Logger.Error("integration creds load failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "credential load failed"})
		return
	}
	// A Jira site address counts the same under either of its field names, on
	// both sides: one already saved is not new, and a new one needs its secrets.
	stored, req.Credentials = withSiteURL(head.Kind, stored), withSiteURL(head.Kind, req.Credentials)
	if address, missing := secretsToReenter(stored, req.Credentials); address != "" {
		reason := fmt.Sprintf("changing %s needs %s entered again", address, strings.Join(missing, " and "))
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": reason})
		return
	}
	merged := mergeCreds(stored, req.Credentials)

	// Re-learn the Slack workspace identity when its connection fields change.
	var meta map[string]any
	if head.Kind == "slack" && (req.Credentials["bot_token"] != "" || req.Credentials["api_base"] != "") {
		meta = d.slackEnrich(r.Context(), merged)
	}

	if err := d.Store.UpdateIntegration(r.Context(), collectiveID, id, req.DisplayName, merged, meta, spines); err != nil {
		d.Logger.Error("integration update failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": id, "kind": head.Kind})
}

// ---- DELETE /v1/integrations/{id} ----------------------------------------------

// HandleDeleteIntegration removes an integration instance.
//
//	@Summary      Delete integration
//	@Tags         integrations
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Integration UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/integrations/{id} [delete]
func (d *Deps) HandleDeleteIntegration(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	head, ok := d.integrationRowGuard(w, r, collectiveID, callerID, id)
	if !ok {
		return
	}
	if err := d.Store.DeleteIntegration(r.Context(), collectiveID, id); err != nil {
		d.Logger.Error("integration delete failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	// Disconnect purges the busy data it wrote AND revokes auto-confirm —
	// fail-closed (epic #494 item 3): a removed calendar must never leave
	// stale busy intervals blocking slots, and auto-confirm must never keep
	// running on a partner Collective can no longer see the whole calendar of.
	if isScheduleCalendarAdapter(head.Kind) {
		source := head.Kind + ":" + id
		if err := d.Schedule.PurgeExternalBusyIntervals(r.Context(), collectiveID, head.PartnerID, source); err != nil {
			d.Logger.Error("external busy interval purge failed on disconnect", "integration_id", id, "err", err)
		}
		d.ScheduleDeps.RevertToHumanConfirmation(r.Context(), collectiveID, head.PartnerID, "your calendar integration was disconnected, so bookings now need your confirmation again")
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---- POST /v1/integrations/{id}/set-notification-sender ------------------------

// HandleSetNotificationSender designates a collective-owned email integration
// as the notification sender (ADR-0102 §6). Clears any previous designee in
// the same collective — only one instance can be the platform voice at a time.
func (d *Deps) HandleSetNotificationSender(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	head, ok := d.integrationRowGuard(w, r, collectiveID, callerID, id)
	if !ok {
		return
	}
	if head.Kind != "email" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "only email integrations can be the notification sender"})
		return
	}
	if head.OwnerScope != OwnerScopeCollective {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "notification sender must be a collective-owned integration"})
		return
	}
	if err := d.Store.SetNotificationSender(r.Context(), collectiveID, id); err != nil {
		d.Logger.Error("set notification sender failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": id})
}

// ---- GET /v1/internal/email-notification-sender --------------------------------

// internalEmailConfigAudience is the call-token aud for the notifier's
// startup fetch of the notification-sender credentials.
const internalEmailConfigAudience = "collective:internal/email-config"

// HandleInternalEmailSender returns the decrypted credentials for the
// collective's designated notification sender email instance (ADR-0102 §6).
// Call-token authenticated — same bare-trust model as /v1/internal/dispatch.
// The collective_id comes from the token's claims, not the URL.
func (d *Deps) HandleInternalEmailSender(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, errMsg := auth.VerifyCallToken(rawToken, d.Signer.PublicJWKS(), d.Signer.Issuer(), internalEmailConfigAudience)
	if errMsg != "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal service auth failed"})
		return
	}
	collectiveID := claims.CollectiveID
	if _, err := uuid.Parse(collectiveID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "collective_id must be a UUID"})
		return
	}
	creds, found, err := d.Store.GetNotificationSenderCreds(r.Context(), collectiveID)
	if err != nil {
		d.Logger.Error("get notification sender creds failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "not_found", "reason": "no notification sender configured"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"status": "ok", "credentials": creds})
}

// ---- POST /v1/integrations/{id}/test --------------------------------------------

// HandleTestIntegration verifies stored credentials actually work by making
// one live ListContainers call with the instance's creds — the same probe for
// both scopes, so both pages offer the same Test button. Returns 200 with
// {status, detail, container_count} for success and credential rejection
// alike, so the owner can read either outcome.
//
//	@Summary      Test integration credentials
//	@Description  Makes one live API call with the stored credentials and returns success or a readable error. Always returns 200 — check the status field.
//	@Tags         integrations
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Integration UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/integrations/{id}/test [post]
func (d *Deps) HandleTestIntegration(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	head, ok := d.integrationRowGuard(w, r, collectiveID, callerID, id)
	if !ok {
		return
	}
	creds, err := d.Store.GetPartnerIntegrationCreds(r.Context(), id)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "credential load failed"})
		return
	}
	result := d.probeAdapterCredentials(r.Context(), collectiveID, id, head.PartnerID, representativeAdapterType(head.Kind, head.EnabledSpines), creds)
	httpx.RespondJSON(w, http.StatusOK, result.toMap())
}

// probeResult is one adapter-credential probe's verdict — shared shape
// between the legacy single-adapter /test endpoint and the per-spine
// /validate endpoint (ADR-0180 S2), so both report identically.
type probeResult struct {
	Status         string
	Detail         string
	ContainerCount *int
}

// toMap projects the probe verdict the same way HandleTestIntegration always
// has: status always present, detail/container_count only when set.
func (p probeResult) toMap() map[string]any {
	m := map[string]any{"status": p.Status}
	if p.Detail != "" {
		m["detail"] = p.Detail
	}
	if p.ContainerCount != nil {
		m["container_count"] = *p.ContainerCount
	}
	return m
}

// probeError is the verdict for a failed live probe. A refused address gets the
// fixed message only: the wrapped error can name what it resolved to.
func probeError(err error) probeResult {
	if errors.Is(err, outbound.ErrRefused) {
		err = outbound.ErrRefused
	}
	return probeResult{Status: "error", Detail: err.Error()}
}

func containerCount(n int) *int { return &n }

// probeAdapterCredentials runs the one live probe appropriate to adapterType
// against creds — extracted from HandleTestIntegration (unchanged behavior)
// so the per-spine /validate endpoint (ADR-0180 S2) can run the same probe
// once per enabled spine instead of once per legacy adapter_type row.
func (d *Deps) probeAdapterCredentials(ctx context.Context, collectiveID, integrationID, partnerID, adapterType string, creds map[string]string) probeResult {
	// An LLM BYOK key validates with a cheap no-spend auth probe (models-list),
	// not ListContainers — there are no containers to enumerate. The key is
	// decrypted here and never leaves the gateway (ADR-0119 BYOK invariant).
	if isLLMVendor(adapterType) {
		if err := d.LLM.ValidateKey(ctx, adapterType, creds["api_key"]); err != nil {
			return probeResult{Status: "error", Detail: "The " + adapterType + " key was rejected: " + err.Error()}
		}
		return probeResult{Status: "ok", Detail: "Key accepted by " + adapterType + "."}
	}
	// Email uses a dedicated connect+auth probe — ListContainers is a no-op
	// for email (no container concept) and would always return "ok" without
	// ever touching the server (ADR-0102 §5).
	if adapterType == "email" {
		cfg := emailadapter.ConfigFromCreds(creds)
		if cfg.SMTPHost == "" {
			return probeResult{Status: "ok", Detail: "Email integration stored — configure smtp_host to enable connect probe."}
		}
		cfg.Dial = outbound.DialContext
		if err := emailadapter.ProbeConnect(cfg); err != nil {
			return probeError(err)
		}
		detail := "SMTP connect and AUTH succeeded."
		// Say so here, where an admin looks: notifications still send, but a
		// reply to one cannot find its way back.
		if cfg.PollsInbound() {
			if _, err := emailadapter.ReplyAddress(cfg.FromAddress, strings.Repeat("0", auth.ReplyTagLen)); err != nil {
				detail += " Replies by email will not arrive: " + err.Error() + "."
			}
		}
		return probeResult{Status: "ok", Detail: detail}
	}

	// A calendar adapter's test probe is a live fetch-and-count, not
	// ListContainers (there is no container concept — a feed URL or CalDAV
	// collection names exactly one calendar): "we can see N events over the
	// next 60 days" (epic #494 item 3), counts only, no persist, no event
	// detail ever leaves the gateway.
	if isScheduleCalendarAdapter(adapterType) {
		row := schedule.CalendarIntegrationRow{ID: integrationID, Kind: adapterType, PartnerID: partnerID, Creds: creds}
		adapter, buildErr := schedule.BuildCalendarAdapter(row)
		if buildErr != nil {
			return probeResult{Status: "error", Detail: buildErr.Error()}
		}
		busy, fetchErr := adapter.FetchBusyIntervals(ctx)
		if errors.Is(fetchErr, outbound.ErrRefused) {
			return probeResult{Status: "error", Detail: outbound.ErrRefused.Error()}
		}
		if fetchErr != nil {
			return probeResult{Status: "error", Detail: fetchErr.Error()}
		}
		return probeResult{Status: "ok", Detail: fmt.Sprintf("We can see %d event(s) over the next 60 days.", len(busy))}
	}

	// A discussions instance lists categories PER REPOSITORY, so its own
	// container probe is a no-op that would "pass" without ever touching the
	// token. Probe the credential the way Issues does instead — one REST repo
	// listing under the same token.
	probeAdapter := adapterType
	if probeAdapter == "github-discussions" {
		probeAdapter = "github-issues"
	}
	resp, err := containers.ListContainersForAdapter(ctx, probeAdapter, creds, contract.ListContainersRequest{
		CollectiveID: collectiveID,
		PageSize:     1,
	})
	if err != nil {
		// A credential failure is an expected outcome of a "test" — report it
		// as a readable 200 verdict, not a 500.
		return probeError(err)
	}
	if adapterType == "github-discussions" {
		return probeResult{Status: "ok", Detail: "Token accepted. Discussion categories are picked per repository when you bind a forum (type owner/repo in the binding picker)."}
	}
	return probeResult{Status: "ok", ContainerCount: containerCount(len(resp.Containers))}
}

// ---- POST /v1/integrations/{id}/validate -----------------------------------------

// spineValidationResult is one spine's probe verdict within a /validate response.
type spineValidationResult struct {
	Spine          string `json:"spine"`
	Status         string `json:"status"`
	Detail         string `json:"detail,omitempty"`
	ContainerCount *int   `json:"container_count,omitempty"`
}

// HandleValidateIntegration probes a credential once PER ENABLED SPINE (ADR-0180
// S2) rather than once for its legacy adapter_type — a GitHub credential
// enabled for Discuss+Tasks gets two independent verdicts, one per spine,
// using the adapter probe each spine actually dispatches through. ?spine=
// narrows to one spine; omitted, every enabled spine is probed. A spine
// outside the row's enabled set is a 400 (not silently probed) — /validate
// reports on capability that's actually configured, never a hypothetical one.
//
//	@Summary      Validate integration credentials per spine
//	@Description  Runs the live probe for each of the instance's enabled spines (or one, via ?spine=) and returns a verdict per spine. Always returns 200 — check each result's status field.
//	@Tags         integrations
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id     path      string  true   "Integration UUID"
//	@Param        spine  query     string  false  "Narrow to one spine: discuss, tasks, store, or schedule"
//	@Success      200    {object}  map[string]interface{}
//	@Failure      400    {object}  map[string]string
//	@Failure      404    {object}  map[string]string
//	@Router       /v1/integrations/{id}/validate [post]
func (d *Deps) HandleValidateIntegration(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	head, ok := d.integrationRowGuard(w, r, collectiveID, callerID, id)
	if !ok {
		return
	}

	targets := head.EnabledSpines
	if requested := r.URL.Query().Get("spine"); requested != "" {
		if !allSpines[requested] {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "unknown spine"})
			return
		}
		enabled := false
		for _, sp := range head.EnabledSpines {
			if sp == requested {
				enabled = true
				break
			}
		}
		if !enabled {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "spine not enabled for this credential"})
			return
		}
		targets = []string{requested}
	}
	if len(targets) == 0 {
		httpx.RespondJSON(w, http.StatusOK, map[string]any{"results": []spineValidationResult{}})
		return
	}

	creds, err := d.Store.GetPartnerIntegrationCreds(r.Context(), id)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "credential load failed"})
		return
	}

	results := make([]spineValidationResult, 0, len(targets))
	for _, spine := range targets {
		adapterType, ok := AdapterTypeForSpine(head.Kind, spine)
		if !ok {
			results = append(results, spineValidationResult{Spine: spine, Status: "error", Detail: "no probe available for this spine"})
			continue
		}
		pr := d.probeAdapterCredentials(r.Context(), collectiveID, id, head.PartnerID, adapterType, creds)
		results = append(results, spineValidationResult{Spine: spine, Status: pr.Status, Detail: pr.Detail, ContainerCount: pr.ContainerCount})
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"results": results})
}
