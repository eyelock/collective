package main

import (
	"strings"
	"testing"
	"time"
)

func TestCleanAnnotation(t *testing.T) {
	if got, err := cleanAnnotation("  hi  "); err != nil || got != "hi" {
		t.Errorf("cleanAnnotation trim = %q, %v", got, err)
	}
	if _, err := cleanAnnotation(strings.Repeat("x", maxAnnotationLen+1)); err == nil {
		t.Error("expected over-long annotation rejected")
	}
	if got, _ := cleanAnnotation(""); got != "" {
		t.Errorf("empty annotation should be allowed, got %q", got)
	}
}

func TestCanNominate(t *testing.T) {
	if ok, _ := canNominate(tierAssociate, edgeStatusActive); !ok {
		t.Error("active associate should be nominatable")
	}
	if ok, _ := canNominate("contractor", edgeStatusActive); ok {
		t.Error("non-associate should not be nominatable")
	}
	if ok, _ := canNominate(tierAssociate, edgeStatusRemoved); ok {
		t.Error("removed edge should not be nominatable")
	}
}

func TestValidateCard(t *testing.T) {
	if _, err := validateCard("  ", nil, "", ""); err == nil {
		t.Error("blank name should fail")
	}
	if _, err := validateCard(strings.Repeat("x", maxCardNameLen+1), nil, "", ""); err == nil {
		t.Error("over-long name should fail")
	}
	in, err := validateCard("  Dev the florist  ", []string{" floristry ", "floristry"}, " dev@x.io ", "  solid  ")
	if err != nil {
		t.Fatalf("valid card rejected: %v", err)
	}
	if in.Name != "Dev the florist" || len(in.Skills) != 1 ||
		in.Contact != "dev@x.io" || in.Annotation != "solid" {
		t.Errorf("card not normalised: %+v", in)
	}
	if _, err := validateCard("ok", nil, "", strings.Repeat("x", maxCardAnnotationLen+1)); err == nil {
		t.Error("over-long annotation should fail")
	}
}

func TestCanBringOnBoard(t *testing.T) {
	if ok, _ := canBringOnBoard(cardStatusActive); !ok {
		t.Error("active card should be bring-on-board-able")
	}
	if ok, _ := canBringOnBoard(cardStatusConverted); ok {
		t.Error("converted card should not be brought on board again")
	}
	if ok, _ := canBringOnBoard(cardStatusArchived); ok {
		t.Error("archived card should not be brought on board")
	}
}

func TestValidateShareLevel(t *testing.T) {
	if got, _ := validateShareLevel(""); got != "bounded" {
		t.Errorf("empty should default to bounded, got %q", got)
	}
	for _, lv := range []string{"full", "bounded"} {
		if got, err := validateShareLevel(lv); err != nil || got != lv {
			t.Errorf("level %q rejected: %v", lv, err)
		}
	}
	if _, err := validateShareLevel("denied"); err == nil {
		t.Error("denied is not a share level")
	}
}

func TestValidateAvailability(t *testing.T) {
	if got, _ := validateAvailability(""); got != "unavailable" {
		t.Errorf("empty should default unavailable, got %q", got)
	}
	for _, a := range []string{"available", "limited", "unavailable"} {
		if got, err := validateAvailability(a); err != nil || got != a {
			t.Errorf("availability %q rejected: %v", a, err)
		}
	}
	if _, err := validateAvailability("maybe"); err == nil {
		t.Error("invalid availability should fail")
	}
}

func TestCleanSkills(t *testing.T) {
	got, err := cleanSkills([]string{" Go ", "go", "", "Rust", "rust"})
	if err != nil {
		t.Fatalf("cleanSkills: %v", err)
	}
	if len(got) != 2 || got[0] != "Go" || got[1] != "Rust" {
		t.Errorf("dedupe/trim failed: %v", got)
	}
	if _, err := cleanSkills([]string{strings.Repeat("x", maxSkillLen+1)}); err == nil {
		t.Error("over-long skill should fail")
	}
	many := make([]string, maxSkills+1)
	for i := range many {
		many[i] = "skill" + itoa(i)
	}
	if _, err := cleanSkills(many); err == nil {
		t.Error("too many skills should fail")
	}
}

func TestValidateProfile(t *testing.T) {
	if _, _, _, _, err := validateProfile("available", []string{"Go"}, "me@x.io", "hi"); err != nil {
		t.Errorf("valid profile rejected: %v", err)
	}
	if _, _, _, _, err := validateProfile("bogus", nil, "", ""); err == nil {
		t.Error("bad availability should fail")
	}
	if _, _, _, _, err := validateProfile("available", nil, strings.Repeat("x", maxContactLen+1), ""); err == nil {
		t.Error("over-long contact should fail")
	}
	if _, _, _, _, err := validateProfile("available", nil, "", strings.Repeat("x", maxBioLen+1)); err == nil {
		t.Error("over-long bio should fail")
	}
	// cleanSkills error path (a too-long skill)
	if _, _, _, _, err := validateProfile("available", []string{strings.Repeat("x", maxSkillLen+1)}, "", ""); err == nil {
		t.Error("over-long skill in validateProfile should fail")
	}
}

func TestValidateMessageBody(t *testing.T) {
	if _, err := validateMessageBody("   "); err == nil {
		t.Error("blank message should fail")
	}
	if _, err := validateMessageBody(strings.Repeat("x", maxMessageLen+1)); err == nil {
		t.Error("over-long message should fail")
	}
	if got, err := validateMessageBody("  hello  "); err != nil || got != "hello" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestIsEdgeParticipant(t *testing.T) {
	e := networkEdge{IntroducerID: "i", MemberID: "m"}
	if !isEdgeParticipant(e, "i") || !isEdgeParticipant(e, "m") {
		t.Error("both parties should be participants")
	}
	if isEdgeParticipant(e, "x") {
		t.Error("outsider should not be a participant")
	}
}

func TestCleanRationale(t *testing.T) {
	if _, err := cleanRationale(strings.Repeat("x", maxRationaleLen+1)); err == nil {
		t.Error("over-long rationale should fail")
	}
	if got, _ := cleanRationale("  why  "); got != "why" {
		t.Errorf("got %q", got)
	}
}

func TestCanResolveNomination(t *testing.T) {
	if ok, _ := canResolveNomination(nominationPending); !ok {
		t.Error("pending should be resolvable")
	}
	if ok, _ := canResolveNomination(nominationApproved); ok {
		t.Error("approved should not be re-resolvable")
	}
}

func TestInviteTokenRoundTrip(t *testing.T) {
	raw, hash, err := generateInviteToken()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if raw == "" || hash == "" || raw == hash {
		t.Fatalf("raw/hash look wrong: raw=%q hash=%q", raw, hash)
	}
	if hashInviteToken(raw) != hash {
		t.Error("hashInviteToken not deterministic vs generator")
	}
	raw2, _, _ := generateInviteToken()
	if raw2 == raw {
		t.Error("two tokens collided — not random")
	}
}

func TestValidateBringOnBoard(t *testing.T) {
	// ADR-0077: an invite is struck FROM a card; only associates are invited.
	if err := validateBringOnBoard(""); err == nil {
		t.Error("empty card id should fail")
	}
	if err := validateBringOnBoard("  "); err == nil {
		t.Error("blank card id should fail")
	}
	if err := validateBringOnBoard("card-1"); err != nil {
		t.Errorf("valid card id rejected: %v", err)
	}
}

func TestValidateInviteeUsername(t *testing.T) {
	cases := []struct {
		name, user string
		wantErr    bool
	}{
		{"ok lower", "dana", false},
		{"ok with digits + dash", "dana-99_x", false},
		{"empty", "", true},
		{"uppercase rejected", "Dana", true},
		{"spaces rejected", "da na", true},
		{"too long", strings.Repeat("u", maxUsernameLen+1), true},
		// ADR-0134: the reserved collective-workspace slug is not a valid username.
		{"reserved collective slug rejected", reservedCollectiveSlug, true},
	}
	for _, c := range cases {
		err := validateInviteeUsername(c.user)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err=%v wantErr=%v", c.name, err, c.wantErr)
		}
	}
}

func TestCanAcceptInvite(t *testing.T) {
	now := time.Now()
	if ok, _, _ := canAcceptInvite(inviteStatusPending, now.Add(time.Hour), now); !ok {
		t.Error("pending + future should be acceptable")
	}
	if ok, _, _ := canAcceptInvite(inviteStatusAccepted, now.Add(time.Hour), now); ok {
		t.Error("already-accepted should not be acceptable")
	}
	ok, expired, _ := canAcceptInvite(inviteStatusPending, now.Add(-time.Hour), now)
	if ok || !expired {
		t.Errorf("past expiry should be not-ok + expired, got ok=%v expired=%v", ok, expired)
	}
}
