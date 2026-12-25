package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// .agents holds far more than the starter content, so this pins exactly what a
// collective is seeded with. A change here changes what every collective gets.
func TestLoadStarterContentExactSet(t *testing.T) {
	skills, agents, err := loadStarterContent(filepath.Join("..", "..", ".agents"))
	if err != nil {
		t.Fatal(err)
	}
	var gotSkills, gotAgents []string
	seeded := map[string]bool{}
	for _, s := range skills {
		gotSkills = append(gotSkills, s.Name)
		seeded[s.Name] = true
	}
	for _, a := range agents {
		gotAgents = append(gotAgents, a.Name)
		for _, s := range a.Skills {
			if !seeded[s] {
				t.Errorf("agent %s links skill %q, which is not seeded", a.Name, s)
			}
		}
	}
	slices.Sort(gotSkills)
	slices.Sort(gotAgents)
	wantSkills := []string{
		"collective-concepts",
		"collectives-engineering-philosophy",
		"collectives-helping-method",
		"collectives-music-taste",
		"collectives-voice-and-tone",
	}
	wantAgents := []string{"foundation-first", "pick-me-some-music", "say-it-better", "start-here", "the-fixer"}
	if !slices.Equal(gotSkills, wantSkills) {
		t.Errorf("skills = %v, want %v", gotSkills, wantSkills)
	}
	if !slices.Equal(gotAgents, wantAgents) {
		t.Errorf("agents = %v, want %v", gotAgents, wantAgents)
	}
}

func TestLoadStarterContentFailsLoudly(t *testing.T) {
	// A content dir holding every listed item, in a temp dir.
	complete := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		write := func(path, name string) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("---\nname: "+name+"\n---\nbody\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, n := range starterSkills {
			write(filepath.Join(dir, "skills", n, "SKILL.md"), n)
		}
		for _, n := range starterAgents {
			write(filepath.Join(dir, "agents", n+".md"), n)
		}
		return dir
	}
	skill := filepath.Join("skills", starterSkills[0], "SKILL.md")
	agent := filepath.Join("agents", starterAgents[0]+".md")

	cases := []struct {
		name   string
		damage func(dir string) error
		want   string
	}{
		{"missing skill", func(d string) error { return os.Remove(filepath.Join(d, skill)) }, starterSkills[0]},
		{"missing agent", func(d string) error { return os.Remove(filepath.Join(d, agent)) }, starterAgents[0]},
		{"renamed skill", func(d string) error {
			return os.WriteFile(filepath.Join(d, skill), []byte("---\nname: other\n---\n"), 0o600)
		}, "other"},
		{"renamed agent", func(d string) error {
			return os.WriteFile(filepath.Join(d, agent), []byte("---\nname: other\n---\n"), 0o600)
		}, "other"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := complete(t)
			if _, _, err := loadStarterContent(dir); err != nil {
				t.Fatalf("complete dir: %v", err)
			}
			if err := c.damage(dir); err != nil {
				t.Fatal(err)
			}
			_, _, err := loadStarterContent(dir)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one naming %q", err, c.want)
			}
		})
	}
}
