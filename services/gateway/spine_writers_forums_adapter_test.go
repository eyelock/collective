// spine_writers_forums_adapter_test.go — direct unit tests for
// spineWritersForumsAdapter, the thin composition-root glue between
// internal/spinewriters.ForumsWriter and internal/forums.Store. Only
// LoadDiscussionForPost and GetForum reshape their return value (narrowed to
// the single field spine_writers reads); the rest forward as-is. Uses the
// shared fakeForumStore (forums_fake_test.go).
package main

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
)

func TestSpineWritersForumsAdapter_LoadDiscussionForPost(t *testing.T) {
	fs := &fakeForumStore{postCtx: forums.DiscussionPostContext{ForumID: "f1"}}
	a := spineWritersForumsAdapter{store: fs}
	got, err := a.LoadDiscussionForPost(context.Background(), "c1", "d1")
	if err != nil {
		t.Fatalf("LoadDiscussionForPost() err = %v", err)
	}
	if got != "f1" {
		t.Errorf("LoadDiscussionForPost() = %q, want f1", got)
	}
}

func TestSpineWritersForumsAdapter_LoadDiscussionForPost_Error(t *testing.T) {
	wantErr := errors.New("boom")
	fs := &fakeForumStore{postCtxErr: wantErr}
	a := spineWritersForumsAdapter{store: fs}
	if _, err := a.LoadDiscussionForPost(context.Background(), "c1", "d1"); !errors.Is(err, wantErr) {
		t.Errorf("LoadDiscussionForPost() err = %v, want %v", err, wantErr)
	}
}

func TestSpineWritersForumsAdapter_NotifyTargets(t *testing.T) {
	fs := &fakeForumStore{notify: []string{"p1", "p2"}}
	a := spineWritersForumsAdapter{store: fs}
	got, err := a.NotifyTargets(context.Background(), "f1", "d1", "excluded")
	if err != nil {
		t.Fatalf("NotifyTargets() err = %v", err)
	}
	if len(got) != 2 || got[0] != "p1" || got[1] != "p2" {
		t.Errorf("NotifyTargets() = %v, want [p1 p2]", got)
	}
}

func TestSpineWritersForumsAdapter_MentionedPartnerIDs(t *testing.T) {
	fs := &fakeForumStore{mentioned: []string{"m1"}, drawIns: []string{"d1"}}
	a := spineWritersForumsAdapter{store: fs}
	notify, drawIns, err := a.MentionedPartnerIDs(context.Background(), "c1", []string{"alice"}, "author")
	if err != nil {
		t.Fatalf("MentionedPartnerIDs() err = %v", err)
	}
	if len(notify) != 1 || notify[0] != "m1" || len(drawIns) != 1 || drawIns[0] != "d1" {
		t.Errorf("MentionedPartnerIDs() = (%v, %v), want ([m1], [d1])", notify, drawIns)
	}
}

func TestSpineWritersForumsAdapter_PostMessage(t *testing.T) {
	fs := &fakeForumStore{}
	a := spineWritersForumsAdapter{store: fs}
	err := a.PostMessage(context.Background(), spinewriters.MessageInsert{
		MessageID:      "m1",
		CollectiveID:   "c1",
		DiscussionID:   "d1",
		AuthorPartner:  "p1",
		AuthorExternal: "ext1",
		Body:           "hi",
		ChainDepth:     0,
		OutboxID:       "ob1",
		AttributesJSON: []byte(`{"k":"v"}`),
	}, []byte(`{"payload":true}`))
	if err != nil {
		t.Fatalf("PostMessage() err = %v", err)
	}
	if len(fs.posted) != 1 {
		t.Fatalf("posted = %d, want 1", len(fs.posted))
	}
	got := fs.posted[0]
	if got.MessageID != "m1" || got.DiscussionID != "d1" || got.AuthorPartner != "p1" ||
		got.AuthorExternal != "ext1" || got.Body != "hi" || got.OutboxID != "ob1" ||
		string(got.AttributesJSON) != `{"k":"v"}` {
		t.Errorf("PostMessage forwarded incorrectly: %+v", got)
	}
	if len(fs.postedPayloads) != 1 || string(fs.postedPayloads[0]) != `{"payload":true}` {
		t.Errorf("postedPayloads = %v, want [{\"payload\":true}]", fs.postedPayloads)
	}
}

func TestSpineWritersForumsAdapter_AddDiscussionParticipants(t *testing.T) {
	fs := &fakeForumStore{}
	a := spineWritersForumsAdapter{store: fs}
	if err := a.AddDiscussionParticipants(context.Background(), "c1", "d1", []string{"p1"}, "addedBy"); err != nil {
		t.Fatalf("AddDiscussionParticipants() err = %v", err)
	}
}

func TestSpineWritersForumsAdapter_GetForum(t *testing.T) {
	fs := &fakeForumStore{forum: forums.ForumSummary{ID: "f1", CreatedBy: "owner-uuid"}}
	a := spineWritersForumsAdapter{store: fs}
	got, err := a.GetForum(context.Background(), "c1", "f1")
	if err != nil {
		t.Fatalf("GetForum() err = %v", err)
	}
	if got != "owner-uuid" {
		t.Errorf("GetForum() = %q, want owner-uuid", got)
	}
}

func TestSpineWritersForumsAdapter_GetForum_Error(t *testing.T) {
	wantErr := errors.New("boom")
	fs := &fakeForumStore{forumErr: wantErr}
	a := spineWritersForumsAdapter{store: fs}
	if _, err := a.GetForum(context.Background(), "c1", "f1"); !errors.Is(err, wantErr) {
		t.Errorf("GetForum() err = %v, want %v", err, wantErr)
	}
}

func TestSpineWritersForumsAdapter_CreateDiscussionShell(t *testing.T) {
	fs := &fakeForumStore{}
	a := spineWritersForumsAdapter{store: fs}
	err := a.CreateDiscussionShell(context.Background(), "c1", "f1", "d1", "topic", "startedBy", "extHandle", "slack", inbound.Origin{})
	if err != nil {
		t.Fatalf("CreateDiscussionShell() err = %v", err)
	}
	if fs.shells != 1 || fs.shellDiscussionID != "d1" || fs.shellTopic != "topic" ||
		fs.shellStartedBy != "startedBy" || fs.shellStartedByExternal != "extHandle" ||
		fs.shellStartedByExternalAdapter != "slack" {
		t.Errorf("CreateDiscussionShell forwarded incorrectly: %+v", fs)
	}
}

func TestSpineWritersForumsAdapter_SetDiscussionStatus(t *testing.T) {
	fs := &fakeForumStore{}
	a := spineWritersForumsAdapter{store: fs}
	if err := a.SetDiscussionStatus(context.Background(), "d1", "archived"); err != nil {
		t.Fatalf("SetDiscussionStatus() err = %v", err)
	}
	if fs.archivedStatus != "archived" {
		t.Errorf("archivedStatus = %q, want archived", fs.archivedStatus)
	}
}
