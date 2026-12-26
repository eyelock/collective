// The in-app Help site (/help/) serves the docsify build from docs/ — but ONLY
// the user-facing slices. The repo's docs tree also carries planning documents,
// ADRs, operator runbooks, and contributor walkthroughs; none of that is for
// Partners, and on a hosted deployment the Help button must not be a window into
// the platform's internal monologue.
//
// Two gates stand between a request and a file:
//
// A request must first name a file in canonical form (no ".", ".." or empty
// segments), so that both gates judge the same file the file server opens.
//
//  1. Path allowlist (helpAllowed) — categorically-internal paths such as
//     architecture/, runbooks/, and feature-reference/ never pass
//     regardless of any tag.
//
//  2. Audience check (parseAudience) — every .md content file in an allowed
//     path must carry <!-- audience: user --> on its first line. Missing or
//     wrong audience fails closed: the page returns 404 in /help even when the
//     full docsify site (make docs) shows it. Docsify renders HTML comments as
//     invisible, so the tag does not appear in the browser.
//
// Shell control files (_sidebar.md, _navbar.md) are exempt from the audience
// check — they carry no Partner-facing narrative.
//
// The public docs site (GitHub Pages) publishes exactly this set, built by
// tools/build-help-site.sh with the same two gates: change both together.
package main

import (
	"bufio"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// helpAllowed reports whether the requested path may be served at all.
// Allowlist, not blocklist: new internal directories stay private by default.
func helpAllowed(p string) bool {
	p = strings.TrimPrefix(p, "/")
	switch p {
	case "", "index.html", "api-explorer.html", "README.md", "_navbar.md", "_sidebar.md":
		return true
	}
	for _, prefix := range []string{"guides/", "tutorial/", "protocol/", "concepts/"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// helpIsShell returns true for docsify control files that are served without
// an audience check — they carry no Partner-facing narrative content.
func helpIsShell(p string) bool {
	switch strings.TrimPrefix(p, "/") {
	case "_sidebar.md", "_navbar.md", "_sidebar.help.md", "_navbar.help.md":
		return true
	}
	return false
}

// parseAudience reads the first line of the .md file name under docsDir (a
// symbolic link may not lead out of it) and extracts the audience
// label from an HTML comment of the form:
//
//	<!-- audience: X -->
//
// Returns "" if the file is unreadable or the tag is absent. Valid labels are
// "user", "operator", and "contributor".
func parseAudience(docsDir, name string) string {
	f, err := os.OpenInRoot(docsDir, name)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return ""
	}
	line := strings.TrimSpace(sc.Text())
	const pfx, sfx = "<!-- audience: ", " -->"
	if strings.HasPrefix(line, pfx) && strings.HasSuffix(line, sfx) {
		return line[len(pfx) : len(line)-len(sfx)]
	}
	return ""
}

// helpDocsHandler wraps the docs file server with the two-gate filter and swaps
// the sidebar for the user-facing _sidebar.help.md when it exists, so in-app
// navigation matches what is actually reachable.
func helpDocsHandler(docsDir string) http.Handler {
	root := http.Dir(docsDir)
	files := http.FileServer(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		// A trailing slash is how a directory is asked for.
		name := strings.TrimSuffix(p, "/")
		if (p != "" && !fs.ValidPath(name)) || !helpAllowed(p) {
			http.NotFound(w, r)
			return
		}
		// A folder is served only through its index page, never as a file listing.
		// Looked up through the same root the file server reads.
		if isDir, ok := helpStat(root, name); ok && isDir {
			if isDir, ok := helpStat(root, path.Join(name, "index.html")); !ok || isDir {
				http.NotFound(w, r)
				return
			}
		}
		if p == "_sidebar.md" {
			if user := filepath.Join(docsDir, "_sidebar.help.md"); fileExists(user) {
				http.ServeFile(w, r, user)
				return
			}
		}
		if p == "_navbar.md" {
			if user := filepath.Join(docsDir, "_navbar.help.md"); fileExists(user) {
				http.ServeFile(w, r, user)
				return
			}
		}
		// Gate 2: .md content files must declare audience: user.
		// Shell control files are exempt; everything else fails closed.
		if strings.HasSuffix(p, ".md") && !helpIsShell(p) {
			if parseAudience(docsDir, p) != "user" {
				http.NotFound(w, r)
				return
			}
		}
		files.ServeHTTP(w, r)
	})
}

// helpStat reports whether name under root is a folder; ok is false when it
// cannot be opened.
func helpStat(root http.FileSystem, name string) (isDir, ok bool) {
	f, err := root.Open(name)
	if err != nil {
		return false, false
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return false, false
	}
	return st.IsDir(), true
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
