// Collective admin console — Phase 3 #10 (ADR-0042).
//
//	GET /admin — a consolidated, collective-level admin home, gated by
//	             collective.admin. Distinct from per-workspace Settings
//	             (partner-scoped) and from #5's analytics.
//
// Read-mostly for this first slice. It aggregates over upstream services and
// links out to the existing surfaces rather than rebuilding them:
//   - Members  — every Partner in the collective + collective-scoped roles,
//     from the registry's collective.admin-gated /v1/admin/members.
//   - Agents   — every agent + owner, from the registry's /v1/agents.
//
// Cost (the collective total, the per-Partner breakdown, the policy editor, and
// the detailed usage explorer) moved off this console onto the dedicated,
// role-aware /costs page — the admin page only links there now.
//
// The gate mirrors the /costs admin sections: web holds no RBAC logic, it reflects the
// registry's 200/403 on a collective.admin-gated endpoint (ADR-0037). The
// members fetch is that gate — a 403 is the clean "not an admin" signal.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

type AdminPage struct {
	basePage
	Forbidden bool             // true → caller lacks collective.admin (registry 403)
	Members   []map[string]any // partners + their collective-scoped roles
	Agents    []map[string]any // every agent in the collective + owner
	// Member/Agent totals sourced from the list APIs' X-Total-Count header
	// (ADR-0139 §8) — the page-independent count for the tab badges. Each falls
	// back to len(...) when the endpoint emits no count (header absent).
	MemberCount int
	AgentCount  int
	// MemberPager — a numbered pager for the Members tab (CONTRIBUTING.md's
	// bounded/offset-list web pattern, pager.go): /v1/admin/members is
	// offset-based and emits X-Total-Count, so "page N of M" is cheap and real
	// (unlike a keyset firehose, where "Load more" is the right shape instead).
	MemberPager Pager
	// ADR-0094 — the Agents tab splits by owner_scope. CollectiveAgents are the
	// platform fixtures owned by the tenant (managed here); UserAgents preserve
	// the existing partner-owned oversight view exactly.
	CollectiveAgents []map[string]any
	UserAgents       []map[string]any
	Channels         []map[string]any // every notification channel + delivery health
	Audit            []map[string]any // collective-wide ACL audit trail
	// HeldHandles are the handles deactivated members still hold, which an admin
	// can release; ReleasedHandles are the past releases. HandlesError says the
	// list could not be read, so an empty one is never mistaken for none held.
	HeldHandles     []map[string]any
	ReleasedHandles []map[string]any
	HandlesError    bool
	Integrations    []map[string]any // configured external adapters (tokens redacted)
	// KindOptions is the credential-kind catalog (/v1/integration-kinds) —
	// backs the Spines group's Credentials tab add-form (ADR-0180 S3).
	KindOptions []map[string]any
	// DiscussCredentials/TasksCredentials/ScheduleCredentials are Integrations
	// filtered to rows with that spine enabled (filterBySpine) — the
	// Discuss/Tasks/Schedule tabs' read-only view (ADR-0180 S4).
	DiscussCredentials  []map[string]any
	TasksCredentials    []map[string]any
	ScheduleCredentials []map[string]any
	Analytics           []AgentAnalytics // per-agent interaction analytics (meter, best-effort)
	AnalyticsTotals     AnalyticsTotals  // collective-wide rollup over Analytics
	WebhookBase         string           // gateway public base URL for inbound webhook URLs
	CollectiveSlug      string           // the ?collective_id=<slug> for inbound webhook URLs
	ManifestGwURL       string           // gateway base for the Slack manifest request_url (shared add form)
	HasPublicGwURL      bool             // whether ManifestGwURL is internet-reachable
	// Cost-distribution policy editor (moved here from /costs — editing how cost
	// is shared is a governance action, ADR-0073). /costs shows these values
	// read-only; this console is where an admin changes them.
	Policy          BillingPolicy    // current policy (method / unit cost / currency)
	CanEditPolicy   bool             // registry billing:configure → editable form vs read-only note
	PolicyUpdatedBy string           // resolved NAME of who last changed it (never a UUID)
	PolicyNote      string           // soft error if the policy read failed
	EvalPayer       string           // who pays for eval runs (ADR-0156 §4); "" when unread
	Error           string           // hard failure — hides the console body
	Flash           string           // success banner after a grant/revoke (PRG)
	FlashErr        string           // soft failure (e.g. self-revoke) — shown above the console
	InviteJoinURL   string           // set after a successful invite — the magic link to share, shown once
	PartnerInvites  []map[string]any // collective Partner invites (ADR-0120), filtered to InviteFilter — email + status + revoke
	InviteFilter    string           // active status filter ("pending" default, or "all"/accepted/revoked/expired)
	InviteCounts    map[string]int   // per-status counts over the unfiltered list (+ "all") for the filter tabs
	// PartnerInviteTTLDays is the collective's configurable partner-invite
	// expiry, shown/edited in days (the registry stores it in hours).
	PartnerInviteTTLDays int
	// LLM model catalogue + the collective default (ADR-0119). The Models tab
	// sets the collective default by picking from the enabled catalogue
	// (display_name); the global enabled set stays platform-managed.
	Models        []map[string]any
	DefaultVendor string
	DefaultModel  string
	// PlatformDefaultVendor/PlatformDefaultModel are the ADR-0151 platform-wide
	// default — the tier below the collective default, editable only by a
	// platform model admin (see IsPlatformModelAdmin below).
	PlatformDefaultVendor string
	PlatformDefaultModel  string
	// ActiveModels/RetiredModels split the full catalogue for the rate-card
	// table + collapsed "Retired models" section (ADR-0149). Admin-only —
	// this page can also retire/un-retire/set-replacement.
	ActiveModels  []map[string]any
	RetiredModels []map[string]any
	// IsPlatformModelAdmin/PlatformModelAdmins back the ADR-0150 gate: only a
	// platform model admin (not just a collective admin) can retire/replace a
	// model or manage this list — everyone else sees the catalogue read-only.
	IsPlatformModelAdmin bool
	PlatformModelAdmins  []map[string]any
	// LivePollSeconds is the collective's live-update poll cadence (ADR-0141); the
	// console exposes it as an editable knob (2–60s).
	LivePollSeconds int
	// Sovereign-only switch (ADR-0138): whether this collective permits Native
	// skill runtime mode. The toggle manages the skill:set-native grant (RBAC).
	SkillsNativeAllow bool
}

var adminFlashName = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)

// adminFlash maps the ?ok / ?err codes set by the grant/revoke PRG redirects to
// a human banner. Kept tiny — the registry is the authority, web just narrates.
func adminFlash(q url.Values) (flash, errMsg string) {
	// adapter and u are identifiers; anything else is not shown.
	for _, key := range []string{"adapter", "u"} {
		if v := q.Get(key); v != "" && !adminFlashName.MatchString(v) {
			return "", ""
		}
	}
	switch {
	case q.Get("ok") == "granted":
		return "Collective Admin granted.", ""
	case q.Get("ok") == "revoked":
		return "Collective Admin revoked.", ""
	case q.Get("ok") == "integration_saved":
		return "Integration configured: " + q.Get("adapter") + ".", ""
	case q.Get("ok") == "integration_removed":
		return "Integration removed: " + q.Get("adapter") + ".", ""
	case q.Get("ok") == "policy_saved":
		return "Cost-distribution policy updated.", ""
	case q.Get("ok") == "eval_payer_saved":
		return "Who pays for eval runs was updated.", ""
	case q.Get("ok") == "skills_mode_saved":
		return "Skill runtime-mode policy updated.", ""
	case q.Get("ok") == "templates_seeded":
		return "Templates seeded to " + q.Get("u") + ".", ""
	case q.Get("ok") == "templates_skipped":
		return "Nothing to seed — " + q.Get("u") + " already holds every template.", ""
	case q.Get("ok") == "invite_revoked":
		return "Partner invitation revoked.", ""
	case q.Get("ok") == "llm_default_saved":
		return "Collective default model updated.", ""
	case q.Get("ok") == "platform_default_saved":
		return "Platform-wide default model updated.", ""
	case q.Get("ok") == "llm_model_retire":
		return "Model retired — it no longer appears in any picker.", ""
	case q.Get("ok") == "llm_model_unretire":
		return "Model un-retired — it's selectable again.", ""
	case q.Get("ok") == "llm_model_set_replacement":
		return "Replacement model saved.", ""
	case q.Get("ok") == "platform_admin_granted":
		return "Platform model admin granted.", ""
	case q.Get("ok") == "platform_admin_revoked":
		return "Platform model admin revoked.", ""
	case q.Get("ok") == "llm_model_created":
		return "Model added to the catalogue.", ""
	case q.Get("ok") == "member_deactivated":
		return "Member deactivated — their login has been disabled.", ""
	case q.Get("ok") == "member_reactivated":
		return "Member reactivated — their login has been re-enabled.", ""
	case q.Get("ok") == "member_removed":
		return "Member permanently removed.", ""
	case q.Get("ok") == "handle_released":
		return "Handle released. Another member can now prove it.", ""
	case q.Get("ok") == "live_updates_saved":
		return "Live-update cadence updated.", ""
	case q.Get("ok") == "invite_ttl_saved":
		return "Partner-invite expiry updated.", ""
	case q.Get("ok") == "credential_saved":
		return "Credential saved.", ""
	case q.Get("ok") == "credential_updated":
		return "Credential updated.", ""
	case q.Get("ok") == "credential_removed":
		return "Credential removed.", ""
	case q.Get("ok") == "credential_sender_set":
		return "Notification sender updated.", ""
	}
	switch q.Get("err") {
	case "self":
		return "", "You can't revoke your own Collective Admin role — ask another admin."
	case "forbidden":
		return "", "That change was refused — it needs the Collective Admin role."
	case "failed":
		return "", "The role change failed. Try again."
	case "unreachable":
		return "", "Registry unreachable — the role change didn't go through."
	case "integration_forbidden":
		return "", "Integration management requires Collective Admin."
	case "integration_failed":
		return "", "Integration save failed — check your credentials and try again."
	case "integration_unreachable":
		return "", "Gateway unreachable — the integration wasn't saved."
	case "policy_forbidden":
		return "", "Updating the cost policy needs the billing:configure permission — ask another admin."
	case "policy_unreachable":
		return "", "Registry unreachable — the cost policy wasn't saved."
	case "policy_failed":
		return "", "The cost policy update was rejected — check the values and try again."
	case "eval_payer_forbidden":
		return "", "Changing who pays for eval runs needs the billing:configure permission — ask another admin."
	case "eval_payer_unreachable":
		return "", "Gateway unreachable — who pays for eval runs wasn't saved."
	case "eval_payer_failed":
		return "", "The change to who pays for eval runs was refused."
	case "credential_forbidden":
		return "", "Credential management requires Collective Admin."
	case "credential_failed":
		return "", "Credential save failed — check the fields and try again."
	case "credential_unreachable":
		return "", "Gateway unreachable — the credential wasn't saved."
	case "seed_forbidden":
		return "", "Seeding templates needs the Collective Admin role."
	case "seed_noworkspace":
		return "", "That member has no workspace to seed into — associates get one at nomination."
	case "seed_unreachable":
		return "", "Registry unreachable — the templates weren't seeded."
	case "seed_failed":
		return "", "The template seed failed. Try again."
	case "llm_default_forbidden":
		return "", "Setting the collective default model needs the integration:manage permission."
	case "llm_default_failed":
		return "", "The model wasn't saved — it must be one of the enabled catalogue models."
	case "llm_default_unreachable":
		return "", "Gateway unreachable — the collective default model wasn't saved."
	case "platform_default_forbidden":
		return "", "Setting the platform-wide default model needs the platform model-admin role."
	case "platform_default_failed":
		return "", "The model wasn't saved — it must be one of the enabled catalogue models."
	case "platform_default_unreachable":
		return "", "Gateway unreachable — the platform-wide default model wasn't saved."
	case "llm_model_forbidden":
		return "", "Retiring or changing a model needs the integration:manage permission."
	case "llm_model_failed":
		return "", "That change was refused — the replacement may be invalid or itself retired."
	case "llm_model_unreachable":
		return "", "Gateway unreachable — the model wasn't changed."
	case "llm_model_bad_intent":
		return "", "That model action wasn't recognised."
	case "platform_admin_forbidden":
		return "", "Managing platform model admins needs the platform model-admin role itself."
	case "platform_admin_unknown":
		return "", "No partner with that username in that collective."
	case "platform_admin_failed":
		return "", "That platform model admin change was refused."
	case "platform_admin_unreachable":
		return "", "Gateway unreachable — the platform model admin change wasn't saved."
	case "platform_admin_last":
		return "", "Can't revoke the last platform model admin — grant someone else first."
	case "llm_model_create_forbidden":
		return "", "Adding a model needs the platform model-admin role."
	case "llm_model_create_exists":
		return "", "That vendor/model already exists in the catalogue."
	case "llm_model_create_failed":
		return "", "That model was refused — check the values and try again."
	case "llm_model_create_unreachable":
		return "", "Gateway unreachable — the model wasn't added."
	case "invite_forbidden":
		return "", "Revoking an invitation needs the Collective Admin role."
	case "invite_unreachable":
		return "", "Registry unreachable — the invitation wasn't revoked."
	case "invite_failed":
		return "", "That invitation couldn't be revoked — it may already be used or revoked."
	case "handle_holder_active":
		return "", "That member is active again — they remove the link themselves."
	case "handle_not_held":
		return "", "That handle is no longer held by a deactivated member."
	case "handle_release_failed":
		return "", "The handle wasn't released — try again."
	case "handle_unreachable":
		return "", "Registry unreachable — the handle wasn't released."
	case "member_unreachable":
		return "", "Gateway unreachable — the member change didn't go through."
	case "member_already_deactivated":
		return "", "That member is already deactivated."
	case "member_deactivate_failed":
		return "", "Deactivation failed — try again."
	case "member_deactivate_login_disabled":
		return "", "Not deactivated: the change failed and their login is still disabled — deactivate again."
	case "member_deactivate_unconfirmed":
		return "", "Couldn't confirm the deactivation. Their login is disabled. If they still show as active, deactivate them again."
	case "member_reactivate_failed":
		return "", "Reactivation failed — try again."
	case "member_last_platform_admin":
		return "", "That member is the only active platform model admin — grant someone else first."
	case "member_login_still_disabled":
		return "", "Not deactivated: this is the only active platform model admin. Their login is still disabled — deactivate again to restore it."
	case "member_has_history":
		return "", "This member has activity history and can't be permanently removed — deactivate them instead."
	case "member_remove_failed":
		return "", "Permanent removal failed — try again."
	case "live_updates_range":
		return "", "The live-update interval must be between 2 and 60 seconds."
	case "live_updates_forbidden":
		return "", "Changing the live-update cadence needs the Collective Admin role."
	case "live_updates_unreachable":
		return "", "Registry unreachable — the live-update cadence wasn't saved."
	case "live_updates_failed":
		return "", "The live-update cadence update was rejected — check the value and try again."
	case "invite_ttl_range":
		return "", "The invite expiry must be between 1 and 365 days."
	case "invite_ttl_forbidden":
		return "", "Changing the invite expiry needs the Collective Admin role."
	case "invite_ttl_unreachable":
		return "", "Registry unreachable — the invite expiry wasn't saved."
	case "invite_ttl_failed":
		return "", "The invite expiry update was rejected — check the value and try again."
	}
	return "", ""
}

// countOr returns the X-Total-Count value when the endpoint emitted one, else
// the fallback (the rows actually loaded). svcclient.TotalCount yields -1 for an
// absent/unparseable header — "unknown" — which must never surface as a count.
func countOr(total, fallback int) int {
	if total < 0 {
		return fallback
	}
	return total
}

// adminMembersCursor forwards the web request's own offset/limit (set by a
// pager click, see buildPager in pager.go) straight through to the registry —
// same param names both sides, no translation needed.
func adminMembersCursor(r *http.Request) string {
	q := url.Values{}
	if v := r.URL.Query().Get("offset"); v != "" {
		q.Set("offset", v)
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		q.Set("limit", v)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// splitAgentsByScope partitions the /v1/agents listing into collective-owned
// and partner-owned sets by their owner_scope (ADR-0094). Pure — unit-tested.
// An absent/unknown scope is treated as a user (partner) agent, the safe default
// for the oversight view.
func splitAgentsByScope(agents []map[string]any) (collective, user []map[string]any) {
	for _, a := range agents {
		if scope, _ := a["owner_scope"].(string); scope == "collective" {
			collective = append(collective, a)
		} else {
			user = append(user, a)
		}
	}
	return collective, user
}

func (s *server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	flash, flashErr := adminFlash(r.URL.Query())
	// A reason known only at run time travels in the message cookie, not the address.
	if r.URL.Query().Get("err") == detailCode {
		flashErr = s.pageMessage(w, r, "err")
	}
	s.renderAdmin(w, r, sess, AdminPage{
		basePage: basePage{Title: "Collective admin", Me: sess, Section: "admin"},
		Flash:    flash,
		FlashErr: flashErr,
	})
}

// renderAdmin applies the collective.admin gate (the members fetch) and, when
// the caller is an admin, loads the console body and renders it. The flash /
// invite fields on the passed-in page are preserved so the mutating handlers
// can narrate their result on the same page (no token-losing redirect).
func (s *server) renderAdmin(w http.ResponseWriter, r *http.Request, sess *session, page AdminPage) {
	// Members doubles as the gate: /v1/admin/members is collective.admin-gated
	// (collective:admin at collective scope, ADR-0088). 403 → not an admin;
	// render a clean 403, not the console.
	firstResp, err := s.registry.CallResp(r.Context(), http.MethodGet, "/v1/admin/members"+adminMembersCursor(r), nil, registryIdentity(sess))
	switch {
	case err != nil:
		page.Error = "registry unreachable: " + err.Error()
		s.render(w, "admin.html", page)
		return
	case firstResp.Status == http.StatusForbidden:
		page.Forbidden = true
		s.renderStatus(w, "admin.html", http.StatusForbidden, page)
		return
	case firstResp.Status == http.StatusUnauthorized:
		s.on401FromUpstream(w, r)
		return
	case firstResp.Status != http.StatusOK:
		page.Error = fmt.Sprintf("members fetch failed (%d)", firstResp.Status)
		s.render(w, "admin.html", page)
		return
	}
	var firstPage []map[string]any
	_ = json.Unmarshal(firstResp.Body, &firstPage)
	page.Members = firstPage
	// The full member count rides X-Total-Count on the first page (ADR-0139 §8);
	// fall back to what we loaded if the registry emits no count.
	page.MemberCount = countOr(svcclient.TotalCount(firstResp.Header), len(page.Members))
	page.MemberPager = buildPager(r, "/admin", nil, "", page.MemberCount, s.effectivePageSize(r.Context(), sess))

	// Partner invites (ADR-0120) — shown on the Members tab so an admin can see who
	// was invited (by email), what state each is in, and revoke a pending link. The
	// list spans every status, so we count per status for the filter tabs and show
	// one status at a time, defaulting to 'pending' (the actionable set). Soft: a
	// failure just hides the list.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/admin/invitations"); err == nil {
		all := listFromMap(resp, "invitations")
		page.InviteCounts = map[string]int{"all": len(all)}
		for _, inv := range all {
			st, _ := inv["status"].(string)
			page.InviteCounts[st]++
		}
		page.InviteFilter = r.URL.Query().Get("invite_status")
		if page.InviteFilter == "" {
			page.InviteFilter = "pending"
		}
		if page.InviteFilter == "all" {
			page.PartnerInvites = all
		} else {
			for _, inv := range all {
				if st, _ := inv["status"].(string); st == page.InviteFilter {
					page.PartnerInvites = append(page.PartnerInvites, inv)
				}
			}
		}
	}

	// Partner-invite expiry knob (was a hardcoded 7-day TTL), shown in days.
	// Best-effort: default 7 on any failure.
	page.PartnerInviteTTLDays = 7
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/admin/collective/invite-ttl"); err == nil {
		if v, ok := resp["partner_invite_ttl_hours"].(float64); ok && v >= 1 {
			page.PartnerInviteTTLDays = int(v) / 24
			if page.PartnerInviteTTLDays < 1 {
				page.PartnerInviteTTLDays = 1
			}
		}
	}

	// Agents oversight — the collective-wide agent listing (every agent + owner).
	// Split by owner_scope (ADR-0094): collective-owned fixtures vs partner-owned.
	if rows, total, err := s.registryListAllWithTotal(r.Context(), sess, "/v1/agents"); err == nil {
		page.Agents = rows
		page.CollectiveAgents, page.UserAgents = splitAgentsByScope(page.Agents)
		page.AgentCount = countOr(total, len(page.Agents))
	}

	// Channels oversight + audit — both collective.admin-gated reads. We know
	// the caller is an admin (members succeeded), so a non-200 here is a soft
	// failure: hide the section, keep the rest of the console.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/admin/channels"); err == nil {
		page.Channels = listFromMap(resp, "routes")
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/admin/audit"); err == nil {
		page.Audit = listFromMap(resp, "changes")
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/admin/external-identities"); err == nil {
		page.HeldHandles = listFromMap(resp, "held")
		page.ReleasedHandles = listFromMap(resp, "released")
	} else {
		page.HandlesError = true
	}

	// Collective-owned integration instances (ADR-0097 unified resource; rows
	// carry owner_scope — this console shows the collective-owned ones; tokens
	// never included).
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/integrations"); err == nil {
		page.Integrations = filterByOwnerScope(listFromMap(resp, "integrations"), "collective")
		sortIntegrationsForDisplay(page.Integrations)
		// Discuss/Tasks/Schedule tabs' read-only "which of your credentials can
		// back this" view (ADR-0180 S4) — same rows, filtered by spine.
		page.DiscussCredentials = filterBySpine(page.Integrations, "discuss")
		page.TasksCredentials = filterBySpine(page.Integrations, "tasks")
		page.ScheduleCredentials = filterBySpine(page.Integrations, "schedule")
	}
	// Credential-kind catalog (ADR-0180 S3) — backs the Spines group's
	// Credentials add-form (Type select + spine-ceiling checkboxes).
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/integration-kinds"); err == nil {
		page.KindOptions = listFromMap(resp, "kinds")
	}

	// Collective analytics — per-agent interaction volume/status/engagement/
	// escalation (meter /v1/analytics/agents, ADR-0040). Best-effort: a failure
	// just leaves the Analytics tab empty rather than failing the whole console.
	if rows, err := s.fetchAgentAnalytics(r.Context(), sess); err == nil {
		page.Analytics = rows
		page.AnalyticsTotals = summarizeAnalytics(rows)
	}
	// Inbound webhook URLs are built from the gateway's public base + the
	// collective slug (collective_id claim is a slug in Phase 1). The template
	// renders the per-adapter URL an admin pastes into Slack / GitHub. The base
	// is host-swapped to the caller's collective so a c1 admin sees their own
	// host, not the c0 host baked into GATEWAY_PUBLIC_URL (cosmetic — events
	// route by ?collective_id, not host).
	page.WebhookBase = s.gatewayBaseFor(r)
	page.CollectiveSlug = sess.CollectiveID
	// Slack app-manifest request_url: same per-collective host-swap as the
	// webhook URL when a public gateway URL exists; falls back to the internal
	// gateway URL (then the default) in dev so the manifest stays complete.
	if gw := s.gatewayBaseFor(r); gw != "" {
		page.ManifestGwURL = gw
		page.HasPublicGwURL = true
	} else if gw := strings.TrimRight(s.gatewayURL, "/"); gw != "" {
		page.ManifestGwURL = gw
	} else {
		page.ManifestGwURL = defaultGateway
	}

	// Cost-distribution policy editor (moved from /costs — ADR-0073). Best-effort:
	// a 403 leaves the editor read-only; "last changed by" is resolved to a NAME,
	// never a raw partner UUID.
	policy, canEdit, perr := s.loadBillingPolicy(r, sess)
	page.Policy, page.CanEditPolicy, page.PolicyNote = policy, canEdit, perr
	if policy.UpdatedBy != "" {
		page.PolicyUpdatedBy = s.newResolver(r.Context(), sess).person(policy.UpdatedBy, "")
	}

	page.EvalPayer = s.evalPayerSetting(r, sess)

	// LLM catalogue + the collective default (ADR-0119). Best-effort: a gateway
	// hiccup leaves the Models tab offering only "platform default".
	page.Models = s.fetchLLMModels(r.Context(), sess)
	page.DefaultVendor, page.DefaultModel = s.collectiveLLMDefault(r.Context(), sess)
	page.PlatformDefaultVendor, page.PlatformDefaultModel = s.platformLLMDefault(r.Context(), sess)
	// Full catalogue (incl. retired) for the rate-card table + collapsed
	// "Retired models" section (ADR-0149).
	page.ActiveModels, page.RetiredModels = splitModelsByRetired(s.fetchLLMModelsAll(r.Context(), sess))
	// Platform model-admin gate (ADR-0150) — retire/replace/manage-admins are
	// only offered to a platform model admin, not every collective admin.
	page.PlatformModelAdmins, page.IsPlatformModelAdmin = s.fetchPlatformModelAdmins(r.Context(), sess)

	// Live-update poll cadence (ADR-0141). Best-effort: default 5s on any failure.
	page.LivePollSeconds = 5
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/admin/collective/live-updates"); err == nil {
		if v, ok := resp["live_poll_seconds"].(float64); ok && v >= 2 {
			page.LivePollSeconds = int(v)
		}
	}
	// Sovereign-only switch state (ADR-0138). Best-effort.
	page.SkillsNativeAllow = s.collectiveNativeAllowed(r.Context(), sess)

	s.render(w, "admin.html", page)
}

// handleAdminLiveUpdatesSave sets the collective's live-update poll cadence
// (ADR-0141). Forwards to the registry's admin-gated PATCH and holds no RBAC of
// its own — a 403 means the caller isn't a collective admin. PRG back to /admin
// with a flash so a refresh doesn't re-submit.
func (s *server) handleAdminLiveUpdatesSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	secs, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("live_poll_seconds")))
	if secs < 2 || secs > 60 {
		http.Redirect(w, r, "/admin?err=live_updates_range#live-updates", http.StatusSeeOther)
		return
	}
	reqBody, _ := json.Marshal(map[string]int{"live_poll_seconds": secs})
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPatch, "/v1/admin/collective/live-updates", reqBody)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=live_updates_unreachable#live-updates", http.StatusSeeOther)
	case status == http.StatusOK:
		http.Redirect(w, r, "/admin?ok=live_updates_saved#live-updates", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=live_updates_forbidden#live-updates", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?err=live_updates_failed#live-updates", http.StatusSeeOther)
	}
}

// handleAdminInviteTTLSave sets the collective's partner-invite expiry.
// Forwards to the registry's admin-gated PATCH and holds no RBAC of its own —
// a 403 means the caller isn't a collective admin. The form takes days; the
// registry stores hours. PRG back to /admin with a flash.
func (s *server) handleAdminInviteTTLSave(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	days, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("partner_invite_ttl_days")))
	if days < 1 || days > 365 {
		http.Redirect(w, r, "/admin?err=invite_ttl_range#invitations", http.StatusSeeOther)
		return
	}
	reqBody, _ := json.Marshal(map[string]int{"partner_invite_ttl_hours": days * 24})
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPatch, "/v1/admin/collective/invite-ttl", reqBody)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=invite_ttl_unreachable#invitations", http.StatusSeeOther)
	case status == http.StatusOK:
		http.Redirect(w, r, "/admin?ok=invite_ttl_saved#invitations", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=invite_ttl_forbidden#invitations", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?err=invite_ttl_failed#invitations", http.StatusSeeOther)
	}
}

// handleAdminSkillsNativeMode flips the collective's Sovereign-only switch
// (ADR-0138). Forwards to the registry's gated PUT (collective:admin enforced
// there); web holds no RBAC of its own. PRG back to /admin.
func (s *server) handleAdminSkillsNativeMode(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	// The form sends the desired state: "allow" checkbox present → Native allowed.
	body, _ := json.Marshal(map[string]bool{"allowed": r.FormValue("allow_native") == "on"})
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/collectives/skills-native-allowed", body)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=unreachable", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=forbidden", http.StatusSeeOther)
	case status != http.StatusOK:
		http.Redirect(w, r, "/admin?err=failed", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=skills_mode_saved", http.StatusSeeOther)
	}
}

// handleAdminGrant / handleAdminRevoke are the console's first mutating actions
// (ADR-0042 follow-up): grant or revoke collective.admin for the {partner_id} in
// the path. They forward to the registry's gated partner-roles collection
// (POST/DELETE /v1/partners/{id}/roles, ADR-0043/0157) and hold no RBAC of
// their own — a 403 from the registry means the caller isn't a collective
// admin. Post/Redirect/Get back to /admin with a flash code so a refresh
// doesn't re-submit.
func (s *server) handleAdminGrant(w http.ResponseWriter, r *http.Request) {
	s.adminRoleChange(w, r, "granted")
}

func (s *server) handleAdminRevoke(w http.ResponseWriter, r *http.Request) {
	s.adminRoleChange(w, r, "revoked")
}

func (s *server) adminRoleChange(w http.ResponseWriter, r *http.Request, okCode string) {
	sess := sessionFrom(r.Context())
	partnerID := r.PathValue("partner_id")

	// Self-lockout guard: never let an admin revoke their own admin role from
	// the UI (the last admin could strand the collective). The registry would
	// allow it; the console refuses.
	if okCode == "revoked" && partnerID == sess.PartnerID {
		http.Redirect(w, r, "/admin?err=self", http.StatusSeeOther)
		return
	}

	// Collective scope derives its scope_id from the token (ADR-0043), so web
	// never needs the collective UUID.
	var status int
	var err error
	if okCode == "granted" {
		body, _ := json.Marshal(map[string]string{
			"role_slug":  "collective.admin",
			"scope_type": "collective",
		})
		_, status, err = s.registryCall(r.Context(), sess, http.MethodPost,
			"/v1/partners/"+url.PathEscape(partnerID)+"/roles", body)
	} else {
		_, status, err = s.registryCall(r.Context(), sess, http.MethodDelete,
			"/v1/partners/"+url.PathEscape(partnerID)+"/roles/collective.admin?scope_type=collective", nil)
	}
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=unreachable", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=forbidden", http.StatusSeeOther)
	case status != http.StatusOK:
		http.Redirect(w, r, "/admin?err=failed", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok="+url.QueryEscape(okCode), http.StatusSeeOther)
	}
}

// handleAdminSeedTemplates runs the ADR-0095 "seed templates to this partner"
// escape hatch: the same copy partner-creation performs, for a chosen member,
// on demand. Web holds no authz — the registry enforces agent:manage_collective;
// a 403 maps to the seed_forbidden flash. PRG back to the Agents tab.
func (s *server) handleAdminSeedTemplates(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	username := strings.TrimSpace(r.FormValue("username"))
	if username == "" {
		http.Redirect(w, r, "/admin?err=seed_failed#agents", http.StatusSeeOther)
		return
	}
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/partners/"+url.PathEscape(username)+"/seed-templates", nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=seed_unreachable#agents", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=seed_forbidden#agents", http.StatusSeeOther)
	case status == http.StatusConflict:
		http.Redirect(w, r, "/admin?err=seed_noworkspace#agents", http.StatusSeeOther)
	case status != http.StatusOK:
		http.Redirect(w, r, "/admin?err=seed_failed#agents", http.StatusSeeOther)
	default:
		var out struct {
			Seeded []string `json:"seeded"`
		}
		_ = json.Unmarshal(resp, &out)
		ok := "templates_seeded"
		if len(out.Seeded) == 0 {
			ok = "templates_skipped"
		}
		http.Redirect(w, r, "/admin?ok="+ok+"&u="+url.QueryEscape(username)+"#agents", http.StatusSeeOther)
	}
}

// handleAdminInvite invites a full Partner directly into the collective — the
// collective on-ramp (ADR-0120). It posts to the collective-scoped invitation
// endpoint (collective:admin-gated, card-less, no introducer edge); acceptance
// provisions the new Partner's own workspace. The magic link is surfaced on the
// page — shown once, exactly like the personal Invitations flow. Unlike the
// grant/revoke PRG, it renders directly so the one-time token isn't lost.
// handleAdminInviteNew renders the dedicated invite-a-Partner page
// (GET /admin/invite). The form posts to POST /admin/invite.
func (s *server) handleAdminInviteNew(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.render(w, "admin_invite.html", AdminPage{basePage: basePage{Title: "Invite a Partner", Me: sess, Section: "admin"}})
}

func (s *server) handleAdminInvite(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := AdminPage{basePage: basePage{Title: "Invite a Partner", Me: sess, Section: "admin"}}

	_ = r.ParseForm()
	email := strings.TrimSpace(r.FormValue("email"))
	if email == "" {
		page.FlashErr = "Enter the invitee's email — their account is keyed to it."
		s.render(w, "admin_invite.html", page)
		return
	}

	// ADR-0120: the collective on-ramp — the admin supplies the email; the invitee
	// sets their own username + password at activation (which creates their login).
	body, _ := json.Marshal(map[string]string{"email": email})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost, "/v1/admin/invitations", body)
	switch {
	case err != nil:
		page.FlashErr = "Registry unreachable — the invitation wasn't created."
	case status == http.StatusForbidden:
		page.FlashErr = "You need Collective Admin to invite a Partner."
	case status != http.StatusOK:
		page.FlashErr = aclErrorReason(resp, "Couldn't create the invitation.")
	default:
		var out struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(resp, &out)
		page.Flash = "Partner invitation created — share the link below. They set their own username and password when they accept."
		if out.Token != "" {
			page.InviteJoinURL = s.publicBaseFor(r) + "/public?invite=" + url.QueryEscape(out.Token)
		}
	}
	s.render(w, "admin_invite.html", page)
}

// handleAdminInviteRevoke revokes a pending Partner invite from the console
// (ADR-0120). PRG back to the admin Members tab with a flash, like grant/revoke.
func (s *server) handleAdminInviteRevoke(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/admin/invitations/"+url.PathEscape(id)+"/revoke", nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=invite_unreachable#invitations", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=invite_forbidden#invitations", http.StatusSeeOther)
	case status != http.StatusOK:
		http.Redirect(w, r, "/admin?err=invite_failed#invitations", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=invite_revoked#invitations", http.StatusSeeOther)
	}
}

// handleAdminDeactivateMember / handleAdminReactivateMember / handleAdminPurgeMember
// forward to the gateway's admin member endpoints (ADR-0142). The gateway owns
// the KC side; web holds no RBAC — a 403 from the gateway means not an admin.
// All PRG back to the Members tab with a flash code.
func (s *server) handleAdminDeactivateMember(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	partnerID := r.PathValue("partner_id")
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/admin?err=member_deactivate_failed#members", http.StatusSeeOther)
		return
	}
	reasonCategory := r.FormValue("reason_category")
	if reasonCategory == "" {
		http.Redirect(w, r, "/admin?err=member_deactivate_failed#members", http.StatusSeeOther)
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"reason_category": reasonCategory,
		"reason_note":     r.FormValue("reason_note"),
	})
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/admin/members/"+url.PathEscape(partnerID)+"/deactivate", payload)
	var refusal struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(body, &refusal) // only read for the reason below
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=member_unreachable#members", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=forbidden#members", http.StatusSeeOther)
	case status == http.StatusUnprocessableEntity:
		http.Redirect(w, r, "/admin?err=member_last_platform_admin#members", http.StatusSeeOther)
	case status == http.StatusConflict:
		http.Redirect(w, r, "/admin?err=member_already_deactivated#members", http.StatusSeeOther)
	case refusal.Reason == "login_still_disabled":
		http.Redirect(w, r, "/admin?err=member_login_still_disabled#members", http.StatusSeeOther)
	case refusal.Reason == "deactivate_failed_login_disabled":
		http.Redirect(w, r, "/admin?err=member_deactivate_login_disabled#members", http.StatusSeeOther)
	case refusal.Reason == "deactivate_unconfirmed":
		http.Redirect(w, r, "/admin?err=member_deactivate_unconfirmed#members", http.StatusSeeOther)
	case status != http.StatusOK:
		http.Redirect(w, r, "/admin?err=member_deactivate_failed#members", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=member_deactivated#members", http.StatusSeeOther)
	}
}

func (s *server) handleAdminReactivateMember(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	partnerID := r.PathValue("partner_id")
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/admin/members/"+url.PathEscape(partnerID)+"/reactivate", nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=member_unreachable#members", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=forbidden#members", http.StatusSeeOther)
	case status != http.StatusOK:
		http.Redirect(w, r, "/admin?err=member_reactivate_failed#members", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=member_reactivated#members", http.StatusSeeOther)
	}
}

func (s *server) handleAdminPurgeMember(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	partnerID := r.PathValue("partner_id")
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodDelete,
		"/v1/admin/members/"+url.PathEscape(partnerID), nil)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=member_unreachable#members", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=forbidden#members", http.StatusSeeOther)
	case status == http.StatusUnprocessableEntity:
		http.Redirect(w, r, "/admin?err=member_last_platform_admin#members", http.StatusSeeOther)
	case status == http.StatusConflict:
		http.Redirect(w, r, "/admin?err=member_has_history#members", http.StatusSeeOther)
	case status != http.StatusOK:
		http.Redirect(w, r, "/admin?err=member_remove_failed#members", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?ok=member_removed#members", http.StatusSeeOther)
	}
}

// handleAdminReleaseHandle releases a handle a deactivated member holds. The
// registry gates it and records who released it; web only narrates the answer.
func (s *server) handleAdminReleaseHandle(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/admin/external-identities/"+url.PathEscape(r.PathValue("id"))+"/release", nil)
	code := "err=handle_release_failed"
	switch {
	case err != nil:
		code = "err=handle_unreachable"
	case status == http.StatusOK:
		code = "ok=handle_released"
	case status == http.StatusForbidden:
		code = "err=forbidden"
	case status == http.StatusNotFound:
		code = "err=handle_not_held"
	case status == http.StatusConflict:
		code = "err=handle_holder_active"
	}
	http.Redirect(w, r, "/admin?"+code+"#members", http.StatusSeeOther)
}
