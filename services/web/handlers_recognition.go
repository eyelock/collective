// Recognition badges — Phase 3 #5 (FR52).
//
//	GET /recognition  — a Partner's recognition badges across three categories
//	    (Capability, Community, Builder) plus an overall milestone. Recognition
//	    is a byproduct of existing data (ADR-0041): every badge is computed from
//	    signals that already exist. Signals with no data source yet — multi-
//	    domain skills, mentorship, Builder artifacts — are shown as "not yet
//	    tracked" rather than faked, and light up automatically when their data
//	    lands.
//
// Sources: registry marketplace.json (published agents), gateway
// /v1/me/recognition (answered questions, reviews, onboarding level), meter
// /v1/usage?group_by=owner (interactions the Partner's agents served).
package main

import (
	"bytes"
	"net/http"
	"net/url"
	"strconv"

	"github.com/eyelock/collective/libs/svcclient"
)

// plural renders "1 agent" / "2 agents" for a badge detail string.
func plural(n int64, noun string) string {
	s := strconv.FormatInt(n, 10) + " " + noun
	if n != 1 {
		s += "s"
	}
	return s
}

// recognitionSignals are the raw, already-tracked inputs to the badge framework.
type recognitionSignals struct {
	PublishedAgents     int64
	AnsweredQuestions   int64
	ReviewsParticipated int64
	ReviewsResolved     int64
	InteractionsServed  int64
	OnboardingLevel     int64
}

// Badge is one recognition badge. Tracked=false means there's no data source
// yet (the PRD forbids inventing tracking for recognition) — the template
// renders it muted as "not yet tracked".
type Badge struct {
	Name    string
	Detail  string
	Tier    string // "Bronze" | "Silver" | "Gold" | "" (none yet)
	Earned  bool
	Tracked bool
}

// BadgeCategory groups badges under one of the three FR52 headings.
type BadgeCategory struct {
	Name   string
	Badges []Badge
}

// tieredBadge builds a tracked, tier-graded badge from a count and three
// ascending thresholds. Below bronze it's tracked-but-unearned.
func tieredBadge(name, detail string, n, bronze, silver, gold int64) Badge {
	b := Badge{Name: name, Detail: detail, Tracked: true}
	switch {
	case n >= gold:
		b.Tier, b.Earned = "Gold", true
	case n >= silver:
		b.Tier, b.Earned = "Silver", true
	case n >= bronze:
		b.Tier, b.Earned = "Bronze", true
	}
	return b
}

// untracked builds a placeholder badge for a signal with no data source yet.
func untracked(name, detail string) Badge {
	return Badge{Name: name, Detail: detail, Tracked: false}
}

// milestoneLabels maps onboarding progression (0–3) to a milestone name.
var milestoneLabels = []string{"Getting started", "Workspace founder", "Agent author", "Published Partner"}

func milestoneFor(level int64) string {
	if level < 0 {
		level = 0
	}
	if int(level) >= len(milestoneLabels) {
		level = int64(len(milestoneLabels) - 1)
	}
	return milestoneLabels[level]
}

// buildBadges turns raw signals into the three categories + a milestone label.
// Pure — unit-tested without any service calls. This is the FR52 catalogue;
// each tracked badge cites a real signal, each untracked one names what it's
// waiting on (kept in sync with ADR-0041).
func buildBadges(sig recognitionSignals) (categories []BadgeCategory, milestone string) {
	capability := BadgeCategory{Name: "Capability", Badges: []Badge{
		tieredBadge("Published agents", plural(sig.PublishedAgents, "agent")+" published", sig.PublishedAgents, 1, 3, 10),
		untracked("Multi-domain skills", "needs a domain tag on agents"),
	}}
	community := BadgeCategory{Name: "Community", Badges: []Badge{
		tieredBadge("Questions answered", plural(sig.AnsweredQuestions, "question")+" answered", sig.AnsweredQuestions, 1, 5, 25),
		tieredBadge("Review participant", plural(sig.ReviewsParticipated, "review")+" joined", sig.ReviewsParticipated, 1, 5, 15),
		untracked("Most helpful / mentor", "needs a helpfulness or mentorship signal"),
	}}
	builder := BadgeCategory{Name: "Builder", Badges: []Badge{
		untracked("Contributed templates & guides", "needs contributed-artifact tracking"),
	}}
	return []BadgeCategory{capability, community, builder}, milestoneFor(sig.OnboardingLevel)
}

// gatherRecognitionSignals fans out to the three read sources, degrading
// gracefully: a failed source leaves its signals at zero and adds a warning,
// so the page still renders what it can.
func (s *server) gatherRecognitionSignals(r *http.Request, sess *session) (recognitionSignals, []string) {
	var sig recognitionSignals
	var warnings []string

	// Published agents — registry marketplace.
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/partners/"+sess.Username+"/marketplace.json"); err == nil {
		sig.PublishedAgents = int64(len(listFromMap(resp, "plugins")))
	} else {
		warnings = append(warnings, "published-agents lookup failed: "+err.Error())
	}

	// Answered questions, reviews, onboarding level — gateway.
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/me/recognition"); err == nil {
		sig.AnsweredQuestions = int64FromAny(resp["answered_questions"], 0)
		sig.ReviewsParticipated = int64FromAny(resp["reviews_participated"], 0)
		sig.ReviewsResolved = int64FromAny(resp["reviews_resolved"], 0)
		sig.OnboardingLevel = int64FromAny(resp["onboarding_level"], 0)
	} else {
		warnings = append(warnings, "recognition signals lookup failed: "+err.Error())
	}

	// Interactions the Partner's agents served — meter, owner rollup.
	q := url.Values{}
	q.Set("group_by", "owner")
	if body, status, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+q.Encode(), nil, svcclient.Identity{Bearer: sess.AccessToken}); err == nil && status == http.StatusOK {
		for _, row := range decodeResults(bytes.NewReader(body)) {
			if row["owner_username"] == sess.Username {
				sig.InteractionsServed += int64FromAny(row["interaction_count"], 0)
			}
		}
	} else {
		warnings = append(warnings, "interactions-served lookup unavailable")
	}

	return sig, warnings
}
