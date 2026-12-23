package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTieredBadge(t *testing.T) {
	cases := []struct {
		n          int64
		wantTier   string
		wantEarned bool
	}{
		{0, "", false},
		{1, "Bronze", true},
		{4, "Bronze", true},
		{5, "Silver", true},
		{24, "Silver", true},
		{25, "Gold", true},
		{100, "Gold", true},
	}
	for _, c := range cases {
		b := tieredBadge("Questions answered", "x", c.n, 1, 5, 25)
		if b.Tier != c.wantTier || b.Earned != c.wantEarned || !b.Tracked {
			t.Errorf("n=%d → tier=%q earned=%v tracked=%v, want %q/%v/true", c.n, b.Tier, b.Earned, b.Tracked, c.wantTier, c.wantEarned)
		}
	}
}

func TestMilestoneFor(t *testing.T) {
	cases := map[int64]string{
		-1: "Getting started",
		0:  "Getting started",
		1:  "Workspace founder",
		2:  "Agent author",
		3:  "Published Partner",
		9:  "Published Partner", // clamps above the top level
	}
	for level, want := range cases {
		if got := milestoneFor(level); got != want {
			t.Errorf("milestoneFor(%d) = %q, want %q", level, got, want)
		}
	}
}

func TestBuildBadges(t *testing.T) {
	cats, milestone := buildBadges(recognitionSignals{
		PublishedAgents:     3,
		AnsweredQuestions:   6,
		ReviewsParticipated: 0,
		OnboardingLevel:     2,
	})
	if milestone != "Agent author" {
		t.Fatalf("milestone = %q", milestone)
	}
	if len(cats) != 3 {
		t.Fatalf("want 3 categories, got %d", len(cats))
	}
	// Capability/Published agents at 3 → Silver, earned.
	pub := cats[0].Badges[0]
	if pub.Name != "Published agents" || pub.Tier != "Silver" || !pub.Earned {
		t.Errorf("published badge = %+v", pub)
	}
	// Community/Review participant at 0 → tracked but unearned.
	rev := cats[1].Badges[1]
	if !rev.Tracked || rev.Earned {
		t.Errorf("review badge should be tracked+unearned: %+v", rev)
	}
	// Builder is entirely untracked for now.
	for _, b := range cats[2].Badges {
		if b.Tracked {
			t.Errorf("builder badge unexpectedly tracked: %+v", b)
		}
	}
}

func TestPlural(t *testing.T) {
	for in, want := range map[int64]string{0: "0 agents", 1: "1 agent", 2: "2 agents"} {
		if got := plural(in, "agent"); got != want {
			t.Errorf("plural(%d) = %q, want %q", in, got, want)
		}
	}
}

// Recognition folded into the /me self view (Recognition tab). The badge
// framework (signals → categories + milestone) is exercised through /me now,
// since the standalone /recognition handler was retired.
func TestRecognitionTabOnMe(t *testing.T) {
	t.Run("composes signals into badges + milestone", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/partners/"+tUser+"/marketplace.json", http.StatusOK, `{"plugins":[{"name":"x"},{"name":"y"}]}`)
		gw := newFake().on(http.MethodGet, "/v1/me/recognition", http.StatusOK, `{"onboarding_level":3,"answered_questions":6,"reviews_participated":2,"reviews_resolved":1}`)
		meter := newFake().on(http.MethodGet, "/v1/usage", http.StatusOK, `{"group_by":"owner","results":[{"owner_username":"alice","interaction_count":42}]}`)
		s := newTestServer(t, reg, gw, meter)
		rec := httptest.NewRecorder()
		s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, want := range []string{"Published Partner", "42 interactions served", "Silver", "Not yet tracked"} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
	})
	t.Run("degrades gracefully when a source fails", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/me/recognition", http.StatusInternalServerError, "down")
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "recognition signals lookup failed") {
			t.Fatalf("expected warning, body=%s", rec.Body.String())
		}
	})
}
