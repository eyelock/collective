package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/eyelock/collective/libs/skills"
)

// --- test double for skills.KeyStore ----------------------------------------

type testKeyStore struct{ key []byte }

func (k *testKeyStore) GetOrCreateWorkspaceKey(_ context.Context, _ uuid.UUID) ([]byte, error) {
	return k.key, nil
}

func newTestKeyStore(t *testing.T) *testKeyStore {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return &testKeyStore{key: key}
}

// encryptForTest encrypts plaintext with the given key store, returning a
// skillRow-ready (BodyEncrypted, BodyIV) pair.
func encryptForTest(t *testing.T, ks *testKeyStore, wsID uuid.UUID, body []byte) (ct, iv []byte) {
	t.Helper()
	ct, iv, err := skills.Encrypt(context.Background(), wsID, body, ks)
	if err != nil {
		t.Fatalf("encryptForTest: %v", err)
	}
	return ct, iv
}

// --- renderAgentMD ----------------------------------------------------------

func TestRenderAgentMD_Basic(t *testing.T) {
	a := agentRow{
		ID:           "a1",
		Name:         "My Agent",
		Slug:         "my-agent",
		SystemPrompt: "You are helpful.",
		Frontmatter:  json.RawMessage(`{"name":"My Agent","description":"A test"}`),
	}
	md, err := renderAgentMD(a)
	if err != nil {
		t.Fatal(err)
	}
	s := string(md)
	if !strings.HasPrefix(s, "---\n") {
		t.Fatalf("agent.md should start with ---\\n, got: %q", s[:min(20, len(s))])
	}
	if !strings.Contains(s, "You are helpful.") {
		t.Fatalf("agent.md should contain system prompt")
	}
	if !strings.HasSuffix(s, "\n") {
		t.Fatal("agent.md should end with newline")
	}
}

func TestRenderAgentMD_MissingNameFallsBackToSlug(t *testing.T) {
	a := agentRow{
		Slug:         "fallback-slug",
		Frontmatter:  json.RawMessage(`{}`),
		SystemPrompt: "prompt",
	}
	md, err := renderAgentMD(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "fallback-slug") {
		t.Fatal("name should fall back to slug when absent from frontmatter")
	}
}

func TestRenderAgentMD_InvalidFrontmatterFallsBack(t *testing.T) {
	a := agentRow{
		Slug:         "my-slug",
		Frontmatter:  json.RawMessage(`not-json`),
		SystemPrompt: "prompt",
	}
	md, err := renderAgentMD(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(md), "---\n") {
		t.Fatal("should still produce frontmatter block with bad JSON input")
	}
}

func TestRenderAgentMD_SystemPromptGetsTrailingNewline(t *testing.T) {
	a := agentRow{
		Slug:         "s",
		Frontmatter:  json.RawMessage(`{}`),
		SystemPrompt: "no newline here",
	}
	md, err := renderAgentMD(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(md), "\n") {
		t.Fatal("output should always end with newline")
	}
}

// frontmatterOf parses the YAML between a rendered file's first two "---" lines.
func frontmatterOf(t *testing.T, md []byte) map[string]any {
	t.Helper()
	parts := regexp.MustCompile(`(?m)^---$\n?`).Split(string(md), 3)
	if len(parts) != 3 {
		t.Fatalf("no frontmatter block in:\n%s", md)
	}
	var fm map[string]any
	if err := yaml.Unmarshal([]byte(parts[1]), &fm); err != nil {
		t.Fatalf("frontmatter is not YAML: %v\n%s", err, md)
	}
	return fm
}

func TestRenderAgentMD_Description(t *testing.T) {
	for _, desc := range []string{
		"Advises on property law.",
		`Says "no" when it's 'unsure'`,
		"Tax: income, GST # and more",
		"First line.\nSecond line.",
		"Before.\n---\nAfter.",
		"---",
		"a --- b ----- c ------- d",
		`a \--- b`,
		"\n\tIndented after a break",
		"  leading and trailing spaces  ",
		"Windows\r\nbreaks",
		"true",
		"{not: a map}",
		"Māori land 🏡\u2028next",
	} {
		md, err := renderAgentMD(agentRow{Slug: "s", Description: desc, Frontmatter: json.RawMessage(`{}`), SystemPrompt: "prompt"})
		if err != nil {
			t.Fatal(err)
		}
		if got := frontmatterOf(t, md)["description"]; got != desc {
			t.Errorf("description = %q, want %q\n%s", got, desc, md)
		}
		// The two delimiters are the only "---" a reader can stop at.
		if n := strings.Count(string(md), "---"); n != 2 {
			t.Errorf("%q: %d runs of three dashes, want 2\n%s", desc, n, md)
		}
	}
}

func TestRenderAgentMD_WhichDescription(t *testing.T) {
	for _, c := range []struct {
		frontmatter, typed string
		want               any
	}{
		{`{"description":"From frontmatter"}`, "Typed", "From frontmatter"},
		{`{"description":""}`, "Typed", "Typed"},
		{`{"description":null}`, "Typed", "Typed"},
		{`null`, "Typed", "Typed"},
		{`not-json`, "Typed", "Typed"},
		{`{}`, "", nil},
		{`{}`, " \n ", nil},
	} {
		md, err := renderAgentMD(agentRow{Slug: "s", Description: c.typed, Frontmatter: json.RawMessage(c.frontmatter)})
		if err != nil {
			t.Fatal(err)
		}
		if got := frontmatterOf(t, md)["description"]; got != c.want {
			t.Errorf("frontmatter %s, typed %q: description = %v, want %v", c.frontmatter, c.typed, got, c.want)
		}
	}
}

func TestAssembleBundle_AgentsMDDescribesEachAgent(t *testing.T) {
	s := &server{}
	agents := []agentRow{
		{ID: "a1", Name: "Lead", Slug: "lead", Description: "Answers first:\n  \"quickly\"."},
		{ID: "a2", Name: "Helper", Slug: "helper", Description: "Typed", Frontmatter: json.RawMessage(`{"description":"Helps."}`)},
		{ID: "a3", Name: "Quiet", Slug: "quiet"},
	}
	files, err := s.assembleBundle(context.Background(), "", uuid.New(), pluginRow{ID: "p1", Name: "p", Version: "0.1.0"}, agents, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Agents in this plugin\n\nPrimary agent: Lead\nAnswers first: \"quickly\".\n\nAdditional agents:\n- Helper: Helps.\n- Quiet\n"
	for _, f := range files {
		if f.path == "AGENTS.md" {
			if string(f.content) != want {
				t.Fatalf("AGENTS.md = %q, want %q", f.content, want)
			}
			return
		}
	}
	t.Fatal("no AGENTS.md in bundle")
}

// --- renderSkillMD ----------------------------------------------------------

func TestRenderSkillMD_Basic(t *testing.T) {
	sk := skillRow{
		Name:        "my-skill",
		Frontmatter: json.RawMessage(`{"name":"my-skill","description":"Does X"}`),
	}
	md, err := renderSkillMD(sk, []byte("## Usage\nDo things."))
	if err != nil {
		t.Fatal(err)
	}
	s := string(md)
	if !strings.HasPrefix(s, "---\n") {
		t.Fatalf("SKILL.md should start with ---\\n, got %q", s[:min(10, len(s))])
	}
	if !strings.Contains(s, "## Usage") {
		t.Fatal("SKILL.md should contain the skill body")
	}
}

// Export is a conformance gate (ADR-0081): an empty body cannot ship.
func TestRenderSkillMD_EmptyBodyBlocked(t *testing.T) {
	sk := skillRow{
		Name:        "empty",
		Frontmatter: json.RawMessage(`{"description":"Empty body skill"}`),
	}
	if _, err := renderSkillMD(sk, []byte{}); !errors.Is(err, errSkillNotConformant) {
		t.Fatalf("expected non-conformant error for empty body, got %v", err)
	}
}

func TestRenderSkillMD_BodyWithoutTrailingNewline(t *testing.T) {
	sk := skillRow{Name: "s", Frontmatter: json.RawMessage(`{"description":"A skill"}`)}
	md, err := renderSkillMD(sk, []byte("no newline"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(md), "\n") {
		t.Fatal("output should end with newline even when body does not")
	}
}

func TestRenderSkillMD_NameFallsBackToRowName(t *testing.T) {
	sk := skillRow{Name: "fallback", Frontmatter: json.RawMessage(`{"description":"A skill"}`)}
	md, err := renderSkillMD(sk, []byte("body"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "fallback") {
		t.Fatal("SKILL.md should contain the skill name from row when absent from frontmatter")
	}
}

// --- buildChecksums ----------------------------------------------------------

func TestBuildChecksums_Format(t *testing.T) {
	files := []bundleFile{
		{"plugin.json", []byte(`{"name":"test"}`)},
		{"agents/my-agent.md", []byte("---\nname: my-agent\n---\n\nprompt\n")},
	}
	cs := buildChecksums(files)
	lines := strings.Split(strings.TrimRight(string(cs), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 checksum lines, got %d", len(lines))
	}
	// Each line: "<64-hex-chars>  <path>"
	for _, line := range lines {
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			t.Fatalf("bad checksum line format: %q", line)
		}
		if len(parts[0]) != 64 {
			t.Fatalf("sha256 hash should be 64 hex chars, got %d in %q", len(parts[0]), line)
		}
	}
}

func TestBuildChecksums_Empty(t *testing.T) {
	cs := buildChecksums(nil)
	if len(cs) != 0 {
		t.Fatal("empty file list should produce empty checksum output")
	}
}

// --- buildGitTree -----------------------------------------------------------

func TestBuildGitTree_SingleFile(t *testing.T) {
	files := []bundleFile{
		{"README.md", []byte("# hello")},
	}
	entries, rootID := buildGitTree(files)
	if len(entries) == 0 {
		t.Fatal("expected pack entries from single-file tree")
	}
	if rootID == (gitObjectID{}) {
		t.Fatal("root tree ID should not be zero")
	}
}

func TestBuildGitTree_NestedDirs(t *testing.T) {
	files := []bundleFile{
		{"plugin.json", []byte("{}")},
		{"agents/my-agent.md", []byte("---\n---\n")},
		{"skills/my-skill/SKILL.md", []byte("---\n---\n")},
	}
	entries, rootID := buildGitTree(files)
	// At minimum: 3 blobs + subtree for agents/ + subtree for agents/my-agent/ + ...
	if len(entries) < 3 {
		t.Fatalf("expected at least 3 pack entries for nested structure, got %d", len(entries))
	}
	if rootID == (gitObjectID{}) {
		t.Fatal("root tree ID should not be zero")
	}
}

func TestBuildGitTree_DeterministicRootID(t *testing.T) {
	files := []bundleFile{
		{"a.txt", []byte("aaa")},
		{"b.txt", []byte("bbb")},
	}
	_, id1 := buildGitTree(files)
	_, id2 := buildGitTree(files)
	if id1 != id2 {
		t.Fatal("buildGitTree root ID is not deterministic")
	}
}

// --- buildPackData ----------------------------------------------------------

func TestBuildPackData_ProducesPACKMagic(t *testing.T) {
	files := []bundleFile{
		{"plugin.json", []byte(`{"name":"x"}`)},
	}
	pack, err := buildPackData(files, "test commit")
	if err != nil {
		t.Fatalf("buildPackData: %v", err)
	}
	if len(pack) < 12 {
		t.Fatalf("pack data too short: %d bytes", len(pack))
	}
	if string(pack[:4]) != "PACK" {
		t.Fatalf("expected PACK magic, got %q", string(pack[:4]))
	}
}

// --- handleGitSigningKey ----------------------------------------------------

func TestHandleGitSigningKey_NilKey_Returns404(t *testing.T) {
	s := &server{signingPublicKey: nil}
	r := httptest.NewRequest(http.MethodGet, "/git/.well-known/signing-key", nil)
	w := httptest.NewRecorder()
	s.handleGitSigningKey(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when no signing key, got %d", w.Code)
	}
}

func TestHandleGitSigningKey_WithKey_ReturnsBase64(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{signingPublicKey: pub}
	r := httptest.NewRequest(http.MethodGet, "/git/.well-known/signing-key", nil)
	w := httptest.NewRecorder()
	s.handleGitSigningKey(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	// Body should be a valid base64 string decoding to the public key bytes.
	body := strings.TrimSpace(w.Body.String())
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("response body is not valid base64: %v", err)
	}
	if !bytes.Equal(decoded, []byte(pub)) {
		t.Fatal("decoded signing key does not match expected public key")
	}
}

// --- assembleBundle (handler-level smoke test) --------------------------------

// ynh reads the bundle's name and version from .agents/harness/plugin.json and
// refuses a field it does not know or a name outside its pattern.
func TestAssembleBundle_HarnessManifest(t *testing.T) {
	const path = ".agents/harness/plugin.json"
	for _, tc := range []struct{ name, want string }{
		{"property-advisor", "property-advisor"},
		{"My_Plugin.v2", "My_Plugin.v2"},
		{"My Plugin", "my-plugin"},
		{"  Kai's plugin: NZ & AU! ", "kai-s-plugin-nz-au"},
		{".hidden", "hidden"},
		{"Émile", "mile"},
		{"???", "plugin-8f14e45f"},
		{"", "plugin-8f14e45f"},
	} {
		s := &server{keyStore: newTestKeyStore(t)}
		plugin := pluginRow{ID: "8f14e45f-ceea-467a-9575-5a1b2c3d4e5f", Name: tc.name, Version: "1.2.3", Description: "Desc"}
		files, err := s.assembleBundle(context.Background(), "", uuid.New(), plugin, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		content := map[string][]byte{}
		for _, f := range files {
			content[f.path] = f.content
		}

		var got map[string]any
		if err := json.Unmarshal(content[path], &got); err != nil {
			t.Fatalf("%q: %s: %v", tc.name, path, err)
		}
		want := map[string]any{"$schema": ynhPluginSchema, "name": tc.want, "version": "1.2.3", "description": "Desc"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: manifest = %v, want %v", tc.name, got, want)
		}
		line := fmt.Sprintf("%x  %s\n", sha256.Sum256(content[path]), path)
		if !strings.Contains(string(content["CHECKSUMS.sha256"]), line) {
			t.Errorf("%q: CHECKSUMS.sha256 has no entry for %s", tc.name, path)
		}
		// The root manifest, for ZIP users, keeps the plugin's own name.
		var root map[string]any
		if err := json.Unmarshal(content["plugin.json"], &root); err != nil || root["name"] != tc.name {
			t.Errorf("%q: plugin.json name = %v (%v)", tc.name, root["name"], err)
		}
	}
}

func TestAssembleBundle_NoAgents(t *testing.T) {
	ks := newTestKeyStore(t)
	s := &server{keyStore: ks}
	wsID := uuid.New()
	plugin := pluginRow{ID: "p1", Name: "Test Plugin", Version: "1.0.0", Description: "Desc"}

	files, err := s.assembleBundle(context.Background(), "", wsID, plugin, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	paths := make(map[string]bool)
	for _, f := range files {
		paths[f.path] = true
	}
	if !paths["plugin.json"] {
		t.Fatal("expected plugin.json in bundle")
	}
	if !paths["AGENTS.md"] {
		t.Fatal("expected AGENTS.md in bundle")
	}
	if !paths["CHECKSUMS.sha256"] {
		t.Fatal("expected CHECKSUMS.sha256 in bundle")
	}
}

func TestAssembleBundle_WithAgentAndSkill(t *testing.T) {
	ks := newTestKeyStore(t)
	s := &server{keyStore: ks}
	wsID := uuid.New()

	body := []byte("# My Skill\n\nDoes something helpful.\n")
	ct, iv := encryptForTest(t, ks, wsID, body)

	plugin := pluginRow{ID: "p1", Name: "MyPlugin", Version: "0.1.0"}
	agents := []agentRow{
		{
			ID:           "a1",
			Name:         "Primary Agent",
			Slug:         "primary-agent",
			SystemPrompt: "You are the primary.",
			Frontmatter:  json.RawMessage(`{"name":"Primary Agent"}`),
		},
	}
	agentSkills := map[string][]skillRow{
		"a1": {
			{
				ID:            "sk1",
				Name:          "my-skill",
				BodyEncrypted: ct,
				BodyIV:        iv,
				Frontmatter:   json.RawMessage(`{"name":"my-skill","description":"Helpful"}`),
			},
		},
	}

	files, err := s.assembleBundle(context.Background(), "", wsID, plugin, agents, agentSkills, nil)
	if err != nil {
		t.Fatal(err)
	}

	paths := make(map[string][]byte)
	for _, f := range files {
		paths[f.path] = f.content
	}

	if _, ok := paths["agents/primary-agent.md"]; !ok {
		t.Fatal("expected agents/primary-agent.md in bundle")
	}
	if _, ok := paths["skills/my-skill/SKILL.md"]; !ok {
		t.Fatal("expected skills/my-skill/SKILL.md in bundle")
	}
	skillMD := string(paths["skills/my-skill/SKILL.md"])
	if !strings.Contains(skillMD, "Does something helpful.") {
		t.Fatalf("SKILL.md should contain decrypted body, got:\n%s", skillMD)
	}
	if _, ok := paths["CHECKSUMS.sha256"]; !ok {
		t.Fatal("expected CHECKSUMS.sha256 in bundle")
	}
}

func TestAssembleBundle_AgentFiles(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{signingKey: priv}
	agent := func(id, name, slug string) agentRow {
		return agentRow{ID: id, Name: name, Slug: slug, SystemPrompt: "I am " + id + ".", Frontmatter: json.RawMessage(`{}`)}
	}
	// Two names that convert to one slug, on ids that share their beginning as
	// seeded ones do; one that converts to nothing; one with a trailing hyphen.
	agents := []agentRow{
		agent("10000000-0000-0000-0000-000000000001", "My Agent", "my-agent"),
		agent("10000000-0000-0000-0000-000000000002", "my-agent", "my-agent"),
		agent("10000000-0000-0000-0000-000000000003", "助手", "-"),
		agent("10000000-0000-0000-0000-000000000004", "Tax (NZ)", "tax-nz-"),
	}

	files, err := s.assembleBundle(context.Background(), "", uuid.New(), pluginRow{ID: "p1", Name: "p", Version: "0.1.0"}, agents, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string][]byte{}
	for _, f := range files {
		if _, dup := paths[f.path]; dup {
			t.Fatalf("%s written twice", f.path)
		}
		paths[f.path] = f.content
	}

	want := []string{
		"agents/my-agent-000000000001.md",
		"agents/my-agent-000000000002.md",
		"agents/agent-000000000003.md",
		"agents/tax-nz.md",
	}
	for i, p := range want {
		md := string(paths[p])
		name := strings.TrimSuffix(strings.TrimPrefix(p, "agents/"), ".md")
		if !strings.Contains(md, "name: "+name+"\n") || !strings.Contains(md, "I am "+agents[i].ID+".") {
			t.Errorf("%s: want agent %s named %s, got %q", p, agents[i].ID, name, md)
		}
	}
	var manifest struct {
		Agents []string `json:"agents"`
	}
	if err := json.Unmarshal(paths["plugin.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(manifest.Agents, want) {
		t.Errorf("plugin.json agents = %v, want %v", manifest.Agents, want)
	}

	checksums := paths["CHECKSUMS.sha256"]
	for _, p := range want {
		if line := fmt.Sprintf("%x  %s\n", sha256.Sum256(paths[p]), p); !strings.Contains(string(checksums), line) {
			t.Errorf("CHECKSUMS.sha256 lacks %q", line)
		}
	}
	sig, err := base64.StdEncoding.DecodeString(string(paths["CHECKSUMS.sha256.sig"]))
	if err != nil || !ed25519.Verify(pub, checksums, sig) {
		t.Errorf("signature does not verify (decode error %v)", err)
	}
}

func TestAgentFileNames_RefusesAClash(t *testing.T) {
	// A third agent whose name is what the first two's disambiguation produces.
	_, err := agentFileNames([]agentRow{
		{ID: "a-1", Name: "Bot", Slug: "bot"},
		{ID: "a-2", Name: "bot", Slug: "bot"},
		{ID: "a-3", Name: "bot 1", Slug: "bot-1"},
	})
	if err == nil || !strings.Contains(err.Error(), "bot 1") {
		t.Fatalf("want an error naming the agent, got %v", err)
	}
}

func TestAssembleBundle_IncludesPluginSkills(t *testing.T) {
	ks := newTestKeyStore(t)
	s := &server{keyStore: ks}
	wsID := uuid.New()

	agentBody := []byte("# Agent Skill\n\nFrom the agent.\n")
	actr, aiv := encryptForTest(t, ks, wsID, agentBody)
	extraBody := []byte("# Extra Skill\n\nAttached to the plugin.\n")
	ectr, eiv := encryptForTest(t, ks, wsID, extraBody)

	plugin := pluginRow{ID: "p1", Name: "MyPlugin", Version: "0.1.0"}
	agents := []agentRow{{
		ID: "a1", Name: "Primary", Slug: "primary",
		SystemPrompt: "You are primary.",
		Frontmatter:  json.RawMessage(`{"name":"Primary"}`),
	}}
	agentSkills := map[string][]skillRow{"a1": {{
		ID: "sk1", Name: "agent-skill", BodyEncrypted: actr, BodyIV: aiv,
		Frontmatter: json.RawMessage(`{"name":"agent-skill","description":"a"}`),
	}}}
	// One genuinely-extra plugin skill, plus a duplicate of the agent skill (by ID)
	// to prove dedup keeps it out of the ship set a second time.
	pluginSkills := []skillRow{
		{ID: "sk2", Name: "extra-skill", BodyEncrypted: ectr, BodyIV: eiv,
			Frontmatter: json.RawMessage(`{"name":"extra-skill","description":"e"}`)},
		{ID: "sk1", Name: "agent-skill", BodyEncrypted: actr, BodyIV: aiv,
			Frontmatter: json.RawMessage(`{"name":"agent-skill","description":"a"}`)},
	}

	files, err := s.assembleBundle(context.Background(), "", wsID, plugin, agents, agentSkills, pluginSkills)
	if err != nil {
		t.Fatal(err)
	}
	paths := make(map[string][]byte)
	for _, f := range files {
		paths[f.path] = f.content
	}

	if _, ok := paths["skills/agent-skill/SKILL.md"]; !ok {
		t.Fatal("expected agent-derived skill in bundle")
	}
	if _, ok := paths["skills/extra-skill/SKILL.md"]; !ok {
		t.Fatal("expected extra plugin skill in bundle")
	}
	if !strings.Contains(string(paths["skills/extra-skill/SKILL.md"]), "Attached to the plugin.") {
		t.Fatal("extra skill SKILL.md should contain its decrypted body")
	}

	var pj struct {
		Skills []string `json:"skills"`
	}
	if err := json.Unmarshal(paths["plugin.json"], &pj); err != nil {
		t.Fatalf("plugin.json: %v", err)
	}
	if len(pj.Skills) != 2 {
		t.Fatalf("plugin.json should list 2 deduped skills, got %d: %v", len(pj.Skills), pj.Skills)
	}
}

func TestAssembleBundle_WithSigningKey(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ks := newTestKeyStore(t)
	s := &server{keyStore: ks, signingKey: priv}

	files, err := s.assembleBundle(context.Background(), "", uuid.New(),
		pluginRow{Name: "P", Version: "1"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	var hasSig bool
	for _, f := range files {
		if f.path == "CHECKSUMS.sha256.sig" {
			hasSig = true
		}
	}
	if !hasSig {
		t.Fatal("expected CHECKSUMS.sha256.sig when signing key is set")
	}
}

// A non-conformant skill (here: empty body) fails the whole bundle with an
// actionable conformance error rather than shipping or silently dropping it.
func TestAssembleBundle_NonConformantSkillBlocksExport(t *testing.T) {
	ks := newTestKeyStore(t)
	s := &server{keyStore: ks}
	wsID := uuid.New()

	ct, iv := encryptForTest(t, ks, wsID, []byte(""))
	plugin := pluginRow{Name: "P", Version: "1"}
	agents := []agentRow{{ID: "a1", Slug: "agent1", Frontmatter: json.RawMessage(`{}`)}}
	badSkill := skillRow{ID: "sk1", Name: "broken", BodyEncrypted: ct, BodyIV: iv,
		Frontmatter: json.RawMessage(`{"description":"Has no body"}`)}
	agentSkills := map[string][]skillRow{"a1": {badSkill}}

	_, err := s.assembleBundle(context.Background(), "", wsID, plugin, agents, agentSkills, nil)
	var ce *bundleConformanceError
	if !errors.As(err, &ce) {
		t.Fatalf("expected bundleConformanceError, got %v", err)
	}
	if !strings.Contains(ce.Error(), "broken") {
		t.Fatalf("conformance error should name the skill: %s", ce.Error())
	}
}

func TestAssembleBundle_SkillDeduplication(t *testing.T) {
	ks := newTestKeyStore(t)
	s := &server{keyStore: ks}
	wsID := uuid.New()

	ct, iv := encryptForTest(t, ks, wsID, []byte("body"))

	plugin := pluginRow{Name: "P", Version: "1"}
	agents := []agentRow{
		{ID: "a1", Slug: "agent1", Frontmatter: json.RawMessage(`{}`)},
		{ID: "a2", Slug: "agent2", Frontmatter: json.RawMessage(`{}`)},
	}
	sharedSkill := skillRow{ID: "sk1", Name: "shared", BodyEncrypted: ct, BodyIV: iv, Frontmatter: json.RawMessage(`{"description":"A shared skill"}`)}
	agentSkills := map[string][]skillRow{
		"a1": {sharedSkill},
		"a2": {sharedSkill},
	}

	files, err := s.assembleBundle(context.Background(), "", wsID, plugin, agents, agentSkills, nil)
	if err != nil {
		t.Fatal(err)
	}

	skillCount := 0
	for _, f := range files {
		if f.path == "skills/shared/SKILL.md" {
			skillCount++
		}
	}
	if skillCount != 1 {
		t.Fatalf("shared skill should appear exactly once in bundle, got %d", skillCount)
	}
}

// writeBundleError maps a conformance failure to an actionable 422 and any other
// failure to an opaque 500.
func TestWriteBundleError(t *testing.T) {
	s := &server{logger: discardLogger()}

	// Conformance error → 422 with the message surfaced.
	w := httptest.NewRecorder()
	s.writeBundleError(w, &bundleConformanceError{msg: `skill "broken" cannot be exported — description: is required`})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "broken") {
		t.Fatalf("422 body should name the skill, got %q", w.Body.String())
	}

	// Wrapped conformance error is still detected via errors.As.
	w = httptest.NewRecorder()
	wrapped := fmt.Errorf("load: %w", &bundleConformanceError{msg: "skill x: description: is required"})
	s.writeBundleError(w, wrapped)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for wrapped conformance error, got %d", w.Code)
	}

	// Any other error → opaque 500.
	w = httptest.NewRecorder()
	s.writeBundleError(w, errors.New("db exploded"))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "db exploded") {
		t.Fatalf("500 body should not leak the internal error: %q", w.Body.String())
	}
}

// --- handlers: 401 on missing auth ------------------------------------------

func gitServer() *server {
	return &server{
		logger:  discardLogger(),
		tokens:  &fakeTokenStore{lookupFn: func(_ context.Context, _ string) (string, error) { return "", nil }},
		plugins: nil,
	}
}

func TestHandleGitInfoRefs_NoAuth_Returns401(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/git/alice/my-ws/info/refs?service=git-upload-pack", nil)
	r.SetPathValue("username", "alice")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	gitServer().handleGitInfoRefs(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no auth, got %d", w.Code)
	}
}

func TestHandleGitUploadPack_NoAuth_Returns401(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/git/alice/my-ws/git-upload-pack", nil)
	r.SetPathValue("username", "alice")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	gitServer().handleGitUploadPack(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no auth, got %d", w.Code)
	}
}

func TestHandleGitZip_NoAuth_Returns401(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/git/alice/my-ws?format=zip", nil)
	r.SetPathValue("username", "alice")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	gitServer().handleGitZip(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no auth, got %d", w.Code)
	}
}

func TestHandleGitInfoRefs_InvalidToken_Returns401(t *testing.T) {
	s := &server{
		logger: discardLogger(),
		tokens: &fakeTokenStore{lookupFn: func(_ context.Context, _ string) (string, error) { return "", nil }},
	}
	r := httptest.NewRequest(http.MethodGet, "/git/alice/my-ws/info/refs?service=git-upload-pack", nil)
	r.SetBasicAuth("alice", "cpt_badtoken")
	r.SetPathValue("username", "alice")
	r.SetPathValue("slug", "my-ws")
	w := httptest.NewRecorder()
	s.handleGitInfoRefs(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired/unknown token, got %d", w.Code)
	}
}

// --- git against the real handlers -------------------------------------------

// The plugins the git tests serve: two in workspace "ws", the second the newer
// one, and one in workspace "other".
const (
	gitPluginOld   = "11111111-1111-4111-8111-111111111111"
	gitPluginNew   = "22222222-2222-4222-8222-222222222222"
	gitPluginOther = "33333333-3333-4333-8333-333333333333"
)

// gitPluginStore answers the lookups loadBundle makes beyond what
// fakePluginStore implements.
type gitPluginStore struct {
	*fakePluginStore
	names map[string]string // plugin id → name, so a test can rename one
}

func newGitPluginStore() gitPluginStore {
	return gitPluginStore{&fakePluginStore{}, map[string]string{
		gitPluginOld: "older", gitPluginNew: "newer", gitPluginOther: "elsewhere",
	}}
}

func (gitPluginStore) GetWorkspaceID(_ context.Context, _, slug string) (string, error) {
	return uuid.NewSHA1(uuid.Nil, []byte(slug)).String(), nil
}

func (g gitPluginStore) GetWorkspacePlugin(ctx context.Context, workspaceID, pluginID string) (pluginRow, error) {
	slug := "ws"
	if pluginID == gitPluginOther {
		slug = "other"
	}
	wsID, _ := g.GetWorkspaceID(ctx, "", slug)
	name, ok := g.names[pluginID]
	if !ok || wsID != workspaceID {
		return pluginRow{}, pgx.ErrNoRows
	}
	return pluginRow{ID: pluginID, Name: name, Version: "0.1.0", Description: "Test"}, nil
}

func (gitPluginStore) ListPluginAgents(context.Context, string) ([]agentRow, error) { return nil, nil }

func gitServerWithBundle(t *testing.T) *server {
	t.Helper()
	return &server{
		logger:   discardLogger(),
		keyStore: newTestKeyStore(t),
		rbac:     &fakeRBAC{hasAllowed: true},
		plugins:  newGitPluginStore(),
		tokens:   &fakeTokenStore{lookupFn: func(context.Context, string) (string, error) { return "partner", nil }},
		partnerCollective: func(context.Context, string) (string, string, error) {
			return "c-uuid", "c0", nil
		},
	}
}

// gitRemote serves the /git/ routes and returns the older plugin's repository URL
// and a runner for git with the user's own config ignored.
func gitRemote(t *testing.T) (string, func(dir string, args ...string) (string, error)) {
	t.Helper()
	url, git := gitRoutes(t, gitServerWithBundle(t))
	return url + "/git/c0/ws/" + gitPluginOld, git
}

// gitRoutes serves the real /git/ routes and returns the server's URL and the
// git runner.
func gitRoutes(t *testing.T, s *server) (string, func(dir string, args ...string) (string, error)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}
	mux := http.NewServeMux()
	s.registerGitRoutes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	auth := "http.extraHeader=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("user:pat"))
	git := func(dir string, args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-c", "credential.helper=", "-c", auth}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	return ts.URL, git
}

func mustGit(t *testing.T, git func(string, ...string) (string, error), dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func TestGitClone_ProducesValidWorkingTree(t *testing.T) {
	for name, args := range map[string][]string{
		"full":    {"clone"},
		"shallow": {"clone", "--depth", "1"},
	} {
		t.Run(name, func(t *testing.T) {
			url, git := gitRemote(t)
			dir := filepath.Join(t.TempDir(), "bundle")
			mustGit(t, git, "", append(args, url, dir)...)
			for _, want := range []string{"plugin.json", ".agents/harness/plugin.json", "AGENTS.md", "CHECKSUMS.sha256"} {
				if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
					t.Fatalf("%s missing from cloned working tree: %v", want, err)
				}
			}
			mustGit(t, git, dir, "fsck")
		})
	}
}

// `ynh install --ref <sha>` fetches the commit by its SHA at depth 1.
func TestGitFetch_ShallowBySHA(t *testing.T) {
	url, git := gitRemote(t)
	sha, _, _ := strings.Cut(mustGit(t, git, "", "ls-remote", url, "HEAD"), "\t")

	dir := t.TempDir()
	mustGit(t, git, dir, "init", "-q")
	mustGit(t, git, dir, "fetch", "--depth", "1", url, sha)
	if got := mustGit(t, git, dir, "rev-parse", "FETCH_HEAD"); got != sha {
		t.Fatalf("FETCH_HEAD = %s, want %s", got, sha)
	}

	if out, err := git(dir, "fetch", "--depth", "1", url, strings.Repeat("1", 40)); err == nil {
		t.Fatalf("fetch of a SHA the repository does not hold succeeded:\n%s", out)
	}
}

// A repository with history of its own offers it as "have" lines over several
// rounds before "done", and git gzips the larger requests.
func TestGitFetch_ShallowIntoRepositoryWithHistory(t *testing.T) {
	url, git := gitRemote(t)
	sha, _, _ := strings.Cut(mustGit(t, git, "", "ls-remote", url, "HEAD"), "\t")

	dir := t.TempDir()
	mustGit(t, git, dir, "init", "-q")
	for i := range 100 {
		mustGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("c%d", i))
	}
	mustGit(t, git, dir, "fetch", "--depth", "1", url, sha)
	mustGit(t, git, dir, "cat-file", "-e", sha+"^{tree}")
}

func TestReadUploadRequest_Malformed(t *testing.T) {
	s := gitServerWithBundle(t)
	r := httptest.NewRequest(http.MethodPost, "/git/c0/ws/"+gitPluginOld+"/git-upload-pack", strings.NewReader("zzzz"))
	r.SetBasicAuth("user", "pat")
	r.SetPathValue("collective", "c0")
	r.SetPathValue("slug", "ws")
	r.SetPathValue("plugin_id", gitPluginOld)
	w := httptest.NewRecorder()
	s.handleGitUploadPack(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a malformed request, got %d", w.Code)
	}
}

// gitGet reads an address as curl would, with a token unless anonymous.
func gitGet(t *testing.T, url string, anonymous bool) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !anonymous {
		req.SetBasicAuth("user", "pat")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, body
}

// manifestName is the name the bundle's ynh manifest gives it.
func manifestName(t *testing.T, raw []byte) string {
	t.Helper()
	var m struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("manifest: %v\n%s", err, raw)
	}
	return m.Name
}

// Each address gives its own plugin, however it is fetched, and goes on doing so
// after a rename.
func TestGitAddress_GivesThePluginItNames(t *testing.T) {
	s := gitServerWithBundle(t)
	store := newGitPluginStore()
	s.plugins = store
	url, git := gitRoutes(t, s)

	check := func(id, want string) {
		t.Helper()
		address := url + "/git/c0/ws/" + id
		for _, args := range [][]string{{"clone"}, {"clone", "--depth", "1"}} {
			dir := filepath.Join(t.TempDir(), "bundle")
			mustGit(t, git, "", append(args, address, dir)...)
			raw, err := os.ReadFile(filepath.Join(dir, ".agents", "harness", "plugin.json"))
			if err != nil {
				t.Fatal(err)
			}
			if got := manifestName(t, raw); got != want {
				t.Errorf("git %v gave plugin %q, want %q", args, got, want)
			}
		}

		status, header, body := gitGet(t, address+"?format=zip", false)
		if status != http.StatusOK {
			t.Fatalf("ZIP of %s: status %d: %s", want, status, body)
		}
		if got := header.Get("Content-Disposition"); got != `attachment; filename="`+want+`.zip"` {
			t.Errorf("Content-Disposition = %q", got)
		}
		zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			t.Fatal(err)
		}
		f, err := zr.Open(".agents/harness/plugin.json")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		if got := manifestName(t, raw); got != want {
			t.Errorf("ZIP gave plugin %q, want %q", got, want)
		}
	}

	check(gitPluginOld, "older")
	check(gitPluginNew, "newer")
	store.names[gitPluginOld] = "renamed"
	check(gitPluginOld, "renamed")
}

// A reader of one workspace gets nothing of another's, and every address that
// names no plugin of theirs looks the same.
func TestGitAddress_NotFound(t *testing.T) {
	url, _ := gitRoutes(t, gitServerWithBundle(t))
	for name, path := range map[string]string{
		"another workspace's plugin": "/git/c0/ws/" + gitPluginOther,
		"wrong collective":           "/git/c1/ws/" + gitPluginOld,
		"unknown plugin":             "/git/c0/ws/44444444-4444-4444-8444-444444444444",
		"malformed plugin id":        "/git/c0/ws/older",
	} {
		for _, suffix := range []string{"?format=zip", "/info/refs?service=git-upload-pack"} {
			status, _, body := gitGet(t, url+path+suffix, false)
			if status != http.StatusNotFound || string(body) != "not found\n" {
				t.Errorf("%s (%s): status %d %q, want 404 not found", name, suffix, status, body)
			}
		}
	}
}

// The address used before named no plugin. It says where to get the new one, and
// git shows that to the person.
func TestGitAddress_OldFormIsRefused(t *testing.T) {
	url, git := gitRoutes(t, gitServerWithBundle(t))
	for _, path := range []string{"/git/c0/ws", "/git/c0/ws?format=zip", "/git/c0/ws/info/refs?service=git-upload-pack"} {
		for _, anonymous := range []bool{false, true} {
			status, _, body := gitGet(t, url+path, anonymous)
			if status != http.StatusNotFound || strings.TrimSpace(string(body)) != gitNoPluginMessage {
				t.Errorf("%s (anonymous %v): status %d %q", path, anonymous, status, body)
			}
		}
	}

	out, err := git("", "clone", url+"/git/c0/ws", filepath.Join(t.TempDir(), "bundle"))
	if err == nil || !strings.Contains(out, gitNoPluginMessage) {
		t.Errorf("git clone of the old address: err %v, output:\n%s", err, out)
	}
}
