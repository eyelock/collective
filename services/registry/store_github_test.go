package main

import (
	"context"
	"errors"
	"io"
	"testing"
)

// fakeGithubContents exercises the github-repo backend seam without live GitHub —
// the ADR-0079 obligation: prove the read/reference capability set with a fake.
type fakeGithubContents struct {
	entries  []githubEntry
	listErr  error
	fileBody []byte
	fileMeta githubEntry
	fileErr  error
}

func (f fakeGithubContents) ListPath(_ context.Context, _, _ string) ([]githubEntry, error) {
	return f.entries, f.listErr
}

func (f fakeGithubContents) GetFile(_ context.Context, _, path string) ([]byte, githubEntry, error) {
	if f.fileErr != nil {
		return nil, githubEntry{}, f.fileErr
	}
	return f.fileBody, f.fileMeta, nil
}

func TestGithubRepoBackend_CapsAreReadReference(t *testing.T) {
	b := githubRepoBackend{client: fakeGithubContents{}}
	caps := b.Caps()
	if !caps.CanList || !caps.CanGet {
		t.Fatalf("github-repo must be readable: %+v", caps)
	}
	if caps.CanWrite {
		t.Fatalf("github-repo must be read/reference only at rung 1, got CanWrite=true")
	}
	if b.Type() != "github-repo" {
		t.Fatalf("type = %q", b.Type())
	}
}

func TestGithubRepoBackend_ListFiltersDirs(t *testing.T) {
	b := githubRepoBackend{client: fakeGithubContents{entries: []githubEntry{
		{Path: "README.md", Name: "README.md", Type: "file", Size: 12},
		{Path: "docs", Name: "docs", Type: "dir"},
		{Path: "spec.pdf", Name: "spec.pdf", Type: "file", Size: 2048},
	}}}
	items, err := b.List(context.Background(), StoreRef{Repo: "acme/specs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 files (dir filtered), got %d", len(items))
	}
	if items[0].Key != "README.md" || items[1].SizeBytes != 2048 {
		t.Fatalf("unexpected items: %+v", items)
	}
}

func TestGithubRepoBackend_GetStreamsContent(t *testing.T) {
	b := githubRepoBackend{client: fakeGithubContents{
		fileBody: []byte("hello store"),
		fileMeta: githubEntry{Path: "a.txt", Name: "a.txt", Type: "file", Size: 11},
	}}
	rc, meta, err := b.Get(context.Background(), StoreRef{Repo: "acme/specs"}, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	got, _ := io.ReadAll(rc)
	if string(got) != "hello store" {
		t.Fatalf("content = %q", got)
	}
	if meta.Title != "a.txt" {
		t.Fatalf("meta = %+v", meta)
	}
}

func TestGithubRepoBackend_WriteRejected(t *testing.T) {
	b := githubRepoBackend{client: fakeGithubContents{}}
	if _, err := b.Put(context.Background(), StoreRef{}, "x", nil, BackendItem{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Put should be ErrUnsupported, got %v", err)
	}
	if err := b.Delete(context.Background(), StoreRef{}, "x"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Delete should be ErrUnsupported, got %v", err)
	}
}

func TestNativeBackend_Caps(t *testing.T) {
	caps := nativeBackend{}.Caps()
	if !caps.CanList || !caps.CanGet || !caps.CanWrite {
		t.Fatalf("native must be read-write: %+v", caps)
	}
}

func TestBackendFor(t *testing.T) {
	if _, ok := backendFor("native"); !ok {
		t.Fatal("native must resolve")
	}
	if _, ok := backendFor("github-repo"); ok {
		t.Fatal("github-repo is constructed per-call with creds, not via backendFor")
	}
	if !validBackend("native") || !validBackend("github-repo") {
		t.Fatal("both rung-1 backends must validate")
	}
	if validBackend("onedrive") {
		t.Fatal("onedrive is a future rung, not yet valid")
	}
}
