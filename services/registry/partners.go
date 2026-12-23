// FR69 — profile visibility (partners can control who can see them).
// FR71 — public collective capability profile (unauthenticated).
//
//	GET    /v1/members                         — list members (private hidden unless self or admin)
//	PATCH  /v1/partners/{username}             — update display_name + profile_visibility (self or admin)
//	GET    /v1/public/collective               — unauthenticated collective profile
//	PATCH  /v1/admin/collective/public-profile — toggle public profile tagline (admin only)
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eyelock/collective/libs/httpx"
)

// partnerMemberRow is a member entry returned by ListMembersFiltered.
type partnerMemberRow struct {
	PartnerID   string `json:"partner_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Visibility  string `json:"profile_visibility"`
	// Tier is the ADR-0077 membership tier: "associate" for a durable network
	// edge, "partner" for a full member. The context directory (ADR-0096) renders
	// it as the tier badge / filter axis — it comes from the registry's member
	// data, never inferred from history.
	Tier string `json:"tier"`
	// IntroducedByMe marks associates the CALLER introduced (ADR-0099) — the
	// set a partner can draw into a discussion by mention (the quick intro).
	IntroducedByMe bool `json:"introduced_by_me,omitempty"`
	// Skills is the member's contractor_profiles.skills (#572, partner/expertise
	// search) — carried on every row so a `skill` filter match is self-evident in
	// the response, not just implied by the row's presence. Empty for a member
	// with no profile row (LEFT JOIN default).
	Skills []string `json:"skills,omitempty"`
}

// publicAgentRow is an agent entry returned by ListPublicAgents.
type publicAgentRow struct {
	Name           string `json:"name"`
	OwnerUsername  string `json:"owner_username"`
	Description    string `json:"description"`
	Classification string `json:"classification"`
}

// partnerDB wraps the DB operations for FR69/FR71 handlers so they can be
// tested without a real database connection.
type partnerDB interface {
	// skill, when non-empty, filters to members whose contractor_profiles.skills
	// contains a case-insensitive substring match (#572, partner/expertise
	// search) — applied AFTER the visibility/relationship WHERE clause, so a
	// skill match never surfaces a member the caller couldn't already see via
	// plain /v1/members. tier ("" | "partner" | "associate", #599) narrows to
	// one tier, so a Directory filter chip pages over the filtered set rather
	// than slicing a mixed page client-side. limit/offset: ADR-0139 paging —
	// callers pass limit+1 to detect a next page (see handleListMembersVisibility).
	ListMembersFiltered(ctx context.Context, collectiveID, callerID string, isAdmin bool, skill, tier string, limit, offset int) ([]partnerMemberRow, error)
	// CountMembersFiltered is X-Total-Count for the same (skill, tier) query.
	CountMembersFiltered(ctx context.Context, collectiveID, callerID string, isAdmin bool, skill, tier string) (int, error)
	// CountMembersByTier backs GET /v1/members/counts — the Directory filter
	// chips' Partners/Associates breakdown, always unfiltered by skill/tier.
	CountMembersByTier(ctx context.Context, collectiveID, callerID string, isAdmin bool) (partner, associate int, err error)
	PartnerByUsername(ctx context.Context, collectiveID, username string) (id, displayName, visibility string, err error)
	PatchPartner(ctx context.Context, collectiveID, partnerID, displayName, visibility string) error
	CollectiveMeta(ctx context.Context, id string) (name, tagline string, err error)
	ListPublicAgents(ctx context.Context, collectiveID string) ([]publicAgentRow, error)
	SetPublicProfile(ctx context.Context, id string, enabled bool, tagline string) error
	DeactivateMember(ctx context.Context, collectiveID, partnerID, actorPartnerID string) error
	ReactivateMember(ctx context.Context, collectiveID, partnerID string) error
	PurgeMember(ctx context.Context, collectiveID, partnerID string) error
	// Live-update poll cadence (ADR-0141), a per-collective freshness-vs-load knob.
	GetLivePollSeconds(ctx context.Context, id string) (int, error)
	SetLivePollSeconds(ctx context.Context, id string, seconds int) error
	// Partner-invite expiry, a per-collective knob (was the hardcoded
	// defaultInviteTTL in invitations_logic.go) — see handleCreateCollectiveInvitation.
	GetPartnerInviteTTLHours(ctx context.Context, id string) (int, error)
	SetPartnerInviteTTLHours(ctx context.Context, id string, hours int) error
}

// livePollMin/Max bound the configurable live-update cadence (ADR-0141); mirrors
// the DB CHECK so a bad value is rejected before the write.
const (
	livePollMin = 2
	livePollMax = 60
)

// inviteTTLMinHours/MaxHours bound the configurable partner-invite expiry;
// mirrors the DB CHECK on collectives.partner_invite_ttl_hours.
const (
	inviteTTLMinHours = 1
	inviteTTLMaxHours = 8760 // 1 year
)

// isAdminInCollective checks collective:admin (ADR-0088). Fail-closed.
func isAdminInCollective(r *http.Request, s *server, collectiveID, partnerID string) bool {
	allowed, err := s.rbac.HasPermission(r.Context(), collectiveID, partnerID, "collective:admin", ScopeCollective, collectiveID)
	if err != nil {
		return false
	}
	return allowed
}

// memberTierValid is the allowlist for ?tier= (#599, Directory's per-tier
// pagination) — an unrecognized value disables the filter rather than 400ing,
// matching directoryFilterValid's forgiving style on the web side.
func memberTierValid(v string) string {
	switch v {
	case "partner", "associate":
		return v
	default:
		return ""
	}
}

// GET /v1/members — visible partners only (private hidden unless caller is self or admin).
// This handler replaces handleListCollectiveMembers: it adds visibility filtering.
// Optional ?skill=<term> narrows to members whose contractor_profiles.skills
// case-insensitively contains the term (#572, partner/expertise search) —
// reuses this endpoint's existing visibility/relationship rules rather than a
// separate lookup, so the filter can never leak a member the plain list hides.
// Optional ?tier=partner|associate narrows to one tier (#599) so a Directory
// filter chip pages over the filtered set. Paginated (ADR-0139): ?limit=/
// ?offset= + Link: rel="next" + X-Total-Count (accepted despite the
// visibility CTE's cost — a collective's member list is bounded, not a
// firehose; see CountMembersFiltered).
func (s *server) handleListMembersVisibility(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	isAdmin := isAdminInCollective(r, s, cid, caller)
	skill := strings.TrimSpace(r.URL.Query().Get("skill"))
	tier := memberTierValid(r.URL.Query().Get("tier"))
	limit, offset := httpx.ParseLimitOffset(r)
	rows, err := s.partnerDB.ListMembersFiltered(r.Context(), cid, caller, isAdmin, skill, tier, limit+1, offset)
	if err != nil {
		s.logger.Error("list members failed", "err", err, "collective", cid, "caller", caller)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	if total, cerr := s.partnerDB.CountMembersFiltered(r.Context(), cid, caller, isAdmin, skill, tier); cerr != nil {
		s.logger.Error("count members failed", "err", cerr, "collective", cid, "caller", caller)
	} else {
		httpx.SetTotalCount(w, total)
	}
	if rows == nil {
		rows = []partnerMemberRow{}
	}
	respondJSON(w, http.StatusOK, rows)
}

// GET /v1/members/counts — the Directory filter chips' Partners/Associates
// breakdown (#599). A sibling read alongside /v1/members and
// /v1/members/names — same visibility rules, a different projection — not a
// new convention. Always the caller's full unfiltered visible set (no
// skill/tier params): the chips must show a stable breakdown regardless of
// which chip is currently active.
func (s *server) handleMemberCounts(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	isAdmin := isAdminInCollective(r, s, cid, caller)
	partner, associate, err := s.partnerDB.CountMembersByTier(r.Context(), cid, caller, isAdmin)
	if err != nil {
		s.logger.Error("count members by tier failed", "err", err, "collective", cid, "caller", caller)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]int{"partner": partner, "associate": associate})
}

// GET /v1/members/names — names-only resolution over the caller's HISTORICAL
// counterparty set (ADR-0099 §3: lapse freezes, it does not erase). Rendering
// past interactions must keep naming a lapsed counterparty, so this read spans
// any-status edges and any-status shared projects — wider than /v1/members
// (current visibility), but it carries names only, never structure.
func (s *server) handleMemberNames(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	isAdmin := isAdminInCollective(r, s, cid, caller)
	rows, err := s.visibility.MemberNames(r.Context(), cid, caller, isAdmin)
	if err != nil {
		s.logger.Error("member names failed", "err", err, "collective", cid, "caller", caller)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if rows == nil {
		rows = []memberNameRow{}
	}
	respondJSON(w, http.StatusOK, map[string]any{"names": rows})
}

// PATCH /v1/partners/{username} — update display_name and/or profile_visibility.
// Caller must be the target partner or a collective admin.
func (s *server) handlePatchPartner(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	username := strings.TrimSpace(r.PathValue("username"))
	if username == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "username required"})
		return
	}
	targetID, curDisplay, curVis, err := s.partnerDB.PartnerByUsername(r.Context(), cid, username)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found"})
		return
	}
	if targetID != caller && !isAdminInCollective(r, s, cid, caller) {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "can only update own profile"})
		return
	}
	var patch struct {
		DisplayName       string `json:"display_name"`
		ProfileVisibility string `json:"profile_visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if patch.DisplayName == "" {
		patch.DisplayName = curDisplay
	}
	if patch.ProfileVisibility == "" {
		patch.ProfileVisibility = curVis
	}
	switch patch.ProfileVisibility {
	case "public", "collective", "private":
	default:
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid visibility: must be public, collective, or private"})
		return
	}
	if err := s.partnerDB.PatchPartner(r.Context(), cid, targetID, patch.DisplayName, patch.ProfileVisibility); err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// GET /v1/public/collective — unauthenticated collective capability profile.
// Shows all partners with profile_visibility='public' and their open-ACL agents.
func (s *server) handlePublicCollective(w http.ResponseWriter, r *http.Request) {
	slug := r.URL.Query().Get("collective_id")
	if slug == "" {
		slug = "c0"
	}
	cid, err := s.collectives.resolve(r.Context(), slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "collective not found"})
		return
	}
	name, tagline, err := s.partnerDB.CollectiveMeta(r.Context(), cid)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "not found"})
		return
	}
	agents, err := s.partnerDB.ListPublicAgents(r.Context(), cid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if agents == nil {
		agents = []publicAgentRow{}
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"name":    name,
		"tagline": tagline,
		"agents":  agents,
	})
}

// PATCH /v1/admin/collective/public-profile — update public profile tagline.
// Admin (collective:admin) only.
func (s *server) handleAdminPatchPublicProfile(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !isAdminInCollective(r, s, cid, caller) {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "admin required"})
		return
	}
	var body struct {
		PublicProfileEnabled bool   `json:"public_profile_enabled"`
		PublicTagline        string `json:"public_tagline"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if err := s.partnerDB.SetPublicProfile(r.Context(), cid, body.PublicProfileEnabled, body.PublicTagline); err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GET /v1/admin/collective/live-updates — the live-update poll cadence (ADR-0141).
// Admin (collective:admin) only; the admin console reads it to pre-fill the knob.
func (s *server) handleAdminGetLiveUpdates(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !isAdminInCollective(r, s, cid, caller) {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "admin required"})
		return
	}
	secs, err := s.partnerDB.GetLivePollSeconds(r.Context(), cid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "read failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "live_poll_seconds": secs})
}

// PATCH /v1/admin/collective/live-updates — set the live-update poll cadence
// (ADR-0141). Admin (collective:admin) only; bounds mirror the DB CHECK.
func (s *server) handleAdminPatchLiveUpdates(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !isAdminInCollective(r, s, cid, caller) {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "admin required"})
		return
	}
	var body struct {
		LivePollSeconds int `json:"live_poll_seconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if body.LivePollSeconds < livePollMin || body.LivePollSeconds > livePollMax {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": fmt.Sprintf("live_poll_seconds must be %d–%d", livePollMin, livePollMax)})
		return
	}
	if err := s.partnerDB.SetLivePollSeconds(r.Context(), cid, body.LivePollSeconds); err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GET /v1/admin/collective/invite-ttl — the partner-invite expiry (was the
// hardcoded defaultInviteTTL in invitations_logic.go). Admin only; the admin
// console reads it to pre-fill the knob.
func (s *server) handleAdminGetInviteTTL(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !isAdminInCollective(r, s, cid, caller) {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "admin required"})
		return
	}
	hours, err := s.partnerDB.GetPartnerInviteTTLHours(r.Context(), cid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "read failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "partner_invite_ttl_hours": hours})
}

// PATCH /v1/admin/collective/invite-ttl — set the partner-invite expiry.
// Admin only; bounds mirror the DB CHECK.
func (s *server) handleAdminPatchInviteTTL(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !isAdminInCollective(r, s, cid, caller) {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "admin required"})
		return
	}
	var body struct {
		PartnerInviteTTLHours int `json:"partner_invite_ttl_hours"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if body.PartnerInviteTTLHours < inviteTTLMinHours || body.PartnerInviteTTLHours > inviteTTLMaxHours {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": fmt.Sprintf("partner_invite_ttl_hours must be %d–%d", inviteTTLMinHours, inviteTTLMaxHours)})
		return
	}
	if err := s.partnerDB.SetPartnerInviteTTLHours(r.Context(), cid, body.PartnerInviteTTLHours); err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
