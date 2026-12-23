// Partner-preferences handlers (Phase 5 C3, ADR-0080).
//
// Self-service endpoints, modelled exactly on the consent handlers (ADR-0056):
// a partner may only read and update their OWN preferences (403 otherwise). The
// set of valid keys is a code-level allowlist — an unknown key is a 400, and
// each known key has a value-shape validator. Adding a key is one line in
// prefSpecs below; no migration.
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"time"
)

// prefValidator checks that a value is well-formed for its key. It receives the
// raw JSON so each key can enforce its own shape (bool, or a constrained object).
type prefValidator func(json.RawMessage) bool

// prefSpecs is THE allowlist. A key absent from this map is rejected with 400.
// To add a preference: add one entry with its value-shape validator.
var prefSpecs = map[string]prefValidator{
	// onboarding.dismissed — the orientation card's "don't show again", cross-device.
	"onboarding.dismissed": isBool,
	// stream.filters — the dashboard chips' persisted default (show/medium/depth).
	"stream.filters": isStreamFilters,
	// drawer.state — the Concierge drawer's open/size, restored across sessions.
	"drawer.state": isDrawerState,
	// skills.autocheck — the Skills IDE "auto-check as I type" toggle (ADR-0133).
	"skills.autocheck": isBool,
	// skills.default_runtime_mode — the per-Partner default a new skill inherits
	// (ADR-0138). "sovereign" | "native"; default sovereign.
	"skills.default_runtime_mode": isRuntimeMode,
	// release_announcement_last_seen — RFC 3339 timestamp of when the partner last
	// dismissed the announcements banner. Used to surface new posts in announcement
	// forums since their last visit.
	"release_announcement_last_seen": isISOTimestamp,
	// notifications.digest_frequency — the Concierge set_notification_prefs tool's
	// scope (#567): a single global digest-cadence knob. Per-channel/per-forum
	// muting already has its own key family (forum.{id}.notifications, #365) —
	// this key is deliberately NOT a duplicate of that.
	"notifications.digest_frequency": isDigestFrequency,
	// list.page_size — the partner's default page size across every bounded
	// offset-paginated list (pager.go's buildPager). One dial, not per-collection:
	// changing it on any list's size control updates this key, which every
	// other paginated list then falls back to when its URL carries no explicit
	// ?limit=.
	"list.page_size": isPageSize,
}

// forumNotificationsKeyRe matches the per-forum notification toggle key
// (#365): forum.{forumID}.notifications, forumID a UUID. Parameterised keys
// can't live in the static prefSpecs map, so they're matched by pattern in
// lookupPrefValidator below — one regex per family, not one entry per forum.
var forumNotificationsKeyRe = regexp.MustCompile(`^forum\.[0-9a-fA-F-]{36}\.notifications$`)

// lookupPrefValidator resolves a preference key to its value validator,
// checking the static allowlist first and then any parameterised key
// families (currently just the per-forum notifications toggle).
func lookupPrefValidator(key string) (prefValidator, bool) {
	if v, ok := prefSpecs[key]; ok {
		return v, true
	}
	if forumNotificationsKeyRe.MatchString(key) {
		return isBool, true
	}
	return nil, false
}

// isISOTimestamp accepts an RFC 3339 timestamp as a JSON string.
func isISOTimestamp(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}

// isRuntimeMode accepts the two ADR-0138 runtime modes as a JSON string.
func isRuntimeMode(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	return s == "sovereign" || s == "native"
}

func isBool(raw json.RawMessage) bool {
	var b bool
	return json.Unmarshal(raw, &b) == nil
}

// isPageSize accepts one of the pager's offered size-control values as a JSON
// number. Matches pager.go's dropdown options exactly — an arbitrary value
// (even one under the 100 hard cap ParseLimitOffset enforces) is rejected so
// the stored default can't drift from what the control actually offers.
func isPageSize(raw json.RawMessage) bool {
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return false
	}
	switch n {
	case 10, 20, 50, 100:
		return true
	default:
		return false
	}
}

// isDigestFrequency accepts the three notification digest cadences as a JSON
// string: realtime (notify as events happen — today's implicit default),
// daily (batched once a day), or off (no digest at all).
func isDigestFrequency(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	return s == "realtime" || s == "daily" || s == "off"
}

// isStreamFilters accepts an object with optional show/medium/depth string
// fields against the same vocab the home stream filters by. Empty strings (a
// cleared chip) are allowed; unknown fields are rejected.
func isStreamFilters(raw json.RawMessage) bool {
	var f struct {
		Show   string `json:"show"`
		Medium string `json:"medium"`
		Depth  string `json:"depth"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil {
		return false
	}
	okShow := map[string]bool{"": true, "needs": true, "waiting": true, "yours": true}
	okMedium := map[string]bool{"": true, "talk": true, "tasks": true, "docs": true, "store": true}
	return okShow[f.Show] && okMedium[f.Medium]
}

// isDrawerState accepts an object {open bool, size string} where size is one of
// the known drawer sizes. Unknown fields are rejected.
func isDrawerState(raw json.RawMessage) bool {
	var d struct {
		Open bool   `json:"open"`
		Size string `json:"size"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil {
		return false
	}
	okSize := map[string]bool{"": true, "compact": true, "expanded": true}
	return okSize[d.Size]
}

// GET /v1/me/preferences — all stored keys for the caller.
func (s *server) handleGetPreferences(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	partnerID := caller // /v1/me/* — the target is the caller by construction
	prefs, err := s.preferences.GetPreferences(r.Context(), cid, partnerID)
	if err != nil {
		s.logger.Error("get preferences failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	if prefs == nil {
		prefs = map[string]json.RawMessage{}
	}
	respondJSON(w, http.StatusOK, map[string]any{"preferences": prefs})
}

type preferencesUpdateRequest struct {
	Preferences map[string]json.RawMessage `json:"preferences"`
}

// PUT /v1/me/preferences — upsert one or more keys.
func (s *server) handlePutPreferences(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	partnerID := caller // /v1/me/* — the target is the caller by construction
	var req preferencesUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	// Validate every key against the allowlist + its value shape BEFORE writing,
	// so a bad key in a batch rejects the whole request (no partial writes).
	for key, val := range req.Preferences {
		validate, ok := lookupPrefValidator(key)
		if !ok {
			respondJSON(w, http.StatusBadRequest, errBody("unknown preference key: "+key))
			return
		}
		if !validate(val) {
			respondJSON(w, http.StatusBadRequest, errBody("invalid value for preference: "+key))
			return
		}
	}
	for key, val := range req.Preferences {
		if err := s.preferences.UpsertPreference(r.Context(), cid, partnerID, key, val); err != nil {
			s.logger.Error("upsert preference failed", "err", err, "key", key)
			respondJSON(w, http.StatusInternalServerError, errBody("save failed"))
			return
		}
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
