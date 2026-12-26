package main

// seed-fixtures (ADR-0134 follow-on): seed collectives's user-facing starter
// agents and skills (starterAgents and starterSkills, under .agents/) into c0's
// collective-owned workspace (__collective__), so the same source of truth has two
// consumers: the collective-guide plugin AND the collective's own fixtures. The
// collective skills/agents seeded here then ride to every new collective via
// provision-collective's CopyCollectiveSkills + SeedCollectiveAgents.
//
// The seed is direct-to-DB (there is no registry endpoint that writes
// collective-owned agents/skills), encrypting skill bodies under the collective
// workspace key exactly as the registry would (reusing the key + AES helpers in
// collective_workspace.go). Idempotent by name: skills upsert on
// (workspace_id, name); agents upsert on the (collective_id, name) collective
// partial-unique index; ACLs + agent_skills links use ON CONFLICT DO NOTHING.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eyelock/collective/libs/skillversions"
)

// starterAgents and starterSkills are exactly what seed-fixtures seeds. The
// folders they sit in also hold contributor and Partner artifacts (ADR-0189), so
// the seeder reads by name and never by folder. Change these lists to change what
// a collective receives.
var (
	starterAgents = []string{
		"foundation-first",
		"pick-me-some-music",
		"say-it-better",
		"start-here",
		"the-fixer",
	}
	starterSkills = []string{
		"collectives-engineering-philosophy",
		"collectives-helping-method",
		"collectives-music-taste",
		"collectives-voice-and-tone",
		"collective-concepts", // referenced by start-here
	}
)

// fixtureSkill is one parsed SKILL.md: its slug (name), the raw frontmatter as a
// JSON object, and the markdown body that gets encrypted.
type fixtureSkill struct {
	Name        string
	Frontmatter json.RawMessage
	Body        string
}

// fixtureAgent is one parsed agent .md: the platform-seed fields from
// frontmatter plus the system-prompt body.
type fixtureAgent struct {
	Name           string
	Description    string
	Classification string
	ResponseField  string
	RiskLevel      string
	ACLSubject     string // from `acl: <subject>:<level>`
	ACLLevel       string
	Skills         []string // skill slugs to attach
	SystemPrompt   string
}

// runSeedFixtures parses the starter skills and agents and seeds them into c0's
// collective workspace.
func runSeedFixtures(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("seed-fixtures", flag.ContinueOnError)
	var (
		dbFlag      = fs.String("database-url", cfg.databaseURL, "Postgres DATABASE_URL")
		repoFlag    = fs.String("repo-root", "", "repo root (default: auto-detected from cwd / git)")
		cidFlag     = fs.String("collective-id", defaultCollectiveID, "target collective UUID (default c0)")
		contentFlag = fs.String("content", ".agents", "dir holding skills/ and agents/ (relative to repo root)")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}

	repoRoot, err := resolveRepoRoot(*repoFlag)
	if err != nil {
		return err
	}

	rootKey, ok := loadRootKey()
	if !ok {
		// Bodies are encrypted under the workspace key, which is wrapped by the
		// root key. Without it we cannot write a decryptable skill — fail loudly
		// rather than seed garbage. (Dev sets COLLECTIVE_ROOT_KEY=0000…; see mprocs.)
		return fmt.Errorf("COLLECTIVE_ROOT_KEY is required to seed encrypted skill bodies (dev uses the all-zeros key)")
	}

	skills, agents, err := loadStarterContent(filepath.Join(repoRoot, *contentFlag))
	if err != nil {
		return err
	}

	st, err := newStore(ctx, *dbFlag)
	if err != nil {
		return err
	}
	defer st.Close()

	wsID, err := st.ProvisionCollectiveWorkspace(ctx, *cidFlag)
	if err != nil {
		return fmt.Errorf("ensure collective workspace: %w", err)
	}
	fmt.Printf("• collective workspace %q ready (id %s)\n", reservedCollectiveSlug, wsID)

	res, err := st.SeedFixtures(ctx, *cidFlag, wsID, rootKey, skills, agents)
	if err != nil {
		return err
	}
	for _, s := range res.skills {
		fmt.Printf("• skill %q seeded/updated\n", s)
	}
	for _, a := range res.agents {
		fmt.Printf("• agent %q seeded/updated (%d skill link(s))\n", a.name, a.links)
	}
	fmt.Printf("\n✓ Seeded %d skill(s) + %d agent(s) into c0's %q workspace.\n",
		len(res.skills), len(res.agents), reservedCollectiveSlug)
	return nil
}

// seedResult records what SeedFixtures wrote for the report.
type seedResult struct {
	skills []string
	agents []struct {
		name  string
		links int
	}
}

// SeedFixtures writes the parsed skills + agents into the collective workspace in
// one transaction. Skills are encrypted under the workspace key; agents are
// collective-owned (NULL owner_partner, the collective workspace as home);
// agent_skills links resolve skills by name within the workspace. Idempotent.
func (s *store) SeedFixtures(ctx context.Context, collectiveID, wsID string, rootKey []byte, skills []fixtureSkill, agents []fixtureAgent) (seedResult, error) {
	var res seedResult

	wsKey, err := s.getOrCreateWorkspaceKey(ctx, wsID, rootKey)
	if err != nil {
		return res, fmt.Errorf("workspace key: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Skills — upsert each, re-encrypting the body under the workspace key.
	skillID := map[string]string{}
	for _, sk := range skills {
		fm := sk.Frontmatter
		if len(fm) == 0 {
			fm = json.RawMessage(`{}`)
		}
		ct, iv, err := aesGCMEncrypt(wsKey, []byte(sk.Body))
		if err != nil {
			return res, fmt.Errorf("encrypt skill %s: %w", sk.Name, err)
		}
		var id string
		if err := tx.QueryRow(ctx, `
			INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, live_version_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (workspace_id, name) DO UPDATE
			  SET frontmatter    = EXCLUDED.frontmatter,
			      body_encrypted = EXCLUDED.body_encrypted,
			      body_iv        = EXCLUDED.body_iv,
			      updated_at     = now()
			RETURNING id::text
		`, wsID, collectiveID, sk.Name, fm, ct, iv, skillversions.NewID()).Scan(&id); err != nil {
			return res, fmt.Errorf("seed skill %s: %w", sk.Name, err)
		}
		if _, err := skillversions.SnapshotLive(ctx, tx, workspaceKey(wsKey), id, "", "seed"); err != nil {
			return res, fmt.Errorf("seed skill %s: version: %w", sk.Name, err)
		}
		skillID[sk.Name] = id
		res.skills = append(res.skills, sk.Name)
	}

	// 2. Agents — upsert each as collective-owned in the collective workspace.
	for _, a := range agents {
		var agentID string
		err := tx.QueryRow(ctx, `
			INSERT INTO agents (collective_id, workspace_id, name, description, classification,
			                    system_prompt, response_field, risk_level, owner_scope, is_template)
			VALUES ($1, $2, $3, NULLIF($4,''), $5, $6, $7, NULLIF($8,''), 'collective', false)
			ON CONFLICT (collective_id, name) WHERE owner_scope = 'collective' DO UPDATE
			  SET description    = EXCLUDED.description,
			      classification = EXCLUDED.classification,
			      system_prompt  = EXCLUDED.system_prompt,
			      response_field = EXCLUDED.response_field,
			      risk_level     = EXCLUDED.risk_level,
			      workspace_id   = EXCLUDED.workspace_id
			RETURNING id::text
		`, collectiveID, wsID, a.Name, a.Description, a.Classification,
			a.SystemPrompt, a.ResponseField, a.RiskLevel).Scan(&agentID)
		if err != nil {
			return res, fmt.Errorf("seed agent %s: %w", a.Name, err)
		}

		// ACL from `acl: subject:level` (default collective:full).
		subject, level := a.ACLSubject, a.ACLLevel
		if subject == "" {
			subject, level = "collective", "full"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_acls (collective_id, agent_id, subject, level)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (agent_id, subject) DO UPDATE SET level = EXCLUDED.level
		`, collectiveID, agentID, subject, level); err != nil {
			return res, fmt.Errorf("seed agent %s acl: %w", a.Name, err)
		}

		// Attach skills by name. A skill not seeded here (none, given we seed all
		// referenced) is skipped with a note rather than failing the whole seed.
		links := 0
		for _, sn := range a.Skills {
			sid, ok := skillID[sn]
			if !ok {
				fmt.Fprintf(os.Stderr, "  ! agent %s references skill %q not present in the collective workspace — skipped\n", a.Name, sn)
				continue
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled)
				VALUES ($1, $2, $3, true)
				ON CONFLICT (agent_id, skill_id) DO NOTHING
			`, collectiveID, agentID, sid); err != nil {
				return res, fmt.Errorf("link agent %s skill %s: %w", a.Name, sn, err)
			}
			links++
		}
		res.agents = append(res.agents, struct {
			name  string
			links int
		}{a.Name, links})
	}

	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	return res, nil
}

// --- parsing ----------------------------------------------------------------

// loadStarterContent parses exactly starterSkills and starterAgents from
// contentDir. A listed item that is missing, or whose frontmatter names it
// something else, is an error: a partial seed must not look like a full one.
func loadStarterContent(contentDir string) ([]fixtureSkill, []fixtureAgent, error) {
	skills := make([]fixtureSkill, 0, len(starterSkills))
	for _, name := range starterSkills {
		sk, err := parseSkillDir(filepath.Join(contentDir, "skills", name))
		if err != nil {
			return nil, nil, fmt.Errorf("starter skill %q: %w", name, err)
		}
		if sk.Name != name {
			return nil, nil, fmt.Errorf("starter skill %q: frontmatter names it %q", name, sk.Name)
		}
		skills = append(skills, sk)
	}
	agents := make([]fixtureAgent, 0, len(starterAgents))
	for _, name := range starterAgents {
		a, err := parseAgentFile(filepath.Join(contentDir, "agents", name+".md"))
		if err != nil {
			return nil, nil, fmt.Errorf("starter agent %q: %w", name, err)
		}
		if a.Name != name {
			return nil, nil, fmt.Errorf("starter agent %q: frontmatter names it %q", name, a.Name)
		}
		agents = append(agents, a)
	}
	return skills, agents, nil
}

// parseSkillDir parses one skill directory's SKILL.md.
func parseSkillDir(dir string) (fixtureSkill, error) {
	path := filepath.Join(dir, "SKILL.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		return fixtureSkill{}, err
	}
	fm, body := splitFrontmatter(string(raw))
	name := fm["name"]
	if name == "" {
		name = filepath.Base(dir)
	}
	fmJSON, err := json.Marshal(fm)
	if err != nil {
		return fixtureSkill{}, err
	}
	return fixtureSkill{Name: name, Frontmatter: fmJSON, Body: body}, nil
}

func parseAgentFile(path string) (fixtureAgent, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fixtureAgent{}, err
	}
	fm, body := splitFrontmatter(string(raw))
	a := fixtureAgent{
		Name:           fm["name"],
		Description:    fm["description"],
		Classification: orDefault(fm["classification"], "assistant"),
		ResponseField:  orDefault(fm["response_field"], "answer"),
		RiskLevel:      fm["risk_level"],
		SystemPrompt:   strings.TrimSpace(body),
	}
	if a.Name == "" {
		a.Name = strings.TrimSuffix(filepath.Base(path), ".md")
	}
	if acl := strings.TrimSpace(fm["acl"]); acl != "" {
		if i := strings.IndexByte(acl, ':'); i > 0 {
			a.ACLSubject = strings.TrimSpace(acl[:i])
			a.ACLLevel = strings.TrimSpace(acl[i+1:])
		}
	}
	for _, s := range strings.Split(fm["skills"], ",") {
		if s = strings.TrimSpace(s); s != "" {
			a.Skills = append(a.Skills, s)
		}
	}
	return a, nil
}

// splitFrontmatter returns the top-level YAML frontmatter as a flat map plus the
// markdown body. It handles the small subset the harness uses: `key: value`
// lines (values may be quoted), skipping nested (indented) keys. This mirrors
// tools/skills-check.sh's parser so what passes the gate is what gets seeded.
func splitFrontmatter(text string) (map[string]string, string) {
	fm := map[string]string{}
	if !strings.HasPrefix(text, "---") {
		return fm, text
	}
	// Find the closing fence.
	rest := text[3:]
	if i := strings.Index(rest, "\n"); i >= 0 {
		rest = rest[i+1:]
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return fm, text
	}
	block := rest[:end]
	body := rest[end+4:] // skip "\n---"
	if i := strings.Index(body, "\n"); i >= 0 {
		body = body[i+1:]
	}
	for _, line := range strings.Split(block, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue // skip blanks + nested (metadata:) keys
		}
		i := strings.IndexByte(line, ':')
		if i < 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		val := strings.TrimSpace(line[i+1:])
		val = strings.Trim(val, `"'`)
		fm[key] = val
	}
	return fm, strings.TrimLeft(body, "\n")
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// resolveRepoRoot finds the repo root: the explicit flag, else `git rev-parse`,
// else the current working directory.
func resolveRepoRoot(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if root, err := gitTopLevel(); err == nil && root != "" {
		return root, nil
	}
	return os.Getwd()
}

// gitTopLevel returns `git rev-parse --show-toplevel` without importing os/exec
// at the top — kept tiny and dependency-free for the tool.
func gitTopLevel() (string, error) {
	// The provisioning tool already runs from the repo (make target); prefer the
	// cwd walk to avoid a subprocess. Walk up looking for go.work (repo marker).
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("repo root (go.work) not found from cwd")
		}
		dir = parent
	}
}
