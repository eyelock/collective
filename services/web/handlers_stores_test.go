package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The library page renders my stores through the REAL template, with backend
// badge, item count, default marker, and the create form — no UUID shown.
func TestStoreList_RendersStoresAndForm(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[
		{"store_id":"s-uuid-1","name":"Renovation plans","backend":"native","is_default":true,"item_count":3},
		{"store_id":"s-uuid-2","name":"Repo store","backend":"github-repo","repo":"octocat/hello","item_count":0}
	]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK,
		`{"integrations":[{"id":"int-1","kind":"github","display_name":"My GitHub"}]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleStoreList(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores", "", map[string]string{"slug": "alice"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Renovation plans", "Repo store", "default", "GitHub repo", "octocat/hello", "Create a store", "My GitHub"} {
		if !strings.Contains(body, want) {
			t.Errorf("library page missing %q", want)
		}
	}
	// No raw store UUID leaks as visible text (it appears only inside hrefs).
	if strings.Contains(body, ">s-uuid-1<") {
		t.Errorf("store UUID must never be shown as visible text")
	}
}

// The github-repo create form offers a repo PICKER populated from the chosen
// integration's containers (the no-UUID, pick-by-name rule) — not a bare
// free-text input. The repo list is embedded server-side (the browser has no
// gateway auth) as colGhRepos, parallel to the integration <select>.
func TestStoreList_GithubRepoFieldIsPopulatedSelect(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK,
		`{"integrations":[{"id":"int-1","kind":"github","display_name":"My GitHub"}]}`)
	gw.on(http.MethodGet, "/v1/integrations/int-1/containers", http.StatusOK,
		`{"containers":[{"Ref":"octocat/hello-world","Name":"hello-world"}],"next_cursor":""}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleStoreList(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores", "", map[string]string{"slug": "alice"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	// The repo control is a <select name="repo">, not a bare text input.
	if !strings.Contains(body, `id="col-gh-repo" name="repo"`) {
		t.Errorf("github-repo form should render a repo <select>, got:\n%s", body)
	}
	// The integration's repo is embedded for the client to populate the select.
	if !strings.Contains(body, `"value":"octocat/hello-world"`) {
		t.Errorf("repo picker should be populated from the integration's containers")
	}
	// The integration must have triggered a server-side container fetch.
	if gw.lastTo(http.MethodGet, "/v1/integrations/int-1/containers") == nil {
		t.Errorf("expected a server-side container fetch for the github integration")
	}
}

// When the caller has no PERSONAL github integration (collective ones are
// intentionally ineligible — stores ride the owner's own credential), the
// empty-state says exactly that, naming "personal".
func TestStoreList_GithubEmptyStateMentionsPersonal(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleStoreList(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	if !strings.Contains(body, "personal GitHub integration") {
		t.Errorf("empty-state should name a *personal* GitHub integration, got:\n%s", body)
	}
}

func TestStoreDetail_RendersItemsAndUploadForm(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK,
		`{"stores":[{"store_id":"s1","name":"Store A","backend":"native","is_default":false}]}`)
	reg.on(http.MethodGet, "/v1/stores/s1/items", http.StatusOK, `{"items":[
		{"item_id":"i1","kind":"file","title":"Blueprint","size_bytes":2048,"created_at":"2026-06-05T12:00:00Z"},
		{"item_id":"i2","kind":"link","title":"Spec site","url":"https://example.com/spec","created_at":"2026-06-04T09:00:00Z"}
	]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStoreDetail(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores/s1", "", map[string]string{"slug": "alice", "id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Store A", "Blueprint", "Spec site", "https://example.com/spec", "Upload a file", "Add a link", "25 MB", "2026-06-05", "Rename this store"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page missing %q", want)
		}
	}
}

// A github-repo store is read/reference only — no upload/link/delete affordances.
func TestStoreDetail_GithubHidesWriteAffordances(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK,
		`{"stores":[{"store_id":"s1","name":"Repo store","backend":"github-repo","repo":"octocat/hello"}]}`)
	reg.on(http.MethodGet, "/v1/stores/s1/items", http.StatusOK,
		`{"items":[{"item_id":"i1","kind":"file","title":"README.md","size_bytes":100,"created_at":"2026-06-05T12:00:00Z"}],"backend":"github-repo"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStoreDetail(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores/s1", "", map[string]string{"slug": "alice", "id": "s1"}))
	body := rec.Body.String()
	if strings.Contains(body, "Upload a file") || strings.Contains(body, "Add a link") {
		t.Errorf("github-repo store must not show write affordances")
	}
	if !strings.Contains(body, "read/reference only") {
		t.Errorf("github-repo store should be labelled read/reference only")
	}
}

func TestStoreCreate_PostsToRegistryAndRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/alice/stores", http.StatusOK, `{"status":"ok","store_id":"s9"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStoreCreate(rec, ctxReq(http.MethodPost, "/workspaces/alice/stores", "name=New+store&backend=native", map[string]string{"slug": "alice"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303", rec.Code)
	}
	if c := reg.lastTo(http.MethodPost, "/v1/workspaces/alice/stores"); c == nil {
		t.Fatalf("expected POST to registry stores")
	} else if !strings.Contains(string(c.body), "New store") {
		t.Errorf("create body missing name: %s", c.body)
	}
}

func TestStoreCreate_S3ForwardsBucketAndIntegration(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/alice/stores", http.StatusOK, `{"status":"ok","store_id":"s9","backend":"s3"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	form := "name=Bucket+store&backend=s3&partner_integration_id=int-7&bucket=my-bucket&prefix=2026/plans"
	s.handleStoreCreate(rec, ctxReq(http.MethodPost, "/workspaces/alice/stores", form, map[string]string{"slug": "alice"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d, want 303", rec.Code)
	}
	c := reg.lastTo(http.MethodPost, "/v1/workspaces/alice/stores")
	if c == nil {
		t.Fatal("expected POST to registry stores")
	}
	// The bucket + prefix are folded into the "repo" container; the integration rides along.
	for _, want := range []string{`"backend":"s3"`, `"partner_integration_id":"int-7"`, `"repo":"my-bucket/2026/plans"`} {
		if !strings.Contains(string(c.body), want) {
			t.Errorf("s3 create body missing %q: %s", want, c.body)
		}
	}
}

// The library page offers the s3 backend option + s3 integrations picked by name.
func TestStoreList_OffersS3BackendAndIntegrations(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[
		{"store_id":"s3-1","name":"Bucket store","backend":"s3","repo":"my-bucket/plans","item_count":2}
	]}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK,
		`{"integrations":[{"id":"int-s3","kind":"s3","display_name":"My MinIO"},`+
			`{"id":"int-gh","kind":"github","display_name":"My GitHub"}]}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleStoreList(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	for _, want := range []string{"S3 bucket", "my-bucket/plans", "My MinIO", `value="s3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("library page missing %q", want)
		}
	}
}

func TestS3Container_Web(t *testing.T) {
	cases := []struct{ bucket, prefix, want string }{
		{"my-bucket", "", "my-bucket"},
		{"my-bucket", "2026/plans", "my-bucket/2026/plans"},
		{"", "prefix", ""}, // no bucket → no container
		{" my-bucket ", " a/ ", "my-bucket/a"},
	}
	for _, c := range cases {
		if got := s3Container(c.bucket, c.prefix); got != c.want {
			t.Errorf("s3Container(%q,%q) = %q want %q", c.bucket, c.prefix, got, c.want)
		}
	}
}

func TestStoreItemDelete_SurfacesRemovedReferences(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodDelete, "/v1/items/i1", http.StatusOK, `{"status":"ok","removed_references":2}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStoreItemDelete(rec, ctxReq(http.MethodPost, "/workspaces/alice/stores/s1/items/i1/delete", "",
		map[string]string{"slug": "alice", "id": "s1", "item": "i1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "2+reference") && !strings.Contains(loc, "2%20reference") {
		t.Errorf("delete redirect should surface the removed-reference count, got %q", loc)
	}
}

func TestStoreItemDownload_LinkRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/items/i2", http.StatusOK, `{"item_id":"i2","kind":"link","url":"https://example.com/spec"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStoreItemDownload(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores/s1/items/i2/download", "",
		map[string]string{"slug": "alice", "id": "s1", "item": "i2"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("link download code=%d, want 303 redirect", rec.Code)
	}
	if rec.Header().Get("Location") != "https://example.com/spec" {
		t.Errorf("link should redirect to its URL, got %q", rec.Header().Get("Location"))
	}
}

func TestStoreRename_PostsAndRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPatch, "/v1/stores/s1", http.StatusOK, `{"status":"ok","name":"New"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleStoreRename(rec, ctxReq(http.MethodPost, "/workspaces/alice/stores/s1/rename", "name=New",
		map[string]string{"slug": "alice", "id": "s1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d", rec.Code)
	}
	if c := reg.lastTo(http.MethodPatch, "/v1/stores/s1"); c == nil || !strings.Contains(string(c.body), "New") {
		t.Errorf("rename should PATCH the store with the new name")
	}
}

func TestStoreDelete_PostsAndRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodDelete, "/v1/stores/s1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleStoreDelete(rec, ctxReq(http.MethodPost, "/workspaces/alice/stores/s1/delete", "",
		map[string]string{"slug": "alice", "id": "s1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d", rec.Code)
	}
	if reg.lastTo(http.MethodDelete, "/v1/stores/s1") == nil {
		t.Errorf("delete should DELETE the store")
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "/workspaces/alice/stores") {
		t.Errorf("delete should redirect back to the library, got %q", loc)
	}
}

func TestStoreItemCreate_LinkPostsAndRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/stores/s1/items", http.StatusOK, `{"status":"ok","item_id":"i1"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleStoreItemCreate(rec, ctxReq(http.MethodPost, "/workspaces/alice/stores/s1/items",
		"kind=link&title=Spec&url=https://example.com/spec", map[string]string{"slug": "alice", "id": "s1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code=%d", rec.Code)
	}
	c := reg.lastTo(http.MethodPost, "/v1/stores/s1/items")
	if c == nil || !strings.Contains(string(c.body), "https://example.com/spec") {
		t.Errorf("link create should POST the URL as JSON")
	}
}

func TestStoreItemCreate_FileUploadsMultipart(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/stores/s1/items", http.StatusOK, `{"status":"ok","item_id":"i1"}`)
	s := newTestServer(t, reg, nil, nil)

	// Build a real multipart body with a file part.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("title", "Blueprint")
	part, _ := mw.CreateFormFile("file", "blueprint.txt")
	_, _ = part.Write([]byte("the store contents"))
	_ = mw.Close()

	r := ctxReq(http.MethodPost, "/workspaces/alice/stores/s1/items", "", map[string]string{"slug": "alice", "id": "s1"})
	r.Body = io.NopCloser(&buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())

	rec := httptest.NewRecorder()
	s.handleStoreItemCreate(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("upload code=%d (%s)", rec.Code, rec.Header().Get("Location"))
	}
	c := reg.lastTo(http.MethodPost, "/v1/stores/s1/items")
	if c == nil {
		t.Fatalf("upload should POST to the registry items endpoint")
	}
	if !strings.Contains(string(c.body), "the store contents") {
		t.Errorf("the uploaded bytes should be forwarded in the multipart body")
	}
}

func TestStoreItemDownload_FileStreams(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/items/i1", http.StatusOK,
		`{"item_id":"i1","kind":"file","title":"Blueprint","backend_key":"blueprint.txt","content_type":"text/plain"}`)
	reg.on(http.MethodGet, "/v1/items/i1/content", http.StatusOK, "the store contents")
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStoreItemDownload(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores/s1/items/i1/download", "",
		map[string]string{"slug": "alice", "id": "s1", "item": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("file download code=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "the store contents") {
		t.Errorf("file content should stream through")
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "blueprint.txt") {
		t.Errorf("download should name the file, got %q", cd)
	}
}
