package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// userMD is minimal .md content with the required audience tag.
const userMD = "<!-- audience: user -->\n# doc\n"

func TestHelpDocsAllowlist(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"README.md", "_sidebar.md", "_sidebar.help.md"} {
		content := userMD
		if f == "_sidebar.md" || f == "_sidebar.help.md" {
			content = "# " + f // shell files — no audience tag needed
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, sub := range []string{"guides", "tutorial", "protocol", "concepts", "planning", "architecture", "runbooks"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
		content := userMD
		if sub == "planning" || sub == "architecture" || sub == "runbooks" {
			content = "# doc" // internal paths — audience tag irrelevant, path gate fires first
		}
		if err := os.WriteFile(filepath.Join(dir, sub, "doc.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := helpDocsHandler(dir)

	get := func(p string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec.Code
	}

	// User-facing slices with audience: user serve correctly.
	for _, p := range []string{"/README.md", "/guides/doc.md", "/tutorial/doc.md", "/protocol/doc.md", "/concepts/doc.md"} {
		if got := get(p); got != http.StatusOK {
			t.Errorf("%s = %d, want 200", p, got)
		}
	}
	// Internal slices are not reachable through Help.
	for _, p := range []string{"/planning/doc.md", "/architecture/doc.md", "/runbooks/doc.md", "/planning/", "/.."} {
		if got := get(p); got != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", p, got)
		}
	}
	// The sidebar swaps to the user-facing version when present.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_sidebar.md", nil))
	if rec.Body.String() != "# _sidebar.help.md" {
		t.Errorf("sidebar body = %q, want the help sidebar", rec.Body.String())
	}
}

func TestHelpAudienceGate(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "guides"), 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, "guides", name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("user.md", "<!-- audience: user -->\n# user page\n")
	write("operator.md", "<!-- audience: operator -->\n# operator page\n")
	write("untagged.md", "# no tag\n")
	write("empty.md", "")

	h := helpDocsHandler(dir)
	get := func(p string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec.Code
	}

	if got := get("/guides/user.md"); got != http.StatusOK {
		t.Errorf("user.md = %d, want 200", got)
	}
	// Operator and untagged pages must fail closed.
	for _, p := range []string{"/guides/operator.md", "/guides/untagged.md", "/guides/empty.md"} {
		if got := get(p); got != http.StatusNotFound {
			t.Errorf("%s = %d, want 404 (fail-closed)", p, got)
		}
	}
}

// TestHelpAudienceTagsCoverage walks every .md file in the paths that
// helpDocsHandler embeds and asserts that each carries a valid audience tag.
// A missing tag is the failure mode this test is designed to catch — new pages
// that forget the tag are blocked by the handler but invisible until this test
// runs.
func TestHelpAudienceTagsCoverage(t *testing.T) {
	docsDir := filepath.Join("..", "..", "docs")
	if _, err := os.Stat(docsDir); os.IsNotExist(err) {
		t.Skip("docs directory not found — skipping corpus check")
	}

	validAudiences := map[string]bool{
		"user": true, "operator": true, "contributor": true,
	}

	var bad []string
	check := func(path string) {
		rel, _ := filepath.Rel(docsDir, path)
		a := parseAudience(docsDir, rel)
		if !validAudiences[a] {
			bad = append(bad, rel+" (got: \""+a+"\")")
		}
	}

	// Root welcome page.
	check(filepath.Join(docsDir, "README.md"))

	// All embedded directory trees.
	for _, dir := range []string{"guides", "tutorial", "protocol", "concepts"} {
		root := filepath.Join(docsDir, dir)
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(info.Name(), ".md") {
				return nil
			}
			check(path)
			return nil
		})
	}

	if len(bad) > 0 {
		t.Errorf("%d page(s) missing <!-- audience: user|operator|contributor --> on line 1 — "+
			"add the tag or move the file outside the embedded paths:\n  %s",
			len(bad), strings.Join(bad, "\n  "))
	}
}

func TestHelpFolderWithoutIndexHasNoListing(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"guides/page.md", "guides/sub/page.md", "tutorial/index.html"} {
		path := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(userMD), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := helpDocsHandler(dir)
	get := func(p string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec
	}

	// The root has no index page here either.
	for _, p := range []string{"/", "/guides/", "/guides/sub/", "/guides/sub"} {
		rec := get(p)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "page.md") {
			t.Errorf("%s = %d, body %q: want 404 and no listing", p, rec.Code, rec.Body.String())
		}
	}
	if got := get("/tutorial/").Code; got != http.StatusOK {
		t.Errorf("/tutorial/ = %d, want 200 (folder with an index page)", got)
	}
}
