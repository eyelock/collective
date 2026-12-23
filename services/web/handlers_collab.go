// Screen 1 — Home (ADR-0073): everything directed at you, as one filterable
// stream. This is the read-only "contexts over one stream" home: the old
// dashboard's "Waiting for you" + "My tasks" + "Forums" cards collapsed into a
// single pile of Collab rows, with cross-cutting filters (mine / medium / depth)
// applied client-of-the-handler-side over the assembled stream.
//
//	GET /home   the unified home stream (requireAuth)
//
// Additive: this sits beside the existing dashboard at "/", changing nothing
// there. The footer's "Open a context →" links to /people/<handle> (Screen 2).
package main

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strconv"
)

// HomePage backs templates/home.html.
type HomePage struct {
	basePage
	Collabs []Collab
	Notes   []string
	// Active filters, echoed back so the pills/chips can mark themselves current.
	Show   string // "needs" | "waiting" | "yours"  (the "mine" filter)
	Medium string // "" | "talk" | "tasks" | "store"
	Depth  string // "" | a preset label
	// People who appear as a counterparty, for the "Open a context →" footer.
	People []string
	// ShowOnboarding gates the orientation card: shown until explicitly
	// dismissed (cookie), persisting across visits and agent-building.
	ShowOnboarding bool
	// AgentAnswers is the count of recent asks the caller's OWN agents answered
	// (owner_partner == me on /v1/me/interactions) — the quiet identity-moment
	// strip (D5). 0 (or a read failure) omits the strip.
	AgentAnswers int
}

// homeFilterValid is the small allow-list for the ?show= pill.
func homeShowOrDefault(v string) string {
	switch v {
	case "needs", "waiting", "yours":
		return v
	default:
		return "needs"
	}
}

// handleHome renders the unified home stream with the three cross-cutting
// filters applied. The stream is assembled best-effort by streamForMe; this
// handler only slices it. It always renders 200 — a dead source shows as a Note.
func (s *server) handleHome(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())

	// A member session is an Associate, not a Partner — the Partner home stream
	// would 403/empty for them. Land them on their own read-only face instead.
	if sess != nil && sess.IsMember {
		http.Redirect(w, r, "/associate", http.StatusFound)
		return
	}

	all, notes := s.streamForMe(r.Context(), sess)
	s.markStoreMedium(r.Context(), sess, all)

	// Stream filters (ADR-0080): explicit query params always win (links stay
	// shareable); landing on / with no params applies the partner's stored
	// default. Changing any chip arrives here WITH params, so we persist the
	// resulting selection as the new default. show defaults to "needs".
	stored := s.storedStreamFilters(r.Context(), sess)
	q := r.URL.Query()
	hasParams := q.Has("show") || q.Has("medium") || q.Has("depth")

	var show, medium, depth string
	if hasParams {
		show = homeShowOrDefault(q.Get("show"))
		medium = q.Get("medium")
		depth = q.Get("depth")
		s.writePref(r.Context(), sess, prefStreamFilters,
			streamFilters{Show: show, Medium: medium, Depth: depth})
	} else {
		show = homeShowOrDefault(stored.Show)
		medium = stored.Medium
		depth = stored.Depth
	}

	// The "Open a context →" footer lists every distinct counterparty across the
	// WHOLE stream (not just the filtered slice), so opening a context is always
	// reachable regardless of the active filter. History outlives its
	// counterparties, so only registry-resolvable handles are offered —
	// a deleted agent's name would render a /people/ link that 404s.
	people := resolvableOnly(distinctPeople(all), s.mentionCandidateList(r, sess))

	filtered := make([]Collab, 0, len(all))
	for _, c := range all {
		if !matchesMine(c, show) {
			continue
		}
		if medium != "" && !c.HasMedium(medium) {
			continue
		}
		if depth != "" && c.Depth != depth {
			continue
		}
		filtered = append(filtered, c)
	}

	s.render(w, "home.html", HomePage{
		basePage:       basePage{Title: "Dashboard", Me: sess, Section: "home"},
		Collabs:        filtered,
		Notes:          notes,
		Show:           show,
		Medium:         medium,
		Depth:          depth,
		People:         people,
		ShowOnboarding: s.showOnboarding(r.Context(), sess, r),
		AgentAnswers:   s.agentAnswerCount(r.Context(), sess),
	})
}

// agentAnswerCount returns how many recent asks the caller's OWN agents answered —
// the rows on GET /v1/me/interactions whose owner_partner is the caller (D5, the
// identity moment). Best-effort: a read failure or no session returns 0, which
// omits the strip rather than erroring the page.
func (s *server) agentAnswerCount(ctx context.Context, sess *session) int {
	if sess == nil || sess.PartnerID == "" {
		return 0
	}
	rows, err := s.gatewayListAll(ctx, sess, "/v1/me/interactions")
	if err != nil {
		return 0
	}
	n := 0
	for _, in := range rows {
		if str(in["owner_partner"]) == sess.PartnerID {
			n++
		}
	}
	return n
}

// showOnboarding reports whether the orientation card should render: shown
// until the Partner has dismissed it, now backed by the partner-preferences
// store (ADR-0080) so the decision follows them across devices, not the old
// per-browser cookie. Best-effort: a registry blip leaves the card visible.
//
// One-time legacy migration: if the old dismiss cookie is present and the store
// has no onboarding.dismissed key yet, write the dismissal through to the store
// and honour it — after which the cookie is irrelevant (and cleared on the next
// dismiss/restore). New dismissals never set the cookie.
func (s *server) showOnboarding(ctx context.Context, sess *session, r *http.Request) bool {
	if _, ok := s.prefRaw(ctx, sess, prefOnboardingDismissed); !ok {
		if c, err := r.Cookie(onboardDismissCookie); err == nil && c.Value == "1" {
			s.writePref(ctx, sess, prefOnboardingDismissed, true)
			return false
		}
	}
	return !s.onboardingDismissed(ctx, sess)
}

// onboardDismissCookie is the retired per-browser dismiss flag. Kept only as the
// name read during the one-time store migration in showOnboarding; never written.
const onboardDismissCookie = "col_onboard_done"

// clearOnboardCookie removes the retired per-browser dismiss cookie (remove,
// don't retire — the store is now the source of truth).
func clearOnboardCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     onboardDismissCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// handleOnboardingDismiss — POST /onboarding/dismiss (the card's checkbox).
// Writes the cross-device preference and clears the legacy cookie.
func (s *server) handleOnboardingDismiss(w http.ResponseWriter, r *http.Request) {
	s.writePref(r.Context(), sessionFrom(r.Context()), prefOnboardingDismissed, true)
	clearOnboardCookie(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleOnboardingRestore — POST /onboarding/restore (the profile page's "show
// it again"). Writes false to the preference and lands back on the dashboard.
func (s *server) handleOnboardingRestore(w http.ResponseWriter, r *http.Request) {
	s.writePref(r.Context(), sessionFrom(r.Context()), prefOnboardingDismissed, false)
	clearOnboardCookie(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleSetListPageSize — POST /me/list-page-size (the pager's size control,
// templates/partials/pager.html). Writes list.page_size through as the
// partner's new default everywhere (ADR-0080) — one dial, not a per-page
// setting — then redirects back to "next" with this section's own
// {param_prefix}limit/{param_prefix}offset set to the new size and page 1,
// preserving every other query param on the URL untouched (another pager's
// own cursor on a multi-section page, active filters, …).
func (s *server) handleSetListPageSize(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()

	size, err := strconv.Atoi(r.FormValue("size"))
	if err != nil {
		size = defaultPageSize
	}
	valid := false
	for _, opt := range pageSizeOptions {
		if opt == size {
			valid = true
			break
		}
	}
	if !valid {
		size = defaultPageSize
	}
	s.writePref(r.Context(), sess, prefListPageSize, size)

	next := r.FormValue("next")
	u, err := url.Parse(next)
	if err != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	prefix := r.FormValue("param_prefix")
	q := u.Query()
	q.Set(prefix+"limit", strconv.Itoa(size))
	q.Set(prefix+"offset", "0")
	u.RawQuery = q.Encode()
	// Check the address as rebuilt: it can differ from "next" as sent.
	http.Redirect(w, r, localPathOr(u.String(), "/"), http.StatusSeeOther)
}

// matchesMine applies the primary "mine" filter:
//   - needs:   the ball is in my court (NeedsMe).
//   - waiting:  I originated it and it's now on someone else (FromMe && !NeedsMe).
//   - yours:    self / standalone (no counterparty), my own drafts, or an
//     agent-handled ask (ADR-0074) — my agent's activity / my own asking.
//
// An ask never has NeedsMe (it's already answered) and always has a counterparty
// by name, so without a dedicated rule it would fall through every bucket. It
// belongs under "yours": whether my agent answered (the identity moment — I
// notice my agent's activity) or I did the asking, it's mine to look back on.
func matchesMine(c Collab, show string) bool {
	switch show {
	case "waiting":
		return c.FromMe && !c.NeedsMe
	case "yours":
		return c.Kind == "ask" || c.With == "" || c.State == "draft" || c.Summary == "draft"
	default: // needs
		return c.NeedsMe
	}
}

// distinctPeople returns the sorted, de-duplicated set of counterparties in the
// stream — the people you can open as a context.
func distinctPeople(cs []Collab) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range cs {
		if c.With == "" || seen[c.With] {
			continue
		}
		seen[c.With] = true
		out = append(out, c.With)
	}
	sort.Strings(out)
	return out
}

// resolvableOnly keeps the handles the registry still knows (members + live
// agents — exactly what /people/<handle> can render). Fail-open: an empty
// known set means the registry reads failed, and a transient blip shouldn't
// blank the footer. ADR-0096's directory owns the durable rule.
func resolvableOnly(handles []string, known []mentionCandidate) []string {
	if len(known) == 0 {
		return handles
	}
	ok := make(map[string]bool, len(known))
	for _, c := range known {
		ok[c.Handle] = true
	}
	out := handles[:0]
	for _, h := range handles {
		if ok[h] {
			out = append(out, h)
		}
	}
	return out
}
