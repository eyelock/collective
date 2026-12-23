package githubdiscussions

import (
	"context"
	"net/http"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
)

// multiGQLSrv builds a fake GraphQL server dispatching on query keywords,
// returning canned GraphQL data responses. Uses dispatchGQL from client_test.go.
func multiGQLSrv(t *testing.T, responses map[string]any) *Client {
	t.Helper()
	handlers := make(map[string]http.HandlerFunc, len(responses))
	for key, val := range responses {
		val := val // capture
		handlers[key] = func(w http.ResponseWriter, _ *http.Request) { gqlResp(w, val) }
	}
	return newTestClient(gqlSrv(t, dispatchGQL(t, handlers)))
}

// --- ListContainers ----------------------------------------------------------

func TestAdapter_ListContainers_WithRepoFilter(t *testing.T) {
	client := multiGQLSrv(t, map[string]any{
		"ListCategories": map[string]any{
			"repository": map[string]any{
				"discussionCategories": map[string]any{
					"nodes": []map[string]any{
						{"id": "DIC_1", "name": "General"},
					},
				},
			},
		},
	})
	a := NewAdapter(client)
	resp, err := a.ListContainers(context.Background(), contract.ListContainersRequest{NameFilter: "acme/platform"})
	if err != nil {
		t.Fatalf("ListContainers err = %v", err)
	}
	if len(resp.Containers) != 1 || resp.Containers[0].Ref != "acme/platform#DIC_1" {
		t.Errorf("containers = %+v", resp.Containers)
	}
}

func TestAdapter_ListContainers_NoFilter_Empty(t *testing.T) {
	a := NewAdapter(newTestClient(gqlSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("should not call GraphQL with no filter")
	})))
	resp, err := a.ListContainers(context.Background(), contract.ListContainersRequest{})
	if err != nil || len(resp.Containers) != 0 {
		t.Errorf("expected empty response, got err=%v containers=%v", err, resp.Containers)
	}
}

// --- OpenThread --------------------------------------------------------------

func TestAdapter_OpenThread(t *testing.T) {
	client := multiGQLSrv(t, map[string]any{
		"RepoID": map[string]any{"repository": map[string]any{"id": "R_kgABC"}},
		"CreateDiscussion": map[string]any{
			"createDiscussion": map[string]any{
				"discussion": map[string]any{"id": "D_kwABC", "number": 7},
			},
		},
	})
	a := NewAdapter(client)
	ref, err := a.OpenThread(context.Background(), disc.OpenThreadRequest{
		ContainerRef: &contract.Container{Ref: "acme/platform#DIC_1"},
		Topic:        "New topic",
		Body:         "Body text",
	})
	if err != nil {
		t.Fatalf("OpenThread err = %v", err)
	}
	if ref.ThreadRef != "acme/platform/7" {
		t.Errorf("ThreadRef = %q, want acme/platform/7", ref.ThreadRef)
	}
	if ref.MessageRef != "discussion:D_kwABC" {
		t.Errorf("MessageRef = %q, want discussion:D_kwABC", ref.MessageRef)
	}
}

func TestAdapter_OpenThread_NilContainer_ErrUnsupported(t *testing.T) {
	a := NewAdapter(newTestClient(gqlSrv(t, func(w http.ResponseWriter, _ *http.Request) {})))
	_, err := a.OpenThread(context.Background(), disc.OpenThreadRequest{ContainerRef: nil})
	if err != disc.ErrUnsupported {
		t.Errorf("expected ErrUnsupported, got %v", err)
	}
}

// --- PostMessage -------------------------------------------------------------

func TestAdapter_PostMessage(t *testing.T) {
	client := multiGQLSrv(t, map[string]any{
		"DiscussionID": map[string]any{"repository": map[string]any{"discussion": map[string]any{"id": "D_kwXYZ"}}},
		"AddComment":   map[string]any{"addDiscussionComment": map[string]any{"comment": map[string]any{"id": "DC_kwABC"}}},
	})
	a := NewAdapter(client)
	ref, err := a.PostMessage(context.Background(), disc.PostMessageRequest{
		Body:        "Hello!",
		ExternalRef: contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "acme/platform/3"},
	})
	if err != nil {
		t.Fatalf("PostMessage err = %v", err)
	}
	if ref.MessageRef != "comment:DC_kwABC" {
		t.Errorf("MessageRef = %q, want comment:DC_kwABC", ref.MessageRef)
	}
}

// --- EditMessage -------------------------------------------------------------

func TestAdapter_EditMessage_Comment(t *testing.T) {
	client := multiGQLSrv(t, map[string]any{
		"UpdateComment": map[string]any{"updateDiscussionComment": map[string]any{"comment": map[string]any{"id": "DC_kwABC"}}},
	})
	a := NewAdapter(client)
	_, err := a.EditMessage(context.Background(), disc.EditMessageRequest{
		NewBody:     "Updated",
		ExternalRef: contract.ExternalRef{ThreadRef: "acme/platform/3", MessageRef: "comment:DC_kwABC"},
	})
	if err != nil {
		t.Fatalf("EditMessage err = %v", err)
	}
}

func TestAdapter_EditMessage_DiscussionBody(t *testing.T) {
	client := multiGQLSrv(t, map[string]any{
		"UpdateDiscussion": map[string]any{"updateDiscussion": map[string]any{"discussion": map[string]any{"id": "D_kwABC"}}},
	})
	a := NewAdapter(client)
	_, err := a.EditMessage(context.Background(), disc.EditMessageRequest{
		NewBody:     "New body",
		ExternalRef: contract.ExternalRef{ThreadRef: "acme/platform/3", MessageRef: "discussion:D_kwABC"},
	})
	if err != nil {
		t.Fatalf("EditMessage (discussion body) err = %v", err)
	}
}

// --- DeleteMessage -----------------------------------------------------------

func TestAdapter_DeleteMessage_Comment(t *testing.T) {
	client := multiGQLSrv(t, map[string]any{
		"DeleteComment": map[string]any{"deleteDiscussionComment": map[string]any{"clientMutationId": nil}},
	})
	a := NewAdapter(client)
	err := a.DeleteMessage(context.Background(), disc.DeleteMessageRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "acme/platform/3", MessageRef: "comment:DC_kwABC"},
	})
	if err != nil {
		t.Fatalf("DeleteMessage err = %v", err)
	}
}

func TestAdapter_DeleteMessage_DiscussionBody_ErrUnsupported(t *testing.T) {
	a := NewAdapter(newTestClient(gqlSrv(t, func(w http.ResponseWriter, _ *http.Request) {})))
	err := a.DeleteMessage(context.Background(), disc.DeleteMessageRequest{
		ExternalRef: contract.ExternalRef{MessageRef: "discussion:D_kwABC"},
	})
	if err != disc.ErrUnsupported {
		t.Errorf("expected ErrUnsupported, got %v", err)
	}
}

// --- ArchiveThread -----------------------------------------------------------

func TestAdapter_ArchiveThread(t *testing.T) {
	client := multiGQLSrv(t, map[string]any{
		"DiscussionID":    map[string]any{"repository": map[string]any{"discussion": map[string]any{"id": "D_kwXYZ"}}},
		"CloseDiscussion": map[string]any{"closeDiscussion": map[string]any{"discussion": map[string]any{"number": 3}}},
	})
	a := NewAdapter(client)
	err := a.ArchiveThread(context.Background(), disc.ArchiveThreadRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "acme/platform/3"},
	})
	if err != nil {
		t.Fatalf("ArchiveThread err = %v", err)
	}
}
