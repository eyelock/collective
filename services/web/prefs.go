// Partner-preferences web plumbing (Phase 5 C3, ADR-0080).
//
// The registry owns partner_preferences (self-only, allowlisted). The web reads
// the whole set once per session into a cache and writes through on change. All
// reads/writes here are best-effort: a registry blip must never break a page —
// the same idiom as markSubjectSeen. The store reaches the registry under the
// partner's own bearer (registryIdentity), so the self-only check is satisfied.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Preference keys — must match the registry allowlist (prefSpecs).
const (
	prefOnboardingDismissed         = "onboarding.dismissed"
	prefStreamFilters               = "stream.filters"
	prefDrawerState                 = "drawer.state"
	prefSkillsAutocheck             = "skills.autocheck"
	prefSkillsDefaultMode           = "skills.default_runtime_mode"
	prefReleaseAnnouncementLastSeen = "release_announcement_last_seen"
	prefListPageSize                = "list.page_size"
)

// pageSizeOptions are the pager's size-control choices, in display order —
// must match the registry's isPageSize allowlist exactly.
var pageSizeOptions = []int{10, 20, 50, 100}

// streamFilters mirrors the stream.filters value shape (show/medium/depth).
type streamFilters struct {
	Show   string `json:"show,omitempty"`
	Medium string `json:"medium,omitempty"`
	Depth  string `json:"depth,omitempty"`
}

// drawerState mirrors the drawer.state value shape.
type drawerState struct {
	Open bool   `json:"open"`
	Size string `json:"size,omitempty"`
}

// loadPrefs fetches the partner's preferences once per session and caches them.
// Best-effort: any failure leaves an empty cache (defaults apply) and marks the
// load done so a dead registry doesn't re-fetch on every page.
func (s *server) loadPrefs(ctx context.Context, sess *session) {
	if sess == nil {
		return
	}
	s.mu.Lock()
	loaded := sess.PrefsLoaded
	s.mu.Unlock()
	if loaded {
		return
	}
	prefs := map[string]json.RawMessage{}
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/me/preferences"); err == nil {
		if raw, ok := resp["preferences"].(map[string]any); ok {
			for k, v := range raw {
				if b, err := json.Marshal(v); err == nil {
					prefs[k] = b
				}
			}
		}
	}
	s.mu.Lock()
	sess.Prefs = prefs
	sess.PrefsLoaded = true
	s.mu.Unlock()
}

// prefRaw returns the cached raw JSON for a key (loading the cache first), and
// whether it was present.
func (s *server) prefRaw(ctx context.Context, sess *session, key string) (json.RawMessage, bool) {
	s.loadPrefs(ctx, sess)
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := sess.Prefs[key]
	return v, ok
}

// writePref upserts one key and updates the cache. Best-effort: the cache is
// updated optimistically so the change is reflected immediately even if the
// registry write is briefly slow; a hard failure just leaves the page working.
func (s *server) writePref(ctx context.Context, sess *session, key string, value any) {
	if sess == nil {
		return
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	s.mu.Lock()
	if sess.Prefs == nil {
		sess.Prefs = map[string]json.RawMessage{}
	}
	sess.Prefs[key] = raw
	sess.PrefsLoaded = true
	s.mu.Unlock()

	body, err := json.Marshal(map[string]map[string]json.RawMessage{
		"preferences": {key: raw},
	})
	if err != nil {
		return
	}
	_, _, _ = s.registryCall(ctx, sess, http.MethodPut,
		"/v1/me/preferences", body)
}

// forumNotificationsPrefKey builds the per-forum notification toggle key (#365).
// Parameterised by forumID, so it's built rather than a constant like its
// siblings above — the registry allowlist matches it by pattern.
func forumNotificationsPrefKey(forumID string) string {
	return "forum." + forumID + ".notifications"
}

// forumNotificationsEnabled reports whether the Partner wants to be notified
// about activity in this forum. Default true (opt-out): an unset key or a
// registry blip means "notify", matching the rest of the notification system
// (e.g. discussion threads are notify-by-default until explicitly muted).
func (s *server) forumNotificationsEnabled(ctx context.Context, sess *session, forumID string) bool {
	raw, ok := s.prefRaw(ctx, sess, forumNotificationsPrefKey(forumID))
	if !ok {
		return true
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return true
	}
	return b
}

// setForumNotifications writes the per-forum notification toggle through to
// the preferences store.
func (s *server) setForumNotifications(ctx context.Context, sess *session, forumID string, enabled bool) {
	s.writePref(ctx, sess, forumNotificationsPrefKey(forumID), enabled)
}

// onboardingDismissed reports the stored onboarding.dismissed flag (default false).
func (s *server) onboardingDismissed(ctx context.Context, sess *session) bool {
	raw, ok := s.prefRaw(ctx, sess, prefOnboardingDismissed)
	if !ok {
		return false
	}
	var b bool
	_ = json.Unmarshal(raw, &b)
	return b
}

// storedStreamFilters returns the stored stream.filters default (zero value if absent).
func (s *server) storedStreamFilters(ctx context.Context, sess *session) streamFilters {
	var f streamFilters
	if raw, ok := s.prefRaw(ctx, sess, prefStreamFilters); ok {
		_ = json.Unmarshal(raw, &f)
	}
	return f
}

// skillsAutocheck reports the stored "auto-check as I type" toggle for the Skills
// IDE. Default ON (ADR-0133): an unset key means the live check runs while typing.
func (s *server) skillsAutocheck(ctx context.Context, sess *session) bool {
	raw, ok := s.prefRaw(ctx, sess, prefSkillsAutocheck)
	if !ok {
		return true
	}
	var b bool
	_ = json.Unmarshal(raw, &b)
	return b
}

// skillsDefaultRuntimeMode reports the Partner's default runtime mode for new
// skills (ADR-0138). Default "sovereign" (the safe, vendor-neutral mode) when
// unset or unrecognised.
func (s *server) skillsDefaultRuntimeMode(ctx context.Context, sess *session) string {
	raw, ok := s.prefRaw(ctx, sess, prefSkillsDefaultMode)
	if !ok {
		return "sovereign"
	}
	var m string
	if json.Unmarshal(raw, &m) != nil || (m != "sovereign" && m != "native") {
		return "sovereign"
	}
	return m
}

// effectivePageSize returns the partner's stored default page size — the
// pager's dropdown dial — falling back to defaultPageSize (pager.go) when
// unset or corrupted. Every buildPager call site resolves this once and
// passes it through as the limit applied when the request's URL carries no
// explicit ?limit= override.
func (s *server) effectivePageSize(ctx context.Context, sess *session) int {
	raw, ok := s.prefRaw(ctx, sess, prefListPageSize)
	if !ok {
		return defaultPageSize
	}
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return defaultPageSize
	}
	for _, opt := range pageSizeOptions {
		if opt == n {
			return n
		}
	}
	return defaultPageSize
}

// storedDrawerState returns the stored drawer.state (zero value if absent).
func (s *server) storedDrawerState(ctx context.Context, sess *session) drawerState {
	var d drawerState
	if raw, ok := s.prefRaw(ctx, sess, prefDrawerState); ok {
		_ = json.Unmarshal(raw, &d)
	}
	return d
}

// hydrateDrawer restores the Concierge drawer's open state from the store into
// the in-memory session ONCE per session (ADR-0080), after which the in-session
// toggle owns ConciergeOpen. Best-effort: a registry blip leaves the drawer
// closed (its prior default).
func (s *server) hydrateDrawer(ctx context.Context, sess *session) {
	if sess == nil {
		return
	}
	s.mu.Lock()
	done := sess.DrawerHydrated
	s.mu.Unlock()
	if done {
		return
	}
	d := s.storedDrawerState(ctx, sess)
	s.mu.Lock()
	sess.ConciergeOpen = d.Open
	sess.DrawerHydrated = true
	s.mu.Unlock()
}

// persistDrawer writes the current drawer open state through to the store so it
// reopens as the Partner left it across sessions. Best-effort.
func (s *server) persistDrawer(ctx context.Context, sess *session) {
	if sess == nil {
		return
	}
	s.mu.Lock()
	open := sess.ConciergeOpen
	s.mu.Unlock()
	s.writePref(ctx, sess, prefDrawerState, drawerState{Open: open})
}

// announcementLastSeen returns the stored RFC 3339 timestamp, or zero time if unset.
func (s *server) announcementLastSeen(ctx context.Context, sess *session) time.Time {
	raw, ok := s.prefRaw(ctx, sess, prefReleaseAnnouncementLastSeen)
	if !ok {
		return time.Time{}
	}
	var ts string
	if json.Unmarshal(raw, &ts) != nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, ts)
	return t
}

// markAnnouncementsSeen writes the current UTC time as release_announcement_last_seen
// and clears HasNewAnnouncements on the session. Best-effort.
func (s *server) markAnnouncementsSeen(ctx context.Context, sess *session) {
	now := time.Now().UTC().Format(time.RFC3339)
	s.writePref(ctx, sess, prefReleaseAnnouncementLastSeen, now)
	s.mu.Lock()
	sess.HasNewAnnouncements = false
	s.mu.Unlock()
}

// checkAnnouncements queries the gateway for announcement forums and sets
// HasNewAnnouncements on the session when any have discussions newer than the
// partner's last-seen timestamp. Called once per session from requireAuth.
// Best-effort: any gateway failure leaves the flag false.
func (s *server) checkAnnouncements(ctx context.Context, sess *session) {
	if sess == nil {
		return
	}
	s.mu.Lock()
	done := sess.AnnouncementsChecked
	s.mu.Unlock()
	if done {
		return
	}
	lastSeen := s.announcementLastSeen(ctx, sess)
	hasNew := false
	if resp, err := s.gatewayGetJSON(ctx, sess, "/v1/forums"); err == nil {
		forums, _ := resp["forums"].([]any)
		for _, f := range forums {
			fm, ok := f.(map[string]any)
			if !ok {
				continue
			}
			if isAnn, _ := fm["is_announcement"].(bool); !isAnn {
				continue
			}
			latest, _ := fm["latest_discussion_at"].(string)
			if latest == "" {
				continue
			}
			t, err := time.Parse(time.RFC3339Nano, latest)
			if err != nil {
				// fall back to RFC3339 (no sub-second precision)
				t, err = time.Parse(time.RFC3339, latest)
				if err != nil {
					continue
				}
			}
			if lastSeen.IsZero() || t.After(lastSeen) {
				hasNew = true
				break
			}
		}
	}
	s.mu.Lock()
	sess.HasNewAnnouncements = hasNew
	sess.AnnouncementsChecked = true
	s.mu.Unlock()
}
