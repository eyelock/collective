package main

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

// errTest is a sentinel for fake store-layer failures in s3 handler tests.
var errTest = errors.New("test failure")

// s3Server is a fake S3-compatible endpoint (path-style). It serves a
// ListObjectsV2 XML listing, a single object's bytes, accepts a PUT, and a DELETE,
// so the SigV4 request-building + response-parsing paths run without a live bucket.
// It asserts the request is SigV4-signed (Authorization + x-amz-* present).
func s3Server(t *testing.T, store map[string][]byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKIA") {
			t.Errorf("missing/!sigv4 Authorization: %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Amz-Date") == "" || r.Header.Get("X-Amz-Content-Sha256") == "" {
			t.Errorf("missing x-amz signing headers")
		}
		// Path-style: /<bucket>/<key...>
		switch {
		case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
			res := listBucketResult{Contents: []listContent{
				{Key: "store/plan.pdf", Size: 2048},
				{Key: "store/notes.txt", Size: 12},
				{Key: "store/", Size: 0}, // folder marker — must be filtered
			}}
			b, _ := xml.Marshal(res)
			_, _ = w.Write(b)
		case r.Method == http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			store[r.URL.Path] = body
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete:
			delete(store, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet:
			b, ok := store[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(b)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
}

func testS3Backend(endpoint string, srv *httptest.Server) s3Backend {
	return newS3Backend(s3Creds{
		EndpointURL: endpoint, AccessKey: "AKIAEXAMPLE", SecretKey: "secret",
		Bucket: "my-bucket", Prefix: "store",
	}, srv.Client())
}

func TestS3Backend_CapsAreReadWrite(t *testing.T) {
	var b s3Backend
	caps := b.Caps()
	if !caps.CanList || !caps.CanGet || !caps.CanWrite {
		t.Fatalf("s3 must be full read-write at rung 1: %+v", caps)
	}
	if b.Type() != "s3" {
		t.Fatalf("type = %q", b.Type())
	}
}

func TestS3Backend_ListFiltersFolderMarkers(t *testing.T) {
	srv := s3Server(t, map[string][]byte{})
	defer srv.Close()
	b := testS3Backend(srv.URL, srv)
	items, err := b.List(context.Background(), StoreRef{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 files (folder marker filtered), got %d: %+v", len(items), items)
	}
	// Prefix is trimmed from the surfaced key/title.
	if items[0].Key != "plan.pdf" || items[0].SizeBytes != 2048 {
		t.Fatalf("item[0] = %+v", items[0])
	}
	if items[1].Key != "notes.txt" {
		t.Fatalf("item[1] = %+v", items[1])
	}
}

func TestS3Backend_PutThenGetRoundTrips(t *testing.T) {
	store := map[string][]byte{}
	srv := s3Server(t, store)
	defer srv.Close()
	b := testS3Backend(srv.URL, srv)

	meta, err := b.Put(context.Background(), StoreRef{}, "blueprint.txt",
		strings.NewReader("secret blueprint"), BackendItem{ContentType: "text/plain"})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if meta.SizeBytes != int64(len("secret blueprint")) {
		t.Fatalf("put meta size = %d", meta.SizeBytes)
	}
	// The object landed under the prefixed key (path-style /bucket/store/key).
	if _, ok := store["/my-bucket/store/blueprint.txt"]; !ok {
		t.Fatalf("put did not land at the prefixed key; store keys: %v", keysOf(store))
	}

	rc, gmeta, err := b.Get(context.Background(), StoreRef{}, "blueprint.txt")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = rc.Close() }()
	got, _ := io.ReadAll(rc)
	if string(got) != "secret blueprint" {
		t.Fatalf("round-trip content = %q", got)
	}
	if gmeta.ContentType != "text/plain" {
		t.Fatalf("get meta ct = %q", gmeta.ContentType)
	}
}

func TestS3Backend_GetMissingErrors(t *testing.T) {
	srv := s3Server(t, map[string][]byte{})
	defer srv.Close()
	b := testS3Backend(srv.URL, srv)
	if _, _, err := b.Get(context.Background(), StoreRef{}, "nope.txt"); err == nil {
		t.Fatal("get of a missing key must error")
	}
}

func TestS3Backend_Delete(t *testing.T) {
	store := map[string][]byte{"/my-bucket/store/x.txt": []byte("bye")}
	srv := s3Server(t, store)
	defer srv.Close()
	b := testS3Backend(srv.URL, srv)
	if err := b.Delete(context.Background(), StoreRef{}, "x.txt"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := store["/my-bucket/store/x.txt"]; ok {
		t.Fatal("object should be gone after delete")
	}
}

func TestS3Backend_NoPrefixUsesBucketRoot(t *testing.T) {
	store := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			store[r.URL.Path] = []byte("x")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	b := newS3Backend(s3Creds{EndpointURL: srv.URL, AccessKey: "AKIAX", SecretKey: "s", Bucket: "b"}, srv.Client())
	if _, err := b.Put(context.Background(), StoreRef{}, "top.txt", strings.NewReader("x"), BackendItem{}); err != nil {
		t.Fatalf("put: %v", err)
	}
	if _, ok := store["/b/top.txt"]; !ok {
		t.Fatalf("no-prefix put should land at /b/top.txt; got %v", keysOf(store))
	}
}

func TestS3Backend_EndpointRequired(t *testing.T) {
	b := newS3Backend(s3Creds{AccessKey: "AKIAX", SecretKey: "s", Bucket: "b"}, http.DefaultClient)
	if _, _, err := b.Get(context.Background(), StoreRef{}, "k"); err == nil {
		t.Fatal("empty endpoint_url must error")
	}
}

func TestSplitS3Container(t *testing.T) {
	cases := []struct {
		in             string
		bucket, prefix string
		ok             bool
	}{
		{"", "", "", false},
		{"only-bucket", "only-bucket", "", true},
		{"bucket/deep/prefix", "bucket", "deep/prefix", true},
		{"/bucket/p/", "bucket", "p", true},
	}
	for _, c := range cases {
		bkt, pfx, ok := splitS3Container(c.in)
		if bkt != c.bucket || pfx != c.prefix || ok != c.ok {
			t.Errorf("splitS3Container(%q) = (%q,%q,%v) want (%q,%q,%v)", c.in, bkt, pfx, ok, c.bucket, c.prefix, c.ok)
		}
	}
}

func TestS3EscapeQuery(t *testing.T) {
	if got := s3EscapeQuery("a b/c"); got != "a%20b%2Fc" {
		t.Fatalf("escape = %q", got)
	}
	if got := s3EscapePath("a b/c d"); got != "a%20b/c%20d" {
		t.Fatalf("escape path = %q", got)
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// --- registry handler tests: list + stream an s3 store end to end ------------

func s3StoreServer(t *testing.T, endpoint string) (*server, *fakeStoreStore) {
	t.Helper()
	st := &fakeStoreStore{
		storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "s3", Repo: "my-bucket/store"},
		s3creds: s3Creds{
			EndpointURL: endpoint, AccessKey: "AKIAEXAMPLE", SecretKey: "secret",
			Bucket: "my-bucket", Prefix: "store",
		},
	}
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		stores:      st,
		workspaces:  &fakeWorkspaceStore{isOwner: true},
	}, st
}

func TestHandleListItems_S3Backend(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1") // the fake bucket is on loopback
	srv := s3Server(t, map[string][]byte{})
	defer srv.Close()
	s, _ := s3StoreServer(t, srv.URL)
	rec := httptest.NewRecorder()
	s.handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("s3 list = %d (%s)", rec.Code, rec.Body.String())
	}
	// GET /v1/stores/{id}/items is a bare array (ADR-0139); backend rides the
	// X-Store-Backend header, not the body.
	if rec.Header().Get("X-Store-Backend") != "s3" || !strings.Contains(rec.Body.String(), "plan.pdf") {
		t.Fatalf("unexpected s3 listing: %s (X-Store-Backend=%q)", rec.Body.String(), rec.Header().Get("X-Store-Backend"))
	}
}

func TestHandleGetItemContent_S3Backend(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1") // the fake bucket is on loopback
	store := map[string][]byte{"/my-bucket/store/blueprint.txt": []byte("secret blueprint")}
	srv := s3Server(t, store)
	defer srv.Close()
	s, st := s3StoreServer(t, srv.URL)
	st.itemByID = storeItemRow{ID: "i1", StoreID: "s1", Kind: "file", BackendKey: "blueprint.txt"}
	st.itemStoreID = "s1"
	rec := httptest.NewRecorder()
	s.handleGetItemContent(rec, req(http.MethodGet, "/v1/items/i1/content", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("s3 content = %d (%s)", rec.Code, rec.Body.String())
	}
	if got, _ := io.ReadAll(rec.Body); string(got) != "secret blueprint" {
		t.Fatalf("streamed content = %q", got)
	}
}

func TestHandleCreateItem_S3UploadGoesToBucketNotDB(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1") // the fake bucket is on loopback
	store := map[string][]byte{}
	srv := s3Server(t, store)
	defer srv.Close()
	s, st := s3StoreServer(t, srv.URL)
	st.createItemID = "i9"

	// Multipart upload of a small file to the s3-backed store.
	body, ct := multipartFile(t, "hello.txt", "uploaded-bytes")
	r := req(http.MethodPost, "/v1/stores/s1/items", body, map[string]string{"id": "s1"})
	r.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	s.handleCreateItem(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("s3 upload = %d (%s)", rec.Code, rec.Body.String())
	}
	// The bytes landed in the bucket under the prefixed key.
	if got := store["/my-bucket/store/hello.txt"]; string(got) != "uploaded-bytes" {
		t.Fatalf("bytes not in bucket; store=%v", keysOf(store))
	}
}

func TestHandleCreateItem_S3IsWritable(t *testing.T) {
	// s3 must NOT be rejected by the read-only write-gate (unlike github-repo).
	s := &server{logger: discardLogger()}
	if !s.backendCanWrite("s3") {
		t.Fatal("s3 must be writable")
	}
	if !s.backendCanWrite("native") {
		t.Fatal("native must be writable")
	}
	if s.backendCanWrite("github-repo") {
		t.Fatal("github-repo must be read/reference only")
	}
}

func TestCreateStore_S3NeedsIntegration(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	rec := httptest.NewRecorder()
	body := `{"name":"bucket-store","backend":"s3"}` // missing partner_integration_id
	storeServer(&fakeStoreStore{}, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", body, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("incomplete s3 = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "partner_integration_id") {
		t.Fatalf("reason should mention the missing integration: %s", rec.Body.String())
	}
}

func TestCreateStore_S3Happy(t *testing.T) {
	ws := &fakeWorkspaceStore{resolveWsID: "w1", isOwner: true}
	st := &fakeStoreStore{createStoreID: "s9"}
	rec := httptest.NewRecorder()
	body := `{"name":"bucket-store","backend":"s3","partner_integration_id":"00000000-0000-0000-0000-000000000099","repo":"my-bucket/store"}`
	storeServer(st, ws).handleCreateStore(rec, req(http.MethodPost, "/v1/workspaces/acme/stores", body, map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("create s3 = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"backend":"s3"`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestValidBackend_S3(t *testing.T) {
	if !validBackend("s3") {
		t.Fatal("s3 must validate")
	}
	if _, ok := backendFor("s3"); ok {
		t.Fatal("s3 is constructed per-call with creds, not via backendFor")
	}
	if !externalWritable("s3") {
		t.Fatal("s3 must be externally writable")
	}
	if externalWritable("github-repo") {
		t.Fatal("github-repo is not writable")
	}
}

func TestHandleListItems_S3CredsErrorIsBadGateway(t *testing.T) {
	st := &fakeStoreStore{
		storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "s3"},
		s3err:     errTest,
	}
	s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c"}, stores: st, workspaces: &fakeWorkspaceStore{isOwner: true}}
	rec := httptest.NewRecorder()
	s.handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("s3 list creds error = %d, want 502 (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleGetItemContent_S3CredsErrorIsBadGateway(t *testing.T) {
	st := &fakeStoreStore{
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "s3"},
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "file", BackendKey: "k.txt"},
		itemStoreID: "s1",
		s3err:       errTest,
	}
	s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c"}, stores: st, workspaces: &fakeWorkspaceStore{isOwner: true}}
	rec := httptest.NewRecorder()
	s.handleGetItemContent(rec, req(http.MethodGet, "/v1/items/i1/content", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("s3 content creds error = %d, want 502 (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleCreateItem_S3PutFailureIsBadGateway(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1") // the fake bucket is on loopback
	// A bad endpoint makes the s3 Put fail at request time — the upload must 502,
	// not 500, and must not create a DB row.
	st := &fakeStoreStore{
		storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "s3"},
		s3creds:   s3Creds{EndpointURL: "http://127.0.0.1:1", AccessKey: "AKIAX", SecretKey: "s", Bucket: "b"},
	}
	s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c"}, stores: st, workspaces: &fakeWorkspaceStore{isOwner: true}}
	body, ct := multipartFile(t, "x.txt", "bytes")
	r := req(http.MethodPost, "/v1/stores/s1/items", body, map[string]string{"id": "s1"})
	r.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	s.handleCreateItem(rec, r)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("s3 put failure = %d, want 502 (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleDeleteItem_S3ObjectDeleteFailureIsBadGateway(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1") // the fake bucket is on loopback
	st := &fakeStoreStore{
		storeByID:   storeRow{ID: "s1", WorkspaceID: "w1", Backend: "s3"},
		itemByID:    storeItemRow{ID: "i1", StoreID: "s1", Kind: "file", BackendKey: "k.txt"},
		itemStoreID: "s1",
		s3creds:     s3Creds{EndpointURL: "http://127.0.0.1:1", AccessKey: "AKIAX", SecretKey: "s", Bucket: "b"},
	}
	s := &server{logger: discardLogger(), collectives: fakeResolver{id: "c"}, stores: st, workspaces: &fakeWorkspaceStore{isOwner: true}}
	rec := httptest.NewRecorder()
	s.handleDeleteItem(rec, req(http.MethodDelete, "/v1/items/i1", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("s3 object delete failure = %d, want 502 (%s)", rec.Code, rec.Body.String())
	}
}

// multipartFile builds a multipart/form-data body with one "file" field.
func multipartFile(t *testing.T, filename, content string) (body, contentType string) {
	t.Helper()
	var b strings.Builder
	boundary := "testboundary123"
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString(`Content-Disposition: form-data; name="file"; filename="` + filename + "\"\r\n")
	b.WriteString("Content-Type: text/plain\r\n\r\n")
	b.WriteString(content + "\r\n")
	b.WriteString("--" + boundary + "--\r\n")
	return b.String(), "multipart/form-data; boundary=" + boundary
}
