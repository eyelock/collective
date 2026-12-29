// /me — the self view: a tabbed personal home for everything ABOUT you. The old
// standalone /activity, /recognition and /suggestions pages fold in here as tabs
// (left-aligned .col-tabs, switched by self-contained JS). Tabs, in order:
//
//	Profile      who you are (display name + bio), the agents you run BY NAME,
//	             and how the collective sees you (your published agents).
//	Activity     your usage rollup + recent errors (meter, caller-scoped).
//	Costs        your OWN spend (interaction count + cost). The personal mirror of
//	             the shared /costs view; the collective total + per-Partner
//	             breakdown live on /costs, not here.
//	Recognition  your badges + milestone (recognition is a byproduct of existing
//	             data — ADR-0041; nothing new is tracked).
//	Looking for  what you've been searching for that the collective can't serve
//	             yet (FR25), plus matching agents / build-an-agent prompts.
//
//	GET /me   the caller's own profile/presence (requireAuth)
//
// Best-effort throughout: every panel's read degrades to that panel's empty
// state / a Note, never a 500.
package main

import (
	"bytes"
	"net/http"
	"net/url"

	"github.com/eyelock/collective/libs/svcclient"
)

// MePage backs templates/me.html — one struct feeding all the self-view tabs.
type MePage struct {
	basePage

	// ── Profile tab ──
	DisplayName string
	Bio         string
	// Agents you run, BY NAME (never a raw id). Each is {name, description}.
	MyAgents []map[string]any
	// Your presence — the agents of yours the collective can see (published set).
	PublishedAgents []map[string]any

	// ── Activity tab ── caller-scoped meter reads (names not UUIDs).
	Usage        []map[string]any
	RecentErrors []map[string]any

	// ── Costs tab ── your OWN spend (interaction count + cost). Best-effort:
	// a usable own-cost figure may be absent, in which case the tab shows a
	// gentle empty state. The shared + admin cost view lives on /costs.
	CostInteractions int64
	CostAmount       float64
	CostCurrency     string
	CostNoPrice      bool // your calls were all on models with no price
	HasCost          bool

	// ── Recognition tab ── badges + milestone, byproduct of existing data.
	Signals    recognitionSignals
	Milestone  string
	Categories []BadgeCategory
	Warnings   []string

	// ── Looking for tab ── your recurring unmet searches (FR25).
	Suggestions []map[string]any

	// Page-level degradation notes (failed Profile reads). Per-panel reads show
	// their own empty state instead of crowding this list.
	Notes []string
}

// handleMe renders the caller's own self view as a tabbed page. It always
// renders 200; every source is best-effort and degrades to a Note or that
// panel's empty state. Each tab's data is gathered up front (matching how the
// agent-detail page does its meter read eagerly per render) and reuses the same
// read helpers the old standalone pages used.
func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	ctx := r.Context()

	page := MePage{
		basePage:    basePage{Title: "Me", Me: sess, Section: "me"},
		DisplayName: sess.Username,
	}

	// ── Profile ──────────────────────────────────────────────────────────────
	// Profile (FR8): display name + bio. Best-effort.
	if p, err := s.registryGetJSON(ctx, sess, "/v1/partners/"+url.PathEscape(sess.Username)+"/profile"); err == nil {
		page.DisplayName = firstNonEmpty(str(p["display_name"]), sess.Username)
		page.Bio = str(p["bio"])
	} else {
		page.Notes = append(page.Notes, "Your profile is unavailable right now.")
	}

	// The agents you run — your workspace agents, BY NAME (never a raw id). This
	// is the private/owned set (covers unpublished agents too). Hidden copies
	// (ADR-0095) drop from this list; they stay on the workspace agents view,
	// which is where the unhide affordance lives.
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/agents"); err == nil {
		for _, a := range listFromMap(resp, "agents") {
			if str(a["hidden_at"]) == "" {
				page.MyAgents = append(page.MyAgents, a)
			}
		}
	} else {
		page.Notes = append(page.Notes, "Your agents are unavailable right now.")
	}

	// Your presence — how others see you: your agents in the collective-wide
	// published listing. Filter the visible set to the ones you own; a hidden
	// agent isn't part of your presence (ADR-0095).
	if rows, err := s.registryListAll(ctx, sess, "/v1/agents"); err == nil {
		for _, a := range rows {
			if str(a["owner_username"]) == sess.Username && str(a["hidden_at"]) == "" {
				page.PublishedAgents = append(page.PublishedAgents, a)
			}
		}
	} else {
		page.Notes = append(page.Notes, "Your public presence is unavailable right now.")
	}

	// ── Activity ─────────────────────────────────────────────────────────────
	page.Usage, page.RecentErrors = s.gatherActivity(r, sess)

	// ── Costs ────────────────────────────────────────────────────────────────
	// Your OWN spend (interaction count + cost). Best-effort, caller-scoped.
	page.CostInteractions, page.CostAmount, page.CostCurrency, page.CostNoPrice, page.HasCost = s.gatherMyCost(r, sess)

	// ── Recognition ──────────────────────────────────────────────────────────
	page.Signals, page.Warnings = s.gatherRecognitionSignals(r, sess)
	page.Categories, page.Milestone = buildBadges(page.Signals)

	// ── Looking for ──────────────────────────────────────────────────────────
	var lookingNote string
	page.Suggestions, lookingNote = s.gatherSuggestions(r, sess)
	if lookingNote != "" {
		page.Notes = append(page.Notes, lookingNote)
	}

	s.render(w, "me.html", page)
}

// gatherMyCost computes the caller's OWN spend for the /me Costs tab — their
// interaction count + billed cost. It prefers the caller's row out of the meter's
// live distribution split (authoritative; the billed share after the configured
// method + per-key-source markups, ADR-0118), and otherwise falls back to the
// caller-scoped interaction count alone. Best-effort: a miss returns has=false and
// the tab shows its empty state. This is the personal mirror of the shared /costs
// view.
func (s *server) gatherMyCost(r *http.Request, sess *session) (interactions int64, amount float64, currency string, noPrice, has bool) {
	if dbody, dstatus, derr := s.meterCall(r.Context(), http.MethodGet, "/v1/usage/distribution", nil,
		svcclient.Identity{Bearer: sess.AccessToken}); derr == nil && dstatus == http.StatusOK {
		dist := decodeDistribution(dbody)
		currency = dist.Currency
		// Authoritative path: my own row in the split.
		for _, p := range dist.Partners {
			if str(p["partner_id"]) == sess.PartnerID {
				return int64FromAny(p["interactions"], 0), floatFromAny(p["cost"]), currency, noPriceSet(p["true_cost"], p["unpriced_calls"]), true
			}
		}
	}

	// Fallback: caller-scoped interaction count when there's no distribution row
	// (covers a missing endpoint). No per-interaction price to derive a cost, so
	// the amount stays zero rather than fabricated.
	q := url.Values{"partner": []string{sess.PartnerID}, "collective_id": []string{sess.CollectiveID}}
	body, status, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+q.Encode(), nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil || status != http.StatusOK {
		return 0, 0, currency, false, false
	}
	var total int64
	for _, row := range decodeResults(bytes.NewReader(body)) {
		total += int64FromAny(row["interaction_count"], 0)
	}
	return total, 0, currency, false, true
}

// The three standalone self-view pages folded into /me as tabs (Activity,
// Recognition, "Looking for"). Their old URLs stay alive as muscle-memory
// redirects that drop the visitor straight onto the matching tab via the hash.
func (s *server) handleActivityRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/me#activity", http.StatusFound)
}

func (s *server) handleRecognitionRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/me#recognition", http.StatusFound)
}

func (s *server) handleSuggestionsRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/me#looking-for", http.StatusFound)
}
