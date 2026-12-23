package forums

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/discussion"
)

// fakeAdapterStore is a minimal AdapterStore for adapter unit tests.
type fakeAdapterStore struct {
	forums               []ForumSummary
	postCtx              DiscussionPostContext
	postCtxErr           error
	startErr             error
	postErr              error
	statusErr            error
	started              *DiscussionInsert
	posted               []MessageInsert
	archivedDiscussionID string
	archivedStatus       string
}

func (f *fakeAdapterStore) ListForums(_ context.Context, _ string) ([]ForumSummary, error) {
	return f.forums, nil
}
func (f *fakeAdapterStore) LoadDiscussionForPost(_ context.Context, _, _ string) (DiscussionPostContext, error) {
	return f.postCtx, f.postCtxErr
}
func (f *fakeAdapterStore) NotifyTargets(_ context.Context, _, _, _ string) ([]string, error) {
	return nil, nil
}
func (f *fakeAdapterStore) MentionedPartnerIDs(_ context.Context, _ string, _ []string, _ string) ([]string, []string, error) {
	return nil, nil, nil
}
func (f *fakeAdapterStore) AddDiscussionParticipants(_ context.Context, _, _ string, _ []string, _ string) error {
	return nil
}
func (f *fakeAdapterStore) StartDiscussion(_ context.Context, d DiscussionInsert, _ []byte) error {
	f.started = &d
	return f.startErr
}
func (f *fakeAdapterStore) PostMessage(_ context.Context, m MessageInsert, _ []byte) error {
	f.posted = append(f.posted, m)
	return f.postErr
}
func (f *fakeAdapterStore) SetDiscussionStatus(_ context.Context, id, status string) error {
	f.archivedDiscussionID = id
	f.archivedStatus = status
	return f.statusErr
}

func newAdapter(s AdapterStore) *Adapter {
	return &Adapter{Store: s}
}

// --- Type ---

func TestForumAdapter_Type(t *testing.T) {
	if got := newAdapter(&fakeAdapterStore{}).Type(); got != "forum" {
		t.Errorf("Type() = %q, want forum", got)
	}
}

// --- StartIngress ---

func TestForumAdapter_StartIngress_Noop(t *testing.T) {
	err := newAdapter(&fakeAdapterStore{}).StartIngress(context.Background(), nil)
	if err != nil {
		t.Errorf("StartIngress() = %v, want nil", err)
	}
}

// --- Unsupported verbs ---

func TestForumAdapter_EditMessage_Unsupported(t *testing.T) {
	_, err := newAdapter(&fakeAdapterStore{}).EditMessage(context.Background(), discussion.EditMessageRequest{})
	if !errors.Is(err, discussion.ErrUnsupported) {
		t.Errorf("EditMessage() err = %v, want ErrUnsupported", err)
	}
}

func TestForumAdapter_DeleteMessage_Unsupported(t *testing.T) {
	err := newAdapter(&fakeAdapterStore{}).DeleteMessage(context.Background(), discussion.DeleteMessageRequest{})
	if !errors.Is(err, discussion.ErrUnsupported) {
		t.Errorf("DeleteMessage() err = %v, want ErrUnsupported", err)
	}
}

// --- ListContainers ---

func TestForumAdapter_ListContainers(t *testing.T) {
	fs := &fakeAdapterStore{forums: []ForumSummary{
		{ID: "f1", Name: "General", IsPrivate: false},
		{ID: "f2", Name: "Secret", IsPrivate: true},
		{ID: "f3", Name: "General Ops", IsPrivate: false},
	}}
	a := newAdapter(fs)

	t.Run("no filter returns all", func(t *testing.T) {
		resp, err := a.ListContainers(context.Background(), contract.ListContainersRequest{CollectiveID: "c1"})
		if err != nil || len(resp.Containers) != 3 {
			t.Fatalf("got %d containers, err=%v", len(resp.Containers), err)
		}
	})
	t.Run("NameFilter is case-insensitive substring", func(t *testing.T) {
		resp, _ := a.ListContainers(context.Background(), contract.ListContainersRequest{CollectiveID: "c1", NameFilter: "general"})
		if len(resp.Containers) != 2 {
			t.Errorf("got %d, want 2", len(resp.Containers))
		}
	})
	t.Run("Visibility=public excludes private", func(t *testing.T) {
		resp, _ := a.ListContainers(context.Background(), contract.ListContainersRequest{CollectiveID: "c1", Visibility: "public"})
		for _, c := range resp.Containers {
			if c.Visibility != "public" {
				t.Errorf("expected public only, got %q", c.Visibility)
			}
		}
		if len(resp.Containers) != 2 {
			t.Errorf("got %d, want 2", len(resp.Containers))
		}
	})
	t.Run("container Adapter field is forum", func(t *testing.T) {
		resp, _ := a.ListContainers(context.Background(), contract.ListContainersRequest{CollectiveID: "c1"})
		for _, c := range resp.Containers {
			if c.Adapter != "forum" {
				t.Errorf("Adapter = %q, want forum", c.Adapter)
			}
		}
	})
}

// --- OpenThread ---

func TestForumAdapter_OpenThread_RequiresContainerRef(t *testing.T) {
	_, err := newAdapter(&fakeAdapterStore{}).OpenThread(context.Background(), discussion.OpenThreadRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
	})
	if err == nil {
		t.Error("expected error without ContainerRef")
	}
}

func TestForumAdapter_OpenThread_Success(t *testing.T) {
	fs := &fakeAdapterStore{}
	a := newAdapter(fs)
	extRef, err := a.OpenThread(context.Background(), discussion.OpenThreadRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		Topic:        "test topic",
		Body:         "first message",
		ContainerRef: &contract.Container{Adapter: "forum", Ref: "f1"},
	})
	if err != nil {
		t.Fatalf("OpenThread() err = %v", err)
	}
	if extRef.Adapter != "forum" {
		t.Errorf("Adapter = %q, want forum", extRef.Adapter)
	}
	if extRef.ThreadRef == "" || extRef.MessageRef == "" {
		t.Error("ThreadRef and MessageRef must be non-empty")
	}
	if fs.started == nil {
		t.Fatal("StartDiscussion was not called")
	}
	if fs.started.ForumID != "f1" || fs.started.Topic != "test topic" || fs.started.StartedBy != "p1" {
		t.Errorf("StartDiscussion args wrong: %+v", fs.started)
	}
	if fs.started.DiscussionID != extRef.ThreadRef {
		t.Errorf("discussionID mismatch: started=%q extRef=%q", fs.started.DiscussionID, extRef.ThreadRef)
	}
}

func TestForumAdapter_OpenThread_StoreError(t *testing.T) {
	fs := &fakeAdapterStore{startErr: errors.New("db down")}
	_, err := newAdapter(fs).OpenThread(context.Background(), discussion.OpenThreadRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		ContainerRef: &contract.Container{Ref: "f1"},
	})
	if err == nil {
		t.Error("expected error from store")
	}
}

// --- PostMessage ---

func TestForumAdapter_PostMessage_Success(t *testing.T) {
	fs := &fakeAdapterStore{postCtx: DiscussionPostContext{ForumID: "f1", Status: "open"}}
	a := newAdapter(fs)
	extRef, err := a.PostMessage(context.Background(), discussion.PostMessageRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		Body:         "hello",
		ExternalRef:  contract.ExternalRef{Adapter: "forum", ThreadRef: "d1"},
	})
	if err != nil {
		t.Fatalf("PostMessage() err = %v", err)
	}
	if extRef.Adapter != "forum" || extRef.ThreadRef != "d1" || extRef.MessageRef == "" {
		t.Errorf("ExternalRef = %+v", extRef)
	}
	if len(fs.posted) != 1 || fs.posted[0].AuthorPartner != "p1" || fs.posted[0].DiscussionID != "d1" {
		t.Errorf("PostMessage args wrong: %+v", fs.posted)
	}
}

func TestForumAdapter_PostMessage_StoreLoadError(t *testing.T) {
	fs := &fakeAdapterStore{postCtxErr: errors.New("not found")}
	_, err := newAdapter(fs).PostMessage(context.Background(), discussion.PostMessageRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		Body:         "hello",
		ExternalRef:  contract.ExternalRef{Adapter: "forum", ThreadRef: "d1"},
	})
	if err == nil {
		t.Error("expected error from store")
	}
}

// --- ArchiveThread ---

func TestForumAdapter_ArchiveThread(t *testing.T) {
	fs := &fakeAdapterStore{}
	err := newAdapter(fs).ArchiveThread(context.Background(), discussion.ArchiveThreadRequest{
		ExternalRef: contract.ExternalRef{Adapter: "forum", ThreadRef: "d1"},
	})
	if err != nil {
		t.Fatalf("ArchiveThread() err = %v", err)
	}
	if fs.archivedDiscussionID != "d1" || fs.archivedStatus != "archived" {
		t.Errorf("SetDiscussionStatus called with id=%q status=%q", fs.archivedDiscussionID, fs.archivedStatus)
	}
}
