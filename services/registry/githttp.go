// githttp.go — workspace git smart HTTP endpoint (ADR-0062, Slice 4).
//
// Serves a synthetic, read-only git repository for each plugin. The repository
// is assembled on the fly from the live DB state: skill bodies are decrypted,
// frontmatter is serialised to YAML, and a checksum file is signed with the
// collective Ed25519 key.
//
// Routes (registerGitRoutes):
//
//	GET  /git/.well-known/signing-key                       (public)
//	GET  /git/{collective}/{slug}/{plugin_id}/info/refs?service=git-upload-pack
//	POST /git/{collective}/{slug}/{plugin_id}/git-upload-pack
//	GET  /git/{collective}/{slug}/{plugin_id}?format=zip    (ZIP download)
//
// The address without a plugin id, used before, answers 404 with what to do.
package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillspec"
)

// --- bundle types ------------------------------------------------------------

// bundleFile is one file in the synthetic tree.
type bundleFile struct {
	path    string // slash-separated, no leading slash
	content []byte
}

// errSkillNotConformant is the sentinel a skill render returns when the skill
// fails the spec; assembleBundle promotes it to a bundleConformanceError.
var errSkillNotConformant = errors.New("skill not spec-conformant")

// bundleConformanceError marks a bundle that could not be assembled because one
// of its skills fails the spec (ADR-0081). Handlers surface its message to the
// client so the failure is actionable, rather than a generic 500.
type bundleConformanceError struct{ msg string }

func (e *bundleConformanceError) Error() string { return e.msg }

// --- bundle assembly ---------------------------------------------------------

// assembleBundle builds all files for the plugin's synthetic git tree.
// It decrypts skill bodies, generates frontmatter YAML, and produces
// plugin.json, .agents/harness/plugin.json (the manifest ynh reads), AGENTS.md,
// one file per agent under agents/, and per-skill SKILL.md.
// Per-skill packaging stores (ADR-0085) are materialised flat under
// skills/<name>/references/. Checksums and signature are appended last.
func (s *server) assembleBundle(ctx context.Context, collectiveID string, workspaceID uuid.UUID, plugin pluginRow, agents []agentRow, agentSkills map[string][]skillRow, pluginSkills []skillRow) ([]bundleFile, error) {
	var files []bundleFile

	// The skills that ship: every agent's enabled skills (agent order, primary
	// first) followed by the plugin's extra skills, deduplicated by skill ID.
	// This single set drives plugin.json, the SKILL.md files, and packaging.
	seenSkillIDs := map[string]bool{}
	var distinctSkills []skillRow
	addSkill := func(sk skillRow) {
		if seenSkillIDs[sk.ID] {
			return
		}
		seenSkillIDs[sk.ID] = true
		distinctSkills = append(distinctSkills, sk)
	}
	for _, a := range agents {
		for _, sk := range agentSkills[a.ID] {
			addSkill(sk)
		}
	}
	for _, sk := range pluginSkills {
		addSkill(sk)
	}

	// plugin.json
	agentNames, err := agentFileNames(agents)
	if err != nil {
		return nil, err
	}
	agentPaths := make([]string, 0, len(agents))
	for _, name := range agentNames {
		agentPaths = append(agentPaths, agentPath(name))
	}
	skillPaths := make([]string, 0, len(distinctSkills))
	for _, sk := range distinctSkills {
		skillPaths = append(skillPaths, fmt.Sprintf("skills/%s/SKILL.md", sk.Name))
	}
	pluginJSON, _ := json.MarshalIndent(map[string]any{
		"name":        plugin.Name,
		"version":     plugin.Version,
		"description": plugin.Description,
		"agents":      agentPaths,
		"skills":      skillPaths,
	}, "", "  ")
	files = append(files, bundleFile{"plugin.json", pluginJSON})

	// .agents/harness/plugin.json: ynh takes the bundle's name and version from
	// here and refuses any field it does not know, so only its own go in.
	harnessJSON, _ := json.MarshalIndent(map[string]any{
		"$schema":     ynhPluginSchema,
		"name":        harnessName(plugin),
		"version":     plugin.Version,
		"description": plugin.Description,
	}, "", "  ")
	files = append(files, bundleFile{".agents/harness/plugin.json", harnessJSON})

	// AGENTS.md
	var agentsMD strings.Builder
	agentsMD.WriteString("# Agents in this plugin\n\n")
	if len(agents) > 0 {
		primary := agents[0]
		fmt.Fprintf(&agentsMD, "Primary agent: %s\n", primary.Name)
		if desc := agentSummary(primary); desc != "" {
			agentsMD.WriteString(desc + "\n")
		}
		if len(agents) > 1 {
			agentsMD.WriteString("\nAdditional agents:\n")
			for _, a := range agents[1:] {
				if desc := agentSummary(a); desc != "" {
					fmt.Fprintf(&agentsMD, "- %s: %s\n", a.Name, desc)
				} else {
					fmt.Fprintf(&agentsMD, "- %s\n", a.Name)
				}
			}
		}
	}
	files = append(files, bundleFile{"AGENTS.md", []byte(agentsMD.String())})

	// One file per agent, directly in agents/: ynh reads them nowhere else.
	for i, a := range agents {
		a.Slug = agentNames[i] // an unnamed agent is called by its file's name
		md, err := renderAgentMD(a)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", a.Name, err)
		}
		files = append(files, bundleFile{agentPaths[i], md})
	}

	// Per-skill SKILL.md, over the unified ship set computed above.
	for _, sk := range distinctSkills {
		body, err := skills.Decrypt(ctx, workspaceID, sk.BodyEncrypted, sk.BodyIV, s.keyStore)
		if err != nil {
			return nil, fmt.Errorf("skill %s: decrypt: %w", sk.Name, err)
		}
		md, err := renderSkillMD(sk, body)
		if err != nil {
			if errors.Is(err, errSkillNotConformant) {
				return nil, &bundleConformanceError{msg: err.Error()}
			}
			return nil, fmt.Errorf("skill %s: render: %w", sk.Name, err)
		}
		files = append(files, bundleFile{fmt.Sprintf("skills/%s/SKILL.md", sk.Name), md})
		// evals/evals.json (ADR-0140): materialise the authored eval cases as a
		// virtual file when present, so a cloned workspace can run the lap-top
		// runner against the same suite. A nil evals_json ships no file (the same
		// way a skill with no scripts ships no scripts/ content).
		if len(sk.EvalsJSON) > 0 && string(sk.EvalsJSON) != "null" {
			files = append(files, bundleFile{fmt.Sprintf("skills/%s/evals/evals.json", sk.Name), evalsJSONPretty(sk.EvalsJSON)})
		}
		// Directory stubs.
		for _, dir := range []string{"scripts", "references", "assets"} {
			files = append(files, bundleFile{fmt.Sprintf("skills/%s/%s/.gitkeep", sk.Name, dir), []byte{}})
		}
	}

	// Per-skill packaging stores (ADR-0085): each skill's bound stores' items become
	// skills/<name>/references/<item> — FLAT, no store-name segment. Kept as a separate
	// call so the merge with the parallel skill-validation export work stays trivial. A
	// packaging fetch failure (unreachable backend / decrypt error / size cap), or an
	// item-name collision across two of a skill's stores, fails the whole export rather
	// than shipping a partial harness.
	packagingFiles, err := s.appendSkillPackaging(ctx, collectiveID, workspaceID, distinctSkills)
	if err != nil {
		return nil, err
	}
	files = append(files, packagingFiles...)

	// CHECKSUMS.sha256
	checksums := buildChecksums(files)
	files = append(files, bundleFile{"CHECKSUMS.sha256", checksums})

	// CHECKSUMS.sha256.sig (Ed25519 signature if key is configured)
	if s.signingKey != nil {
		sig := ed25519.Sign(s.signingKey, checksums)
		files = append(files, bundleFile{"CHECKSUMS.sha256.sig", []byte(base64.StdEncoding.EncodeToString(sig))})
	}

	return files, nil
}

// ynh's rule for a harness name, and the runs of characters outside letters and
// digits that become one hyphen, as in an agent slug.
var (
	harnessNameValid = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	harnessNameGap   = regexp.MustCompile(`[^a-zA-Z0-9]+`)
)

// harnessName is the plugin's name as ynh accepts it. A plugin may be called
// anything, so a name ynh refuses is slugged the way an agent's is. When nothing
// is left, the plugin's id goes into the name, so two such plugins do not get the
// same ynh command. Two plugins that convert to the same name do share one.
func harnessName(p pluginRow) string {
	if harnessNameValid.MatchString(p.Name) {
		return p.Name
	}
	if slug := strings.Trim(strings.ToLower(harnessNameGap.ReplaceAllString(p.Name, "-")), "-"); slug != "" {
		return slug
	}
	id, _, _ := strings.Cut(p.ID, "-")
	return "plugin-" + id
}

func agentPath(name string) string { return "agents/" + name + ".md" }

// agentFileNames gives each agent, in order, the name of its file under agents/.
// Agent names that convert to the same slug ("My Agent" and "my-agent") would
// be written to one path, where only one survives, so each of those also takes
// the end of its id. So does a name with no letters or digits to keep. The end,
// because seeded ids share their beginning.
func agentFileNames(agents []agentRow) ([]string, error) {
	names := make([]string, len(agents))
	count := map[string]int{}
	for i, a := range agents {
		names[i] = strings.Trim(a.Slug, "-")
		count[names[i]]++
	}
	taken := map[string]bool{}
	for i, a := range agents {
		if slug := names[i]; slug == "" || count[slug] > 1 {
			if slug == "" {
				slug = "agent"
			}
			names[i] = slug + "-" + a.ID[strings.LastIndex(a.ID, "-")+1:]
		}
		if taken[names[i]] {
			return nil, fmt.Errorf("two agents would be written to %s: rename agent %q", agentPath(names[i]), a.Name)
		}
		taken[names[i]] = true
	}
	return names, nil
}

// evalsJSONPretty indents the stored evals_json for the bundle file, falling
// back to the raw bytes if it isn't re-indentable.
func evalsJSONPretty(raw json.RawMessage) []byte {
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return raw
	}
	buf.WriteByte('\n')
	return buf.Bytes()
}

// agentFrontmatter is the frontmatter of the agent's file: what is stored for
// it, with the agent's own description where that gives none.
func agentFrontmatter(a agentRow) map[string]any {
	var fm map[string]any
	if err := json.Unmarshal(a.Frontmatter, &fm); err != nil || fm == nil {
		fm = map[string]any{}
	}
	if d := fm["description"]; (d == nil || d == "") && strings.TrimSpace(a.Description) != "" {
		fm["description"] = a.Description
	}
	return fm
}

// agentSummary is the agent's description on one line, for AGENTS.md.
func agentSummary(a agentRow) string {
	d, _ := agentFrontmatter(a)["description"].(string)
	return strings.Join(strings.Fields(d), " ")
}

// yamlDescription is the description's frontmatter entry. It is double-quoted:
// the encoder's block style loses a leading line break. No "---" is left in it,
// because some readers (Claude Code is one) end the frontmatter at the first one
// wherever it is.
func yamlDescription(d string) ([]byte, error) {
	out, err := yaml.Marshal(map[string]*yaml.Node{
		"description": {Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.DoubleQuotedStyle, Value: d},
	})
	// \x2D is YAML's escape for a hyphen. A run of five or more needs two passes.
	for bytes.Contains(out, []byte("---")) {
		out = bytes.ReplaceAll(out, []byte("---"), []byte(`-\x2D-`))
	}
	return out, err
}

// renderAgentMD produces an agent's file: YAML frontmatter + system_prompt body.
func renderAgentMD(a agentRow) ([]byte, error) {
	fm := agentFrontmatter(a)
	// Ensure name is present.
	if _, ok := fm["name"]; !ok {
		fm["name"] = a.Slug
	}
	var fmYAML []byte
	if d, ok := fm["description"].(string); ok {
		delete(fm, "description")
		line, err := yamlDescription(d)
		if err != nil {
			return nil, err
		}
		fmYAML = line
	}
	rest, err := yaml.Marshal(fm)
	if err != nil {
		return nil, err
	}
	fmYAML = append(fmYAML, rest...)
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fmYAML)
	buf.WriteString("---\n\n")
	buf.WriteString(a.SystemPrompt)
	if !strings.HasSuffix(a.SystemPrompt, "\n") {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// renderSkillMD produces SKILL.md with YAML frontmatter + decrypted body.
// All JSONB frontmatter keys pass through verbatim (spec-compliant + extensible).
//
// Export is a conformance gate (ADR-0081): a signed bundle must never ship a
// skill that a downstream YNH harness would choke on, so a skill with error-level
// findings fails the whole bundle with an actionable message naming the skill and
// its problems — rather than silently shipping or silently dropping it.
func renderSkillMD(sk skillRow, body []byte) ([]byte, error) {
	var fm map[string]any
	if err := json.Unmarshal(sk.Frontmatter, &fm); err != nil {
		fm = map[string]any{}
	}
	if _, ok := fm["name"]; !ok {
		fm["name"] = sk.Name
	}

	if res := skillspec.ValidateParts(sk.Name, fm, body, sk.Name); !res.OK() {
		return nil, fmt.Errorf("%w: skill %q cannot be exported — %s", errSkillNotConformant, sk.Name, res.Summary())
	}

	fmYAML, err := yaml.Marshal(fm)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fmYAML)
	buf.WriteString("---\n\n")
	buf.Write(body)
	if len(body) > 0 && body[len(body)-1] != '\n' {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// buildChecksums returns the content of CHECKSUMS.sha256 —
// one "sha256  path" line per file.
func buildChecksums(files []bundleFile) []byte {
	var buf bytes.Buffer
	for _, f := range files {
		sum := sha256.Sum256(f.content)
		fmt.Fprintf(&buf, "%x  %s\n", sum, f.path)
	}
	return buf.Bytes()
}

// --- git tree builder --------------------------------------------------------

// buildGitTree converts a flat file list into a nested git object tree.
// Returns all pack entries (blobs + subtrees + root tree) and the root tree ID.
func buildGitTree(files []bundleFile) ([]packEntry, gitObjectID) {
	type dirEntry struct {
		mode string
		name string
		id   gitObjectID
	}
	dirs := map[string][]dirEntry{}

	var packs []packEntry

	// Seed blobs and leaf directory entries.
	for _, f := range files {
		data := f.content
		id := blobID(data)
		packs = append(packs, packEntry{3, data})
		parts := strings.Split(f.path, "/")
		name := parts[len(parts)-1]
		dir := strings.Join(parts[:len(parts)-1], "/")
		dirs[dir] = append(dirs[dir], dirEntry{"100644", name, id})
	}

	// Collect ALL non-root directory paths (including intermediate ones by
	// inspecting every file path), then sort deepest-first so child trees
	// are built before their parents are referenced.
	seen := map[string]bool{}
	for _, f := range files {
		parts := strings.Split(f.path, "/")
		for i := 1; i < len(parts); i++ {
			d := strings.Join(parts[:i], "/")
			seen[d] = true
		}
	}
	allDirs := make([]string, 0, len(seen))
	for d := range seen {
		allDirs = append(allDirs, d)
	}
	sort.Slice(allDirs, func(i, j int) bool {
		return strings.Count(allDirs[i], "/") > strings.Count(allDirs[j], "/")
	})

	for _, dir := range allDirs {
		entries := dirs[dir]
		treeEntries := make([]gitTreeEntry, len(entries))
		for i, e := range entries {
			treeEntries[i] = gitTreeEntry(e)
		}
		td := treeData(treeEntries)
		id := hashObject("tree", td)
		packs = append(packs, packEntry{2, td})

		parent := ""
		if idx := strings.LastIndex(dir, "/"); idx >= 0 {
			parent = dir[:idx]
		}
		name := dir
		if idx := strings.LastIndex(dir, "/"); idx >= 0 {
			name = dir[idx+1:]
		}
		dirs[parent] = append(dirs[parent], dirEntry{"40000", name, id})
	}

	// Root tree.
	rootEntries := dirs[""]
	treeEntries := make([]gitTreeEntry, len(rootEntries))
	for i, e := range rootEntries {
		treeEntries[i] = gitTreeEntry(e)
	}
	td := treeData(treeEntries)
	rootID := hashObject("tree", td)
	packs = append(packs, packEntry{2, td})

	return packs, rootID
}

// --- HTTP handlers -----------------------------------------------------------

// registerGitRoutes mounts the /git/ routes.
func (s *server) registerGitRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /git/.well-known/signing-key", s.handleGitSigningKey)
	mux.HandleFunc("GET /git/{collective}/{slug}/{plugin_id}/info/refs", s.handleGitInfoRefs)
	mux.HandleFunc("POST /git/{collective}/{slug}/{plugin_id}/git-upload-pack", s.handleGitUploadPack)
	mux.HandleFunc("GET /git/{collective}/{slug}/{plugin_id}", s.handleGitZip)
	mux.HandleFunc("GET /git/{collective}/{slug}/info/refs", handleGitNoPlugin)
	mux.HandleFunc("POST /git/{collective}/{slug}/git-upload-pack", handleGitNoPlugin)
	mux.HandleFunc("GET /git/{collective}/{slug}", handleGitNoPlugin)
}

// gitNoPluginMessage answers an address that names no plugin. git prints a
// plain-text error body to the person running it.
const gitNoPluginMessage = "This address names no plugin: copy the install address from the plugin's page."

func handleGitNoPlugin(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, gitNoPluginMessage, http.StatusNotFound)
}

// errNoBundle: the address names no plugin of this workspace and collective.
var errNoBundle = errors.New("no such bundle")

// GET /git/.well-known/signing-key
// Returns the Ed25519 public key as raw bytes (base64-encoded body).
func (s *server) handleGitSigningKey(w http.ResponseWriter, r *http.Request) {
	if s.signingPublicKey == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(s.signingPublicKey)))
}

// writeBundleError surfaces a bundle-load failure. A spec-conformance failure is
// the client's to fix, so it is returned as 422 with the actionable message; any
// other failure is an opaque 500.
func (s *server) writeBundleError(w http.ResponseWriter, err error) {
	if errors.Is(err, errNoBundle) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	var ce *bundleConformanceError
	if errors.As(err, &ce) {
		s.logger.Warn("githttp: bundle blocked by non-conformant skill", "err", err)
		http.Error(w, ce.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.logger.Error("githttp: load bundle", "err", err)
	http.Error(w, "bundle assembly failed", http.StatusInternalServerError)
}

// GET /git/{collective}/{slug}/{plugin_id}/info/refs?service=git-upload-pack
func (s *server) handleGitInfoRefs(w http.ResponseWriter, r *http.Request) {
	b, err := s.loadBundle(r)
	if err != nil {
		s.writeBundleError(w, err)
		return
	}
	if b == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="collective"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
	w.Header().Set("Cache-Control", "no-cache")

	_ = pktLine(w, "# service=git-upload-pack\n")
	_ = pktFlush(w)

	caps := "multi_ack_detailed thin-pack side-band side-band-64k ofs-delta shallow no-progress include-tag agent=collective/1.0"
	_ = pktLine(w, fmt.Sprintf("%s HEAD\x00%s symref=HEAD:refs/heads/main\n", b.commit, caps))
	_ = pktLine(w, fmt.Sprintf("%s refs/heads/main\n", b.commit))
	_ = pktFlush(w)
}

// POST /git/{collective}/{slug}/{plugin_id}/git-upload-pack
func (s *server) handleGitUploadPack(w http.ResponseWriter, r *http.Request) {
	b, err := s.loadBundle(r)
	if err != nil {
		s.writeBundleError(w, err)
		return
	}
	if b == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="collective"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	req, err := readUploadRequest(r)
	if err != nil {
		http.Error(w, "malformed upload-pack request", http.StatusBadRequest)
		return
	}

	var packData []byte
	if req.done {
		packData, err = buildPackData(b.files, b.commitMsg)
		if err != nil {
			s.logger.Error("githttp: build packdata", "err", err)
			http.Error(w, "packfile assembly failed", http.StatusInternalServerError)
			return
		}
	}

	w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	// A client that asked for a depth reads the shallow section first. It is
	// always empty: the one commit has no parent, so every depth is complete.
	if req.deepen {
		if err := pktFlush(w); err != nil {
			return
		}
	}
	// Without "done" this is one round of a longer negotiation (stateless
	// HTTP): answer NAK to a batch of haves and send no pack yet.
	if !req.done {
		if req.haves {
			_ = pktLine(w, "NAK\n")
		}
		return
	}
	if err := pktLine(w, "NAK\n"); err != nil {
		return
	}
	// Stream packfile via sideband channel 1 in chunks.
	for i := 0; i < len(packData); i += maxSideBandData {
		end := i + maxSideBandData
		if end > len(packData) {
			end = len(packData)
		}
		if err := pktSideBand1(w, packData[i:end]); err != nil {
			return
		}
	}
	_ = pktFlush(w)
}

// uploadRequest is what a git-upload-pack request asks for, as far as a
// repository of one parentless commit needs to know.
type uploadRequest struct {
	deepen bool // a depth was asked for (git clone or fetch --depth)
	haves  bool // the client offered commits it already holds
	done   bool // negotiation is over: send the pack
}

// maxUploadRequest bounds the negotiation read, after decompression.
const maxUploadRequest = 10 << 20

// readUploadRequest reads a protocol v0 upload-pack request: want and deepen
// lines up to a flush, then "have" batches, then "done". git gzips the larger
// ones.
func readUploadRequest(r *http.Request) (uploadRequest, error) {
	var req uploadRequest
	var body io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			return req, err
		}
		defer func() { _ = zr.Close() }()
		body = zr
	}
	body = io.LimitReader(body, maxUploadRequest)

	wants, err := readPktLines(body)
	for _, l := range wants {
		req.deepen = req.deepen || strings.HasPrefix(l, "deepen ")
	}
	for err == nil {
		var lines []string
		lines, err = readPktLines(body)
		for _, l := range lines {
			req.haves = req.haves || strings.HasPrefix(l, "have ")
			req.done = req.done || strings.TrimSuffix(l, "\n") == "done"
		}
	}
	if errors.Is(err, io.EOF) { // "done" has no flush after it
		err = nil
	}
	return req, err
}

// GET /git/{collective}/{slug}/{plugin_id}?format=zip
func (s *server) handleGitZip(w http.ResponseWriter, r *http.Request) {
	b, err := s.loadBundle(r)
	if err != nil {
		s.writeBundleError(w, err)
		return
	}
	if b == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, b.name))

	zw := zip.NewWriter(w)
	for _, f := range b.files {
		zf, err := zw.Create(f.path)
		if err != nil {
			return
		}
		if _, err := zf.Write(f.content); err != nil {
			return
		}
	}
	if err := zw.Close(); err != nil {
		return
	}
}

// gitBundle is one plugin's repository: its files, the name its manifest gives
// it, and its one commit.
type gitBundle struct {
	files     []bundleFile
	name      string
	commit    string // hex SHA-1
	commitMsg string
}

// loadBundle authenticates the request, looks up the plugin the address names,
// and assembles its bundle. Returns (nil, nil) when auth fails (caller handles
// 401) and errNoBundle when the address names nothing the caller can have.
func (s *server) loadBundle(r *http.Request) (*gitBundle, error) {
	// HTTP Basic auth — username ignored, password is the PAT.
	_, pat, ok := r.BasicAuth()
	if !ok || pat == "" {
		return nil, nil
	}
	sum := sha256.Sum256([]byte(pat))
	tokenHash := hex.EncodeToString(sum[:])
	callerID, err := s.tokens.LookupToken(r.Context(), tokenHash)
	if err != nil || callerID == "" {
		return nil, err
	}

	slug := r.PathValue("slug")

	// The collective is the PAT owner's, never the address's; the address has to
	// agree with it.
	collectiveID, collectiveSlug, err := s.partnerCollective(r.Context(), callerID)
	if err != nil {
		return nil, fmt.Errorf("resolve collective: %w", err)
	}
	if r.PathValue("collective") != collectiveSlug {
		return nil, errNoBundle
	}

	// Authorise: caller must have plugin:read on the workspace.
	wsID, err := s.plugins.GetWorkspaceID(r.Context(), collectiveID, slug)
	if err != nil {
		return nil, nil // workspace not found → auth failure
	}
	allowed, err := s.rbac.HasPermission(r.Context(), collectiveID, callerID, "plugin:read", "workspace", wsID)
	if err != nil || !allowed {
		return nil, err
	}

	// By id and workspace together: the permission above is on this workspace,
	// so it must not reach another one's plugin.
	pluginID, err := uuid.Parse(r.PathValue("plugin_id"))
	if err != nil {
		return nil, errNoBundle
	}
	plugin, err := s.plugins.GetWorkspacePlugin(r.Context(), wsID, pluginID.String())
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoBundle
	}
	if err != nil {
		return nil, fmt.Errorf("get plugin: %w", err)
	}

	agents, err := s.plugins.ListPluginAgents(r.Context(), plugin.ID)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}

	agentSkills := map[string][]skillRow{}
	for _, a := range agents {
		sks, err := s.plugins.ListEnabledSkillsForAgent(r.Context(), a.ID)
		if err != nil {
			return nil, fmt.Errorf("list skills for agent %s: %w", a.ID, err)
		}
		agentSkills[a.ID] = sks
	}

	// Extra skills attached directly to the plugin (plugin_skills) ship alongside
	// the agent-derived ones, deduplicated by skill ID at assembly.
	pluginSkills, err := s.plugins.ListSkillsForPluginWithBody(r.Context(), plugin.ID)
	if err != nil {
		return nil, fmt.Errorf("list plugin skills: %w", err)
	}

	wsUUID, err := uuid.Parse(wsID)
	if err != nil {
		return nil, err
	}

	files, err := s.assembleBundle(r.Context(), collectiveID, wsUUID, plugin, agents, agentSkills, pluginSkills)
	if err != nil {
		return nil, err
	}

	// Build the git tree and commit to get the commit SHA.
	// commitMsg is also returned so upload-pack can build an identical packfile.
	_, rootTreeID := buildGitTree(files)
	commitMsg := fmt.Sprintf("Plugin %s v%s", plugin.Name, plugin.Version)
	cd := commitData(rootTreeID, commitMsg)
	commitID := hashObject("commit", cd)

	return &gitBundle{files: files, name: harnessName(plugin), commit: commitID.hex(), commitMsg: commitMsg}, nil
}

// buildPackData assembles the full packfile for the given file list and commit message.
// The message must match exactly what was used when computing the commit hash in info/refs.
func buildPackData(files []bundleFile, commitMsg string) ([]byte, error) {
	packEntries, rootTreeID := buildGitTree(files)

	cd := commitData(rootTreeID, commitMsg)
	packEntries = append(packEntries, packEntry{1, cd})

	return buildPackfile(packEntries)
}

// resolveCollectiveForPartner returns the id and slug of the partner's collective.
func (s *server) resolveCollectiveForPartner(ctx context.Context, partnerID string) (string, string, error) {
	var id, slug string
	err := s.db.QueryRow(ctx,
		`SELECT c.id::text, c.slug FROM partners p JOIN collectives c ON c.id = p.collective_id WHERE p.id = $1`,
		partnerID,
	).Scan(&id, &slug)
	return id, slug, err
}
