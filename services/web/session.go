package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	sessionCookieName = "col_session"
	// sessionTTL is the fallback session lifetime when no refresh-token expiry is
	// available (e.g. dev Keycloak that omits refresh_expires_in, or pre-existing
	// sessions created before this change). Normal OIDC sessions use the refresh
	// token's own expiry (ssoSessionMaxLifespan from the realm) instead.
	sessionTTL = 30 * time.Minute
)

// session is the per-user server-side state keyed by an opaque cookie value.
type session struct {
	AccessToken  string
	PartnerID    string
	Username     string
	CollectiveID string
	Expires      time.Time
	// RefreshToken is the OIDC refresh token from the initial token exchange.
	// Empty for member sessions (ADR-0045), which use a long-lived gateway-minted
	// JWT and have no Keycloak refresh path.
	RefreshToken string
	// TokenExpiry is when the current AccessToken expires (the access_token's exp,
	// not the refresh token's). requireAuth proactively refreshes when the
	// remaining lifetime falls below 30 seconds.
	TokenExpiry time.Time
	// IsCollectiveAdmin is a display hint for the sidebar, probed once at login (ADR-0042).
	IsCollectiveAdmin bool
	// IsMember marks a collective-issued member session (an invited Associate,
	// ADR-0048/0076) rather than a full Partner OIDC session. Set at activation
	// (handlePublicActivate); the OIDC path leaves it false. Drives the
	// Associate-scoped chrome in base.html and the /-redirect to /associate.
	IsMember bool
	// Concierge holds the running front-door conversation (ADR-0058).
	Concierge     []conciergeTurn
	ConciergeOpen bool
	// ConciergeTarget lets "Ask this agent" on Discover point the drawer at a
	// specific agent instead of the concierge mask. The owner rides along for
	// the banner — ADR-0095 made names non-unique, so "asking tell-me-a-joke"
	// alone doesn't say WHOSE copy you're talking to.
	ConciergeTarget      string
	ConciergeTargetName  string
	ConciergeTargetOwner string
	// ConciergeConversation is the ADR-0078 grouping key for the running drawer /
	// front-door conversation. Minted lazily on the first targeted turn, held for
	// the life of that conversation, and reset on retarget (@mention switch) or
	// Clear — so each conversation's turns share one id and the stream collapses
	// them to a single row. Stamped INSIDE the ask payload (the logger projects
	// request_payload; top-level envelope fields are dropped).
	ConciergeConversation string
	// Prefs caches the partner-level preferences store (ADR-0080), loaded once per
	// session on first read. PrefsLoaded gates the one-time load so a registry blip
	// does not re-fetch on every page. Both are guarded by server.mu.
	Prefs       map[string]json.RawMessage
	PrefsLoaded bool
	// DrawerHydrated guards the one-time restore of the Concierge drawer open
	// state from the preferences store (ADR-0080) into ConciergeOpen, after which
	// the in-session toggle owns it.
	DrawerHydrated bool
	// HasNewAnnouncements is true when at least one announcement forum has a
	// discussion newer than the partner's release_announcement_last_seen pref.
	// AnnouncementsChecked gates the one-time gateway check per session.
	HasNewAnnouncements  bool
	AnnouncementsChecked bool
	// CapturedSkillID/CapturedSkillBody stash a capture-from-use "append" draft
	// (ADR-0158, S5): the flow drafts an addendum, appends it to the skill's
	// current body, stashes the result here keyed by skill id, and redirects to
	// that skill's editor — which pops it into the body textarea UNSAVED so the
	// Partner reviews and explicitly Saves (an LLM edit to existing content never
	// auto-persists). One-shot: read once by the editor, then cleared. Guarded by
	// server.mu.
	CapturedSkillID   string
	CapturedSkillBody string
	// NewToken and NewFeedURL hold a just-minted access token or calendar feed
	// address until the next page shows it, once. A secret is never put in an
	// address. Guarded by server.mu.
	NewToken   string
	NewFeedURL string
}

// conciergeTurn is one exchange line in the Concierge drawer.
type conciergeTurn struct {
	Role       string
	Text       string
	ImageName  string
	Safeguards *conciergeSafeguards
	// At is when the turn entered the thread — stamped at append (see
	// appendConciergeTurn) and surfaced via data-time for transcript export.
	At time.Time
	// AgentName is which agent actually produced a "concierge" turn — set
	// when the drawer is targeted at a specific agent (or once a discovery
	// hand-off is confirmed, ADR-0168), so the transcript can attribute the
	// reply instead of always labeling it "Concierge" (#467).
	AgentName string
	// AgentOwnerUsername is whose copy answered (ADR-0095: agent names are
	// NOT unique across Partners — "tell-me-a-joke" alone doesn't say which
	// one). Empty for a collective-owned agent (no individual owner).
	AgentOwnerUsername string
	// Confirmation is set instead of Text/Safeguards when a front-door
	// discovery hand-off needs the requester's consent before it proceeds
	// (ADR-0168) — the drawer renders a confirm/decline card in its place.
	// Nil for every ordinary turn.
	Confirmation *conciergeConfirmation
	// DiffCard is set instead of Text/Safeguards when a confirm-gated propose
	// tool call (update_my_profile today) completes and returns a diff (#575,
	// generalising ADR-0168's confirm-card mechanism) — the drawer renders a
	// structured Confirm/Discard card in its place. Nil for every ordinary turn.
	DiffCard *conciergeDiffCard
}

// conciergeConfirmation is the pending-hand-off card ADR-0168 renders in
// place of a reply. Populated straight from the gateway's
// ConfirmationCheckResponse (services/gateway/concierge_confirmation.go) —
// the platform's own copy, never anything the model produced, so the card's
// content can't be paraphrased or dropped by the LLM.
type conciergeConfirmation struct {
	ID                 string
	AgentName          string
	AgentOwnerUsername string
	Teaser             string
	// Decided is set once the requester has acted (confirmed or declined),
	// so a re-render of history (e.g. after a page reload mid-decision)
	// doesn't show live Confirm/Decline buttons for a card that's already
	// been resolved. Empty until then.
	Decided string
}

// conciergeExactText is one value an action card shows as it will be sent.
type conciergeExactText struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// conciergeDiffCardField is one changed field in a conciergeDiffCard.
// InlineHTML/FromHTML/ToHTML are precomputed, word-level-diff-highlighted
// HTML (diffview.go's buildDiffCardField) — the template never diffs or
// renders markdown itself, matching the rest of this codebase's rule that
// logic lives in Go, not html/template.
type conciergeDiffCardField struct {
	Name       string
	InlineHTML template.HTML // unified diff line — the default "Inline" view
	FromHTML   template.HTML // side-by-side "From" column, diff-highlighted
	ToHTML     template.HTML // side-by-side "To" column, diff-highlighted
}

// conciergeDiffCard is the pending diff-to-confirm card (#575, generalising
// ADR-0168's confirm-card mechanism beyond hand-offs) rendered in place of a
// reply when a confirm-gated propose tool call completes. Populated straight
// from the concierge's own diff_card envelope — the platform's structured
// data, never the model's narration of it, so the card's content can't be
// paraphrased or dropped by the LLM.
type conciergeDiffCard struct {
	// ID is the shared diff_view partial's DOM-uniqueness key (= ConfirmToken)
	// — named generically so that partial isn't coupled to "confirm" semantics
	// and can be reused by a future feature that just shows a diff.
	ID     string
	Tool   string
	Title  string
	Fields []conciergeDiffCardField
	// Recipient and Exact are set on an action card: who receives it, and
	// each value as plain text, exactly as it will be sent.
	Recipient    string
	Exact        []conciergeExactText
	ConfirmToken string
	// Decided is set once the requester has acted (confirmed, discarded, refused or failed),
	// so a re-render of history doesn't show live Confirm/Discard buttons for
	// a card that's already been resolved. Empty until then.
	Decided string
}

// conciergeSafeguards is the consumer-facing disclosure envelope the gateway
// attaches to an assistant reply (FR35–37) and the concierge /v1/concierge/broker passes
// through verbatim. Rendered under the agent's answer in the drawer so the
// person asking actually SEES the disclosures — the gateway attaches them, but
// the consumer is meant to see them, not just trust they exist.
type conciergeSafeguards struct {
	AIDeclaration      string
	GuidanceDisclaimer string
	Escalation         string
}

type sessionCtxKey struct{}
type sessionIDCtxKey struct{}

func sessionFrom(ctx context.Context) *session {
	if v, ok := ctx.Value(sessionCtxKey{}).(*session); ok {
		return v
	}
	return nil
}

func sessionIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(sessionIDCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// newSession creates a server-side session. refreshToken and tokenExpiry come
// from the OIDC token response; expires caps the session at the refresh token's
// own lifetime. For member sessions (ADR-0045) pass refreshToken="" and set
// expires from the member token's exp claim — there is no Keycloak refresh path.
func (s *server) newSession(token, refreshToken, partnerID, username, collectiveID string, tokenExpiry, expires time.Time) string {
	if expires.IsZero() {
		expires = time.Now().Add(sessionTTL)
	}
	id := randomID(32)
	s.mu.Lock()
	s.sessions[id] = &session{
		AccessToken:  token,
		RefreshToken: refreshToken,
		PartnerID:    partnerID,
		Username:     username,
		CollectiveID: collectiveID,
		TokenExpiry:  tokenExpiry,
		Expires:      expires,
	}
	s.mu.Unlock()
	return id
}

func (s *server) getSession(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	if !ok || time.Now().After(sess.Expires) {
		delete(s.sessions, id)
		return nil
	}
	// No sliding expiry: the session lives until the refresh token (or member
	// token) expires. Proactive refresh in requireAuth renews the access token
	// and extends Expires to the new refresh token's lifetime.
	return sess
}

// tokenExpiry parses the exp claim from a JWT payload without verifying the
// signature. Used to derive the access-token and member-token expiry for
// session housekeeping — verification already happened at login time.
func tokenExpiry(raw string) time.Time {
	parts := strings.SplitN(raw, ".", 3)
	if len(parts) != 3 {
		return time.Time{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(claims.Exp, 0)
}

func (s *server) dropSession(id string) {
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}

// stashCapturedBody parks an appended-but-unsaved skill body for the editor to
// pick up on the next render (ADR-0158, S5 "append"). Keyed by skill id so a
// stale stash can't leak into the wrong skill's editor.
func (s *server) stashCapturedBody(sess *session, skillID, body string) {
	s.mu.Lock()
	sess.CapturedSkillID = skillID
	sess.CapturedSkillBody = body
	s.mu.Unlock()
}

// takeCapturedBody pops the stashed body for skillID exactly once, clearing it
// so a refresh of the editor reverts to the saved body.
func (s *server) takeCapturedBody(sess *session, skillID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.CapturedSkillID == "" || sess.CapturedSkillID != skillID {
		return "", false
	}
	body := sess.CapturedSkillBody
	sess.CapturedSkillID = ""
	sess.CapturedSkillBody = ""
	return body, true
}

// stashSecret parks a just-minted secret in one of sess's one-shot fields.
func (s *server) stashSecret(field *string, secret string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*field = secret
}

// takeSecret pops a stashed secret, so that only one response ever carries it.
// That response is marked so that it is not stored by a cache.
func (s *server) takeSecret(w http.ResponseWriter, field *string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	secret := *field
	*field = ""
	if secret != "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	return secret
}

func (s *server) sessionGC(stop <-chan struct{}) {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-t.C:
			s.mu.Lock()
			for k, v := range s.sessions {
				if now.After(v.Expires) {
					delete(s.sessions, k)
				}
			}
			s.mu.Unlock()
		}
	}
}

// resolveSessionCookie is the shared cookie/session/host-binding prefix of
// requireAuth and requireAuthNoRefresh: reads the session cookie, loads the
// session (nil if missing or past its hard TTL), and enforces host-binding
// (ADR-0104) — a session whose CollectiveID does not match the current host's
// collective is cleared, as if it does not exist. Writes the /login redirect
// and returns ok=false on any failure; the caller must return immediately.
func (s *server) resolveSessionCookie(w http.ResponseWriter, r *http.Request) (sess *session, cookieValue string, ok bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		redirectToLogin(w, r)
		return nil, "", false
	}
	sess = s.getSession(c.Value)
	if sess == nil {
		s.clearCookie(w, r, sessionCookieName)
		redirectToLogin(w, r)
		return nil, "", false
	}
	if cfg := collectiveCfgFrom(r.Context()); cfg != nil && sess.CollectiveID != cfg.Slug {
		s.dropSession(c.Value)
		s.clearCookie(w, r, sessionCookieName)
		redirectToLogin(w, r)
		return nil, "", false
	}
	return sess, c.Value, true
}

// requireAuth wraps a handler with session-cookie auth; redirects to /login on miss.
func (s *server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, cookieValue, ok := s.resolveSessionCookie(w, r)
		if !ok {
			return
		}
		// Proactive token refresh (ADR-0105): when the OIDC access token expires
		// within 30s, swap it for a fresh one via the refresh token before the
		// request reaches any handler. Member sessions have no refresh token and
		// are skipped — their long-lived gateway JWT expires the session naturally.
		if !sess.IsMember && sess.RefreshToken != "" && time.Until(sess.TokenExpiry) < 30*time.Second {
			if ok := s.tryRefreshToken(w, r, cookieValue, sess); !ok {
				return // tryRefreshToken already wrote the /login redirect
			}
		}
		ctx := context.WithValue(r.Context(), sessionCtxKey{}, sess)
		ctx = context.WithValue(ctx, sessionIDCtxKey{}, cookieValue)
		r = r.WithContext(ctx)
		// registryCall/gatewayCall/meterCall/conciergeCall panic(upstream401{}) the
		// instant an upstream 401 surfaces, from wherever in the request that
		// happens to be — a page filler, a mutating POST, an htmx fragment, even
		// the drawer/announcement hydration below. Every requireAuth-wrapped route
		// funnels through here, so recovering once at this single choke point
		// (rather than an explicit status check at each individual call site)
		// guarantees a stale session always redirects to /login instead of a
		// handler rendering half-degraded content, or (the original bug) an htmx
		// poll swapping Keycloak's login page into a stale fragment. Any other
		// panic re-panics unchanged — net/http's own recovery still owns genuine
		// crashes. Registered before hydrateDrawer/checkAnnouncements so a 401
		// from THEM is caught too. r is reassigned (not shadowed) above so this
		// closure's r carries the session context — on401FromUpstream reads the
		// session id off it to drop the session.
		defer func() {
			if v := recover(); v != nil {
				if _, ok := v.(upstream401); ok {
					s.on401FromUpstream(w, r)
					return
				}
				panic(v)
			}
		}()
		s.hydrateDrawer(ctx, sess)
		s.checkAnnouncements(ctx, sess)
		next.ServeHTTP(w, r)
	}
}

// requireAuthNoRefresh is requireAuth's cookie/session/host-binding check
// without the proactive token-refresh step. Used only by the idle-tab
// liveness poll (handleSessionPing): that endpoint fires every 60s regardless
// of real user activity, so if it proactively refreshed like a normal
// request, it would keep renewing the access token — and by extension the
// Keycloak SSO session's own activity clock — indefinitely for as long as a
// tab merely sits open. That would silently defeat any realm idle-timeout
// policy, letting a session that should have died from inactivity keep
// itself alive via the poll. Skipping refresh here means the ping only
// catches a session that's already gone (cookie cleared, local hard TTL
// passed) — a stale-but-not-yet-expired access token still gets refreshed
// normally the next time the Partner makes a real request, same as always.
func (s *server) requireAuthNoRefresh(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, cookieValue, ok := s.resolveSessionCookie(w, r)
		if !ok {
			return
		}
		ctx := context.WithValue(r.Context(), sessionCtxKey{}, sess)
		ctx = context.WithValue(ctx, sessionIDCtxKey{}, cookieValue)
		next.ServeHTTP(w, r.WithContext(ctx))
	}
}

// upstream401 is panicked by registryCall/gatewayCall the moment an upstream
// call returns 401, and recovered in requireAuth. See requireAuth for why a
// panic/recover choke point replaces a per-call-site status check.
type upstream401 struct{}

// redirectToLogin sends the browser to /login. A plain 302 works for a normal
// navigation, but an htmx partial request (hx-get polling, etc.) follows a 302
// transparently and swaps the resulting login HTML into whatever fragment was
// being polled — leaving the stale, potentially sensitive page visible behind
// a login form instead of navigating away from it. htmx requests instead get
// an HX-Redirect header, which htmx honors as a full-page navigation.
//
// For an htmx partial, `next` must be the PAGE the user was on (htmx sends it
// as HX-Current-URL), never the fragment's own URL — otherwise a silent SSO
// re-auth (e.g. after a web restart wipes in-memory sessions mid-poll) lands
// the browser top-level on a raw fragment like /notifications/badge. Only the
// path+query are kept, so a forged header can't turn `next` into an off-site
// redirect.
func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		nextURI := "/"
		if cur := r.Header.Get("HX-Current-URL"); cur != "" {
			if u, err := url.Parse(cur); err == nil && u.Path != "" {
				nextURI = u.RequestURI()
			}
		}
		w.Header().Set("HX-Redirect", "/login?next="+url.QueryEscape(nextURI))
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
}

// on401FromUpstream is called when a downstream BFF call returns 401 — the
// access token was rejected despite the session appearing valid (e.g. edge-case
// mid-request expiry). The session is destroyed and the browser is sent to
// /login. htmx partial requests receive an HX-Redirect header so the full page
// navigates rather than swapping a fragment with the login form.
func (s *server) on401FromUpstream(w http.ResponseWriter, r *http.Request) {
	if id := sessionIDFrom(r.Context()); id != "" {
		s.dropSession(id)
	}
	s.clearCookie(w, r, sessionCookieName)
	redirectToLogin(w, r)
}

// handleSessionPing is a no-op endpoint that exists purely so
// requireAuthNoRefresh runs. Without it, a page opened and then left idle (no
// clicks, no htmx polling fragment) never issues another request, so a
// session that expires while the tab just sits there is never noticed — the
// DOM keeps showing whatever was last rendered until the Partner happens to
// interact again. base.html polls this on every authenticated page
// (hx-trigger="every 60s") purely to give the auth check a periodic chance to
// catch a dead cookie/session and fire the login redirect on its own. It
// deliberately does NOT go through the proactive-refresh path (see
// requireAuthNoRefresh) — this poll must not itself be the reason a session
// outlives real inactivity.
func (s *server) handleSessionPing(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

// partnerPage gates a Partner-only surface (ADR-0099): a member session (an
// Associate) is redirected to their own face. The registry/gateway enforce the
// same boundary server-side — this just keeps the web honest about it. Wrap
// INSIDE requireAuth so the session is already on the context.
func (s *server) partnerPage(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if sess := sessionFrom(r.Context()); sess != nil && sess.IsMember {
			http.Redirect(w, r, "/associate", http.StatusFound)
			return
		}
		next(w, r)
	}
}
