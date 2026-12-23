package githubdiscussions

import (
	"testing"
)

// --- ParseContainerRef -------------------------------------------------------

func TestParseContainerRef_OK(t *testing.T) {
	owner, repo, catID, err := ParseContainerRef("acme/platform#DIC_kwABC")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if owner != "acme" || repo != "platform" || catID != "DIC_kwABC" {
		t.Errorf("got owner=%q repo=%q catID=%q", owner, repo, catID)
	}
}

func TestParseContainerRef_MissingCategory(t *testing.T) {
	_, _, _, err := ParseContainerRef("acme/platform")
	if err == nil {
		t.Error("expected error for missing category")
	}
}

func TestParseContainerRef_MissingRepo(t *testing.T) {
	_, _, _, err := ParseContainerRef("acme#DIC_kwABC")
	if err == nil {
		t.Error("expected error for missing slash in repo ref")
	}
}

// --- ParseThreadRef ----------------------------------------------------------

func TestParseThreadRef_OK(t *testing.T) {
	owner, repo, number, err := ParseThreadRef("acme/platform/42")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if owner != "acme" || repo != "platform" || number != 42 {
		t.Errorf("got owner=%q repo=%q number=%d", owner, repo, number)
	}
}

func TestParseThreadRef_BadNumber(t *testing.T) {
	_, _, _, err := ParseThreadRef("acme/platform/notanumber")
	if err == nil {
		t.Error("expected error for non-numeric number")
	}
}

func TestParseThreadRef_TooFewParts(t *testing.T) {
	_, _, _, err := ParseThreadRef("acme/platform")
	if err == nil {
		t.Error("expected error for missing number segment")
	}
}

// --- ParseMessageRef ---------------------------------------------------------

func TestParseMessageRef_Comment(t *testing.T) {
	nodeID, isComment, err := ParseMessageRef("comment:DC_kwABC")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !isComment || nodeID != "DC_kwABC" {
		t.Errorf("got nodeID=%q isComment=%v", nodeID, isComment)
	}
}

func TestParseMessageRef_Discussion(t *testing.T) {
	nodeID, isComment, err := ParseMessageRef("discussion:D_kwABC")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if isComment || nodeID != "D_kwABC" {
		t.Errorf("got nodeID=%q isComment=%v", nodeID, isComment)
	}
}

func TestParseMessageRef_Invalid(t *testing.T) {
	_, _, err := ParseMessageRef("nocolon")
	if err == nil {
		t.Error("expected error for invalid ref format")
	}
}

// --- ThreadRef / CommentMessageRef / DiscussionMessageRef --------------------

func TestThreadRef_RoundTrip(t *testing.T) {
	ref := ThreadRef("acme", "platform", 7)
	owner, repo, number, err := ParseThreadRef(ref)
	if err != nil || owner != "acme" || repo != "platform" || number != 7 {
		t.Errorf("round-trip failed: ref=%q err=%v owner=%q repo=%q number=%d", ref, err, owner, repo, number)
	}
}

func TestCommentMessageRef_RoundTrip(t *testing.T) {
	ref := CommentMessageRef("DC_kwABC")
	nodeID, isComment, err := ParseMessageRef(ref)
	if err != nil || !isComment || nodeID != "DC_kwABC" {
		t.Errorf("round-trip failed: ref=%q err=%v isComment=%v nodeID=%q", ref, err, isComment, nodeID)
	}
}

func TestDiscussionMessageRef_RoundTrip(t *testing.T) {
	ref := DiscussionMessageRef("D_kwABC")
	nodeID, isComment, err := ParseMessageRef(ref)
	if err != nil || isComment || nodeID != "D_kwABC" {
		t.Errorf("round-trip failed: ref=%q err=%v isComment=%v nodeID=%q", ref, err, isComment, nodeID)
	}
}
