package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These run tools/sensors/diff-coverage.sh on a throwaway repository, to hold
// it to one rule: what it could not measure is never a pass.

const goodSrc = `package m

func F() int { return 1 }
`

const goodTest = `package m

import "testing"

func TestF(t *testing.T) { F() }
`

// cleanEnv is the environment without any GIT_* variable. git sets GIT_DIR for
// hooks and `git rebase --exec` in a linked worktree; inherited, it would point
// every git command here at the caller's repository instead of the throwaway one.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

func sh(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = cleanEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sensorRepo is a workspace with this command and one module, "m", committed on
// develop, checked out on a feature branch.
func sensorRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"main.go", "go.mod"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, "tools/diffcov/"+f, string(src))
	}
	write(t, dir, "go.work", "go 1.26.0\n\nuse (\n\t./m\n\t./tools/diffcov\n)\n")
	write(t, dir, "m/go.mod", "module "+modulePrefix+"m\n\ngo 1.26.0\n")
	write(t, dir, "m/base.go", "package m\n")
	sh(t, dir, "git", "init", "-q", "-b", "develop")
	sh(t, dir, "git", "add", "-A")
	sh(t, dir, "git", "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "--no-verify", "-m", "base")
	sh(t, dir, "git", "checkout", "-q", "-b", "feature")
	return dir
}

func TestSensorRepoIgnoresCallersGitDir(t *testing.T) {
	caller := t.TempDir()
	sh(t, caller, "git", "init", "-q", "-b", "develop")
	t.Setenv("GIT_DIR", filepath.Join(caller, ".git"))
	sensorRepo(t)
	count := exec.Command("git", "count-objects")
	count.Dir = caller
	count.Env = cleanEnv()
	out, err := count.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "0 objects") {
		t.Errorf("the caller's repository was written to: %v: %s", err, out)
	}
}

func TestSensorScript(t *testing.T) {
	script, err := filepath.Abs("../sensors/diff-coverage.sh")
	if err != nil {
		t.Fatal(err)
	}
	staged := func(files map[string]string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			for name, text := range files {
				write(t, dir, name, text)
			}
			sh(t, dir, "git", "add", "-A")
		}
	}
	covered := staged(map[string]string{"m/f.go": goodSrc, "m/f_test.go": goodTest})
	uncovered := staged(map[string]string{"m/f.go": goodSrc})

	for _, tc := range []struct {
		name  string
		setup func(*testing.T, string)
		env   []string
		code  int
		want  string
	}{
		{name: "covered", setup: covered, code: 0, want: "gate passed"},
		{name: "uncovered", setup: uncovered, code: 1, want: "gate FAILED"},
		{name: "no go change", setup: staged(nil), code: 0, want: "no changed .go files"},
		{
			name:  "module does not build",
			setup: staged(map[string]string{"m/f.go": "package m\n\nfunc F() int { return missing }\n"}),
			code:  2, want: "did not build",
		},
		{
			name: "tests fail",
			setup: staged(map[string]string{
				"m/f.go":      goodSrc,
				"m/f_test.go": "package m\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { F(); t.Fatal(\"no\") }\n",
			}),
			code: 2, want: "go test failed",
		},
		{
			name:  "untracked file",
			setup: func(t *testing.T, dir string) { write(t, dir, "m/f.go", goodSrc) },
			code:  2, want: "untracked",
		},
		{
			name:  "file in no module",
			setup: staged(map[string]string{"loose/f.go": "package loose\n"}),
			code:  2, want: "in no Go module",
		},
		{
			name:  "no develop ref",
			setup: func(t *testing.T, dir string) { sh(t, dir, "git", "branch", "-q", "-D", "develop") },
			code:  2, want: "no origin/develop or develop ref",
		},
		{
			name: "no merge base",
			setup: func(t *testing.T, dir string) {
				sh(t, dir, "git", "checkout", "-q", "--orphan", "unrelated")
				sh(t, dir, "git", "-c", "user.name=t", "-c", "user.email=t@example.com",
					"-c", "commit.gpgsign=false", "commit", "-q", "--no-verify", "-m", "unrelated")
			},
			code: 2, want: "no merge base",
		},
		{
			name: "diffcov gives no verdict",
			setup: func(t *testing.T, dir string) {
				sh(t, dir, "git", "rm", "-r", "-q", "tools/diffcov")
				write(t, dir, "go.work", "go 1.26.0\n\nuse ./m\n")
				covered(t, dir)
			},
			code: 2, want: "diffcov gave no verdict",
		},
		{
			name: "database variables are unset",
			setup: staged(map[string]string{
				"m/f.go": goodSrc,
				"m/f_test.go": `package m

import (
	"os"
	"testing"
)

func TestF(t *testing.T) {
	F()
	for _, name := range []string{"DATABASE_URL", "DEMO_SEED_DSN"} {
		if os.Getenv(name) != "" {
			t.Fatal(name + " reached the unit tests")
		}
	}
}
`,
			}),
			env:  []string{"DATABASE_URL=postgres://x", "DEMO_SEED_DSN=postgres://x"},
			code: 0, want: "gate passed",
		},
		{
			name:  "environment cannot relax it",
			setup: uncovered,
			env:   []string{"DIFFCOV_THRESHOLD=0", "DIFFCOV_EXCLUDE=*.go"},
			code:  1, want: "gate FAILED",
		},
		{
			name: "mnemonic diff prefixes",
			setup: func(t *testing.T, dir string) {
				uncovered(t, dir)
				sh(t, dir, "git", "config", "diff.mnemonicPrefix", "true")
			},
			code: 1, want: "gate FAILED",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := sensorRepo(t)
			tc.setup(t, dir)
			cmd := exec.Command("bash", script)
			cmd.Dir = dir
			cmd.Env = append(cleanEnv(), tc.env...)
			out, _ := cmd.CombinedOutput()
			if got := cmd.ProcessState.ExitCode(); got != tc.code || !strings.Contains(string(out), tc.want) {
				t.Errorf("exit %d, want %d with %q:\n%s", got, tc.code, tc.want, out)
			}
		})
	}
}
