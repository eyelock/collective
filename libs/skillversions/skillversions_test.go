package skillversions_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Versions are append-only (ADR-0186 §1): evidence attached to a version must
// never describe content that later changed. Nothing in the repository may
// issue an UPDATE against skill_versions.
func TestNoCodeUpdatesSkillVersions(t *testing.T) {
	root := repoRoot(t)
	update := regexp.MustCompile(`(?i)\bUPDATE\s+skill_versions\b`)
	skip := map[string]bool{".git": true, "node_modules": true, ".worktrees": true, "vendor": true}
	exts := map[string]bool{".go": true, ".sql": true, ".sh": true, ".ts": true}
	self := filepath.Join("libs", "skillversions", "skillversions_test.go")

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !exts[filepath.Ext(path)] {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if rel == self {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if update.MatchString(line) {
				t.Errorf("%s:%d updates skill_versions; versions are append-only", rel, i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.work not found above the test directory")
		}
		dir = parent
	}
}
