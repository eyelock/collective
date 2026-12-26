// External skill import — slice 1 of S8b (ADR-0152). Fetches a SKILL.md from
// an arbitrary git remote via go-git (in-process, no shell/CGO — the gateway
// AND registry both run distroless with no `git` binary available), statically
// validates it through the same skillspec gate every authored skill clears,
// and inserts it QUARANTINED (import_status='scanning'). It is not visible or
// usable anywhere until the security shield scan gateway kicks off next
// promotes it (clean) or deletes it outright (flagged/inconclusive) — see
// skill_security_store.go::resolveImportQuarantine in services/gateway.
//
// Update detection, re-scan-on-update, and foreign eval-suite translation are
// explicitly out of scope here (ADR-0152 §5) — separate, not-yet-designed
// follow-on slices.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillspec"
)

// fetchedSkill is one SKILL.md pulled from an external git source, decomposed
// into the platform's stored form (name/frontmatter/body), plus the exact
// commit it was fetched at.
type fetchedSkill struct {
	Name           string
	Frontmatter    json.RawMessage
	Body           []byte
	ResolvedCommit string
	// EvalsJSON is the raw, UNVALIDATED bytes of evals/evals.json alongside
	// SKILL.md, if the source repo ships one (ADR-0181 §Slice 4) — nil when
	// absent. Validation/near-miss translation happens in the caller, not here:
	// this function's job is fetching, not interpreting.
	EvalsJSON []byte
}

// isFullSHA reports whether ref looks like a full 40-hex-char git commit SHA
// (as opposed to a branch or tag name) — go-git cannot shallow-fetch an
// arbitrary commit by hash the way it can a named ref, so this path needs a
// full clone + checkout-by-hash instead.
func isFullSHA(ref string) bool {
	if len(ref) != 40 {
		return false
	}
	for _, c := range ref {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// cloneRepo clones url at ref (branch, tag, full commit SHA, or "" for the
// remote's default branch) into an in-memory filesystem — no disk writes,
// consistent with the registry's nonroot distroless runtime. Tries the
// cheapest shallow path first; only a full-SHA ref forces a full clone,
// since go-git cannot shallow-fetch an arbitrary commit by hash.
func cloneRepo(ctx context.Context, url, ref string) (*git.Repository, error) {
	if err := outbound.CheckURL(url); err != nil {
		return nil, err
	}
	fs := memfs.New()
	if ref == "" {
		return git.CloneContext(ctx, memory.NewStorage(), fs, &git.CloneOptions{
			URL: url, Depth: 1, SingleBranch: true,
		})
	}
	if isFullSHA(ref) {
		repo, err := git.CloneContext(ctx, memory.NewStorage(), fs, &git.CloneOptions{URL: url})
		if err != nil {
			return nil, err
		}
		w, err := repo.Worktree()
		if err != nil {
			return nil, err
		}
		if err := w.Checkout(&git.CheckoutOptions{Hash: plumbing.NewHash(ref)}); err != nil {
			return nil, fmt.Errorf("commit %q not found: %w", ref, err)
		}
		return repo, nil
	}
	// Try as a branch first (the common case), then as a tag.
	repo, err := git.CloneContext(ctx, memory.NewStorage(), fs, &git.CloneOptions{
		URL: url, Depth: 1, SingleBranch: true,
		ReferenceName: plumbing.NewBranchReferenceName(ref),
	})
	if err == nil {
		return repo, nil
	}
	return git.CloneContext(ctx, memory.NewStorage(), memfs.New(), &git.CloneOptions{
		URL: url, Depth: 1, SingleBranch: true,
		ReferenceName: plumbing.NewTagReferenceName(ref),
	})
}

// fetchExternalSkill clones sourceURL@ref, reads skillPath/SKILL.md (skillPath
// "" = repo root), and decomposes it into the platform's stored form. Returns
// a plain error with a caller-safe message — every failure mode here (bad URL,
// no such ref, no SKILL.md at the path, malformed frontmatter) is something
// the importing Partner needs to see verbatim, not a generic 500.
func fetchExternalSkill(ctx context.Context, sourceURL, ref, skillPath string) (fetchedSkill, error) {
	repo, err := cloneRepo(ctx, sourceURL, ref)
	if err != nil {
		return fetchedSkill{}, fmt.Errorf("could not fetch %q@%q: %w", sourceURL, ref, err)
	}
	head, err := repo.Head()
	if err != nil {
		return fetchedSkill{}, fmt.Errorf("could not resolve HEAD after fetch: %w", err)
	}
	w, err := repo.Worktree()
	if err != nil {
		return fetchedSkill{}, fmt.Errorf("could not open worktree: %w", err)
	}
	docPath := "SKILL.md"
	if skillPath != "" {
		docPath = strings.TrimSuffix(skillPath, "/") + "/SKILL.md"
	}
	f, err := w.Filesystem.Open(docPath)
	if err != nil {
		return fetchedSkill{}, fmt.Errorf("no %s found in %q@%q", docPath, sourceURL, ref)
	}
	defer func() { _ = f.Close() }()
	raw, err := readAllFrom(f)
	if err != nil {
		return fetchedSkill{}, fmt.Errorf("could not read %s: %w", docPath, err)
	}

	fmText, body, ok := skillspec.SplitFrontmatter(raw)
	if !ok {
		return fetchedSkill{}, fmt.Errorf("%s is missing the --- frontmatter block", docPath)
	}
	var fm map[string]any
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		return fetchedSkill{}, fmt.Errorf("%s frontmatter is not valid YAML: %w", docPath, err)
	}
	if fm == nil {
		fm = map[string]any{}
	}
	fmJSON, err := json.Marshal(fm)
	if err != nil {
		return fetchedSkill{}, fmt.Errorf("could not re-encode frontmatter: %w", err)
	}
	name, _ := fm["name"].(string)

	// evals/evals.json alongside SKILL.md, if present (ADR-0181 §Slice 4) —
	// absence is not an error, this is a best-effort "does the repo ship one."
	evalsDir := strings.TrimSuffix(skillPath, "/")
	evalsPath := "evals/evals.json"
	if evalsDir != "" {
		evalsPath = evalsDir + "/evals/evals.json"
	}
	var evalsRaw []byte
	if ef, everr := w.Filesystem.Open(evalsPath); everr == nil {
		evalsRaw, _ = readAllFrom(ef)
		_ = ef.Close()
	}

	return fetchedSkill{
		Name: name, Frontmatter: fmJSON, Body: body,
		ResolvedCommit: head.Hash().String(), EvalsJSON: evalsRaw,
	}, nil
}

// readAllFrom drains a billy.File — small helper since billy.File doesn't
// implement io.Reader's usual all-in-one helpers directly in a way that
// avoids an import just for this.
func readAllFrom(f interface{ Read([]byte) (int, error) }) ([]byte, error) {
	var out []byte
	buf := make([]byte, 32*1024)
	for {
		n, err := f.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			if err.Error() == "EOF" {
				return out, nil
			}
			return out, err
		}
	}
}

// POST /v1/workspaces/{slug}/skills/import
// Request: {"source_url": "...", "source_ref": "", "skill_path": ""}
// Mirrors handleCreateWorkspaceSkill's shape (workspace-scoped, no plugin
// required) rather than handleCreateSkill's plugin-scoped one — importing is
// a skill-library action, not something done from inside one specific plugin.
func (s *server) handleImportSkillFromGit(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")

	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	var req struct {
		SourceURL string `json:"source_url"`
		SourceRef string `json:"source_ref"`
		SkillPath string `json:"skill_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if strings.TrimSpace(req.SourceURL) == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "source_url is required"})
		return
	}

	fetched, err := fetchExternalSkill(r.Context(), req.SourceURL, req.SourceRef, req.SkillPath)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": fetchReason(err)})
		return
	}

	// Same static-conformance gate every authored skill clears (ADR-0156) —
	// external origin does not relax the bar (ADR-0152 §2).
	name, res, _ := validateSkill(fetched.Name, fetched.Frontmatter, fetched.Body)
	if !res.OK() {
		respondJSON(w, http.StatusBadRequest, findingsResponse(res))
		return
	}

	wsUUID, err := uuid.Parse(wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "invalid workspace id"})
		return
	}
	ct, iv, err := skills.Encrypt(r.Context(), wsUUID, fetched.Body, s.keyStore)
	if err != nil {
		s.logger.Error("import: skill encrypt failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "encryption failed"})
		return
	}

	sk, err := s.plugins.CreateSkill(r.Context(), wsID, cid, name, fetched.Frontmatter, ct, iv, "")
	if err != nil {
		if isSkillNameTaken(err) {
			respondSkillNameTaken(w)
			return
		}
		s.logger.Error("import: create skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	// Quarantine BEFORE this handler returns the id to anyone — the skill must
	// never be visible as usable ('native') even momentarily (ADR-0152 §3).
	if err := s.plugins.MarkSkillScanning(r.Context(), sk.ID); err != nil {
		s.logger.Error("import: mark scanning failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	if err := s.plugins.RecordExternalImport(r.Context(), sk.ID, req.SourceURL, req.SourceRef, fetched.ResolvedCommit, req.SkillPath, caller); err != nil {
		s.logger.Error("import: record provenance failed", "err", err)
		// Not fatal to the import itself — the skill exists and will still be
		// scanned/promoted; it just won't show "imported from X" provenance.
	}

	// Foreign eval-suite interop (ADR-0181 §Slice 4) — a fresh import has
	// nothing to clobber, so a usable suite is written unconditionally.
	evalsOutcome := resolveForeignEvals(fetched.EvalsJSON)
	if evalsOutcome.ValidJSON != nil {
		if err := s.plugins.SetSkillEvalsJSONIfEmpty(r.Context(), sk.ID, evalsOutcome.ValidJSON); err != nil {
			s.logger.Error("import: set evals failed", "err", err)
		}
	}

	respondJSON(w, http.StatusCreated, map[string]any{
		"id":              sk.ID,
		"name":            sk.Name,
		"frontmatter":     sk.Frontmatter,
		"import_status":   "scanning",
		"resolved_commit": fetched.ResolvedCommit,
		"warnings":        res.Warnings(),
		"eval_import":     evalImportResponse(evalsOutcome),
	})
}

// evalImportResponse renders a foreignEvalsOutcome as the honesty-pass
// notice ADR-0181 §Slice 4 requires: nil when the source shipped no
// evals/evals.json at all (nothing to report), otherwise names whether a
// usable suite was found and, if not, how many eval-like entries were seen
// but not translated — never silent about content that didn't make it in.
func evalImportResponse(o foreignEvalsOutcome) map[string]any {
	if o.ValidJSON == nil && o.CaseCount == 0 {
		return nil
	}
	if o.ValidJSON != nil {
		return map[string]any{"found": true, "usable": true, "translated": o.Translated, "case_count": o.CaseCount}
	}
	return map[string]any{
		"found": true, "usable": false, "case_count": o.CaseCount,
		"note": fmt.Sprintf("%d eval-like entries found in the source repo but not translated — author evals for this skill directly", o.CaseCount),
	}
}

// POST /v1/workspaces/{slug}/skills/{id}/reimport — re-fetch an already-
// imported skill from its recorded source (honesty amendment to ADR-0152 §5:
// a manual, Partner-triggered re-fetch). Re-resolves the same ref (a branch
// name naturally picks up the latest commit; a pinned SHA or tag re-fetches
// the identical content, which is still a legitimate way to re-run the shield
// against today's scanner rules).
//
// For an active skill the upstream content becomes a draft version (ADR-0186
// §7): live keeps serving what it already runs, the caller's follow-up scan
// examines the draft, and the owner makes it live once that scan is clean. An
// editor can do this (skill:write). The working copy is replaced, so unless
// replace_draft is set it refuses while the working copy has changes that are
// not live. A skill still quarantined or rejected has no good live version to
// protect: its content is overwritten and re-quarantined as before, which
// changes what agents run and so needs skill:publish.
//
// Request body optionally overrides source_ref for this one re-fetch; blank
// (the default) re-resolves whatever ref is already on record.
func (s *server) handleReimportSkill(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}
	// The skill must live in the workspace the permission was checked on;
	// otherwise skill:write in one workspace reaches another's skills.
	if !s.requireSkillInWorkspace(w, r, skillID, wsID) {
		return
	}
	importStatus, err := s.plugins.GetSkillImportStatus(r.Context(), skillID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return
	}
	asDraft := importStatus == "active"
	// Overwriting a quarantined or rejected skill changes what agents run,
	// so it is a publish (ADR-0186 §4), not an edit.
	if !asDraft {
		if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:publish", wsID); !ok {
			return
		}
	}

	existing, ok, err := s.plugins.GetExternalImport(r.Context(), skillID)
	if err != nil {
		s.logger.Error("reimport: load provenance failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	if !ok {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "this skill was not imported from git — nothing to re-import"})
		return
	}

	var req struct {
		SourceRef    string `json:"source_ref"`
		ReplaceDraft bool   `json:"replace_draft"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req) // absent/empty body = re-resolve the recorded ref
	}
	ref := strings.TrimSpace(req.SourceRef)

	if asDraft && !req.ReplaceDraft {
		state, err := s.skillVersions.SkillVersionState(r.Context(), skillID)
		if err != nil {
			s.logger.Error("reimport: load version state failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
			return
		}
		if state.Unpublished {
			respondJSON(w, http.StatusConflict, map[string]string{
				"status": "error", "code": "unpublished_changes",
				"reason": "this skill has changes that are not live; re-importing replaces them — resend with replace_draft to go ahead",
			})
			return
		}
	}

	// Promotion (ADR-0181 §Slice 3): if the Partner didn't ask for a specific
	// ref override — i.e. they're just taking the pending update the drift
	// badge already showed them — and a shadow scan already vetted that exact
	// candidate as clean, install it directly. No re-fetch (what was scanned
	// is byte-for-byte what installs), no re-quarantine (the skill was
	// 'active' before and stays 'active' throughout — zero downtime), one
	// shield scan total for this update instead of two.
	if ref == "" && asDraft {
		name, frontmatter, promoted, perr := s.plugins.TryPromoteShadowCandidate(r.Context(), skillID)
		if perr != nil {
			if isSkillNameTaken(perr) {
				respondSkillNameTaken(w)
				return
			}
			s.logger.Error("reimport: promotion attempt failed", "err", perr)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
			return
		}
		if promoted {
			respondJSON(w, http.StatusOK, map[string]any{
				"id":          skillID,
				"name":        name,
				"frontmatter": frontmatter,
				"promoted":    true,
				"draft":       true,
			})
			return
		}
	}
	if ref == "" {
		ref = existing.SourceRef
	}

	fetched, err := fetchExternalSkill(r.Context(), existing.SourceURL, ref, existing.SkillPath)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": fetchReason(err)})
		return
	}

	// Same static-conformance gate the original import cleared (ADR-0152 §2) —
	// a failure here touches nothing: the skill's current content is untouched
	// until the new fetch is known-good.
	name, res, _ := validateSkill(fetched.Name, fetched.Frontmatter, fetched.Body)
	if !res.OK() {
		respondJSON(w, http.StatusBadRequest, findingsResponse(res))
		return
	}

	wsUUID, err := uuid.Parse(wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "invalid workspace id"})
		return
	}
	ct, iv, err := skills.Encrypt(r.Context(), wsUUID, fetched.Body, s.keyStore)
	if err != nil {
		s.logger.Error("reimport: skill encrypt failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "encryption failed"})
		return
	}

	// Preserve the skill's own chosen runtime mode (ADR-0138) — a re-import
	// replaces content, not that unrelated setting.
	current, err := s.plugins.GetSkillWithBody(r.Context(), skillID)
	if err != nil {
		s.logger.Error("reimport: load current skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}

	evalsOutcome := resolveForeignEvals(fetched.EvalsJSON)

	if asDraft {
		// Foreign evals (ADR-0181 §Slice 4) only fill an empty suite — a
		// Partner's own evals always win.
		seq, err := s.plugins.ImportSkillDraft(r.Context(), skillID, name, fetched.Frontmatter, ct, iv, evalsOutcome.ValidJSON, caller)
		if err != nil {
			if isSkillNameTaken(err) {
				respondSkillNameTaken(w)
				return
			}
			s.logger.Error("reimport: write draft failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
			return
		}
		if err := s.plugins.RecordExternalImport(r.Context(), skillID, existing.SourceURL, ref, fetched.ResolvedCommit, existing.SkillPath, caller); err != nil {
			s.logger.Error("reimport: record provenance failed", "err", err)
		}
		respondJSON(w, http.StatusOK, map[string]any{
			"id":              skillID,
			"name":            name,
			"frontmatter":     fetched.Frontmatter,
			"import_status":   importStatus,
			"draft":           true,
			"draft_seq":       seq,
			"resolved_commit": fetched.ResolvedCommit,
			"warnings":        res.Warnings(),
			"eval_import":     evalImportResponse(evalsOutcome),
		})
		return
	}

	// Overwrite content, then re-quarantine — the freshly fetched content must
	// clear the shield again before it's usable, exactly like a first import
	// (ADR-0152 §3's "no clean shield → no install" applies just as absolutely
	// to a re-import).
	if err := s.plugins.UpdateSkillLive(r.Context(), skillID, name, fetched.Frontmatter, ct, iv, current.RuntimeMode, caller, "re-import "+shortSHA(fetched.ResolvedCommit)); err != nil {
		if isSkillNameTaken(err) {
			respondSkillNameTaken(w)
			return
		}
		s.logger.Error("reimport: update skill failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	if err := s.plugins.MarkSkillScanning(r.Context(), skillID); err != nil {
		s.logger.Error("reimport: mark scanning failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	if err := s.plugins.RecordExternalImport(r.Context(), skillID, existing.SourceURL, ref, fetched.ResolvedCommit, existing.SkillPath, caller); err != nil {
		s.logger.Error("reimport: record provenance failed", "err", err)
	}

	// Foreign eval-suite interop (ADR-0181 §Slice 4) — never clobber: only
	// applied if the skill currently has no evals of its own. A Partner's
	// authored/edited evals always win; this is the "keep mine" default
	// (an explicit adopt-upstream choice is a further UX layer this slice
	// does not build the diff-and-confirm surface for yet).
	if evalsOutcome.ValidJSON != nil {
		if err := s.plugins.SetSkillEvalsJSONIfEmpty(r.Context(), skillID, evalsOutcome.ValidJSON); err != nil {
			s.logger.Error("reimport: set evals failed", "err", err)
		}
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"id":              skillID,
		"name":            name,
		"frontmatter":     fetched.Frontmatter,
		"import_status":   "scanning",
		"resolved_commit": fetched.ResolvedCommit,
		"warnings":        res.Warnings(),
		"eval_import":     evalImportResponse(evalsOutcome),
	})
}

// requireSkillInWorkspace answers 404 unless the skill belongs to workspace
// wsID, which the caller has already been authorised against.
func (s *server) requireSkillInWorkspace(w http.ResponseWriter, r *http.Request, skillID, wsID string) bool {
	skillWS, err := s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), skillID)
	if err != nil || skillWS != wsID {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "skill not found"})
		return false
	}
	return true
}
