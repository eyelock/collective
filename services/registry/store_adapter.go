// Store backends — the adapter seam for the Store spine (ADR-0079).
//
// A StoreBackend governs where a store's file bytes live and which operations
// the backend supports. Rung-1 backends:
//
//   - native:      zero-setup default. Bytes live in store_items as workspace-
//     encrypted BYTEA (ADR-0062 substrate: libs/skills + workspace_keys).
//     Read-write.
//   - github-repo: the partner's own repository (ADR-0070 credentials). Bytes live
//     in the repo; the platform reads/references, it does not warehouse.
//     Read/reference only at rung 1 (CanWrite=false).
//
// Future rungs (OneDrive, Google Drive, Deliverables) slot in as new StoreBackend
// implementations with their own Caps(); nothing in this contract changes.
package main

import (
	"context"
	"errors"
	"io"
)

// ErrUnsupported is returned by a backend for a capability it does not implement
// (e.g. Put on a read-only github-repo at rung 1). The API layer checks Caps()
// before dispatch, so this is the belt-and-braces guard, not the primary gate.
var ErrUnsupported = errors.New("store: operation not supported by this backend")

// BackendCaps declares which operations a backend actually implements. The API
// rejects a write to a read-only backend up front rather than discovering it at
// dispatch time.
type BackendCaps struct {
	CanList  bool
	CanGet   bool
	CanWrite bool // put + delete
}

// StoreRef is the backend-meaningful handle for one store: its workspace (the
// encryption scope for native), and the github-repo coordinates when present.
type StoreRef struct {
	StoreID     string
	WorkspaceID string // native: encryption scope (ADR-0062)
	Repo        string // github-repo: "{owner}/{repo}"
}

// BackendItem is the backend's view of a file item — enough to list/reference it.
type BackendItem struct {
	Key         string // adapter-meaningful (native: filename; github-repo: repo path)
	Title       string
	ContentType string
	SizeBytes   int64
}

// StoreBackend is the seam every store backend satisfies.
type StoreBackend interface {
	Type() string
	Caps() BackendCaps

	// List returns the file items the backend knows about for the store.
	List(ctx context.Context, ref StoreRef) ([]BackendItem, error)
	// Get streams one item's content. The caller closes the reader.
	Get(ctx context.Context, ref StoreRef, key string) (io.ReadCloser, BackendItem, error)
	// Put writes content. ErrUnsupported if !Caps().CanWrite.
	Put(ctx context.Context, ref StoreRef, key string, r io.Reader, meta BackendItem) (BackendItem, error)
	// Delete removes content. ErrUnsupported if !Caps().CanWrite.
	Delete(ctx context.Context, ref StoreRef, key string) error
}

// maxItemBytes is the per-item size cap for the native backend (~25 MB). The bytes
// land in an encrypted BYTEA column in Postgres, so the cap keeps a single item
// from bloating a row / the workspace archive (ADR-0079 portability property).
const maxItemBytes = 25 << 20

// backendFor returns the StoreBackend for a store's backend slug. native is the
// DB-backed encrypted store; github-repo and s3 are constructed per-call with the
// store's resolved credentials (see githubRepoBackend / s3Backend), so they are not
// returned here.
func backendFor(slug string) (StoreBackend, bool) {
	switch slug {
	case "native":
		return nativeBackend{}, true
	default:
		return nil, false
	}
}

// validBackend reports whether slug is a backend the platform implements. Kept in
// lock-step with the stores.backend CHECK constraint.
func validBackend(slug string) bool {
	return slug == "native" || slug == "github-repo" || slug == "s3"
}

// externalWritable reports whether a backend slug names an external backend that
// accepts writes (uploads/deletes brokered through to the backing system). native
// is handled inline (not "external"); github-repo is read/reference only; s3 is the
// first external backend with CanWrite=true. The create-item handler uses this to
// route a file upload to the right path without a per-slug switch sprinkled around.
func externalWritable(slug string) bool {
	return slug == "s3"
}
