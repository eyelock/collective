package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHelpRequestPaths drives the help routes over HTTP, so the router's own
// path handling is part of what is checked.
func TestHelpRequestPaths(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "docs")
	const hidden = "not for help"
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "README.md"), userMD)
	write(filepath.Join(dir, "guides", "user.md"), userMD)
	write(filepath.Join(dir, "guides", "operator.md"), "<!-- audience: operator -->\n"+hidden)
	write(filepath.Join(dir, "architecture", "tagged.md"), userMD+hidden)
	write(filepath.Join(dir, "architecture", "diagram.txt"), hidden)
	// A tagged page beside the docs directory, and a link to it from inside.
	write(filepath.Join(base, "outside.md"), userMD+hidden)
	if err := os.Symlink(filepath.Join("..", "..", "outside.md"), filepath.Join(dir, "guides", "link.md")); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer((&server{}).routes(dir))
	defer ts.Close()
	client := ts.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	get := func(p string) (int, string) {
		t.Helper()
		res, err := client.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		var b strings.Builder
		if _, err := io.Copy(&b, res.Body); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, b.String()
	}

	for _, p := range []string{"/help/README.md", "/help/guides/user.md", "/help/guides/%75ser.md"} {
		if code, _ := get(p); code != http.StatusOK {
			t.Errorf("%s = %d, want 200", p, code)
		}
	}

	for _, p := range []string{
		"/help/guides/%2e%2e/architecture/diagram.txt",
		"/help/guides/%2e%2e/architecture/tagged.md",
		"/help/guides/..%2farchitecture/diagram.txt",
		"/help/guides/%2E%2E%2Farchitecture%2Fdiagram.txt",
		"/help/guides/%2e%2e/architecture/",
		"/help/guides/operator.md/%2e",
		"/help/guides/operator.md%2f.",
		"/help/guides/operator.md/",
		"/help/guides/operator.md",
		"/help/guides/%2e%2e/%2e%2e/outside.md",
		"/help/guides/%2f%2fuser.md",
		"/help/%2fguides/user.md",
		"/help/guides/link.md",
	} {
		code, body := get(p)
		if code == http.StatusOK || strings.Contains(body, hidden) {
			t.Errorf("%s = %d, body %q: want no content", p, code, body)
		}
	}
}
