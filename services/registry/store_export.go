// Skill packaging stores → YNH bundle export (ADR-0085).
//
// A store bound to a skill (context_kind='skill') PACKAGES with that skill: its items
// ship in every YNH bundle that carries the skill, at
//
//	skills/<name>/references/<item-name>     one file per file item — FLAT
//	skills/<name>/references/links.md        one merged manifest of all link items
//
// Why flat (no store-name segment): a skill body authors ./references/<item> paths;
// those paths must survive a store rename. Provenance — which store an item came from —
// is the binding record's job, not the bundle tree's. The links.md manifest keeps
// provenance visible as PROSE: it is sectioned by source store inside the file.
//
// Why skill-level (not agent-level): agents are single-file orchestrators that INCLUDE
// skills; only skills carry references/ (the agentskills.io shape). ADR-0085 supersedes
// the agent-level bundle placement of ADR-0082 — the store→agent binding survives as the
// RUNTIME grain (material live to the agent at runtime), but no longer materialises in the
// bundle download.
//
// Items stream through the same adapters the read path uses (native decrypts inline;
// github-repo/s3 fetch from the backing system). The total grounding material added to a
// bundle is capped; a fetch failure, an item-name collision across two packaging stores,
// or an over-cap store FAILS the whole export — a YNH bundle must never silently ship a
// partial harness.
//
// This file is the bundle CONTENT assembly for skill packaging; it is deliberately a
// separate seam from the rest of githttp.go so the merge with the parallel skill-
// validation export work stays trivial.
package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// skillLinkSection is one source store's link items, for the merged links.md manifest.
type skillLinkSection struct {
	store string
	links []storeItemRow
}

// maxSkillGroundingBytes caps the TOTAL packaging material added to one bundle across all
// of a skill's bound stores. The per-item native cap stays 25MB (ADR-0079); this is the
// bundle-level ceiling so a large external store cannot bloat a download unboundedly. A
// store that would exceed it fails the export (never ships partial).
const maxSkillGroundingBytes int64 = 64 << 20

// appendSkillPackaging materialises every distinct skill's bound packaging stores into
// bundle files under skills/<name>/references/. Returns the extra files (possibly empty).
// An empty store set, or a server with no store layer (the assembleBundle unit tests),
// yields no files and no error. skills carries the de-duplicated skill set already
// resolved by the caller (the same set whose SKILL.md travels).
func (s *server) appendSkillPackaging(ctx context.Context, collectiveID string, workspaceID uuid.UUID, skills []skillRow) ([]bundleFile, error) {
	if s.stores == nil || collectiveID == "" {
		return nil, nil
	}
	var out []bundleFile
	var total int64
	for _, sk := range skills {
		stores, err := s.stores.SkillPackagingStores(ctx, collectiveID, sk.ID)
		if err != nil {
			return nil, fmt.Errorf("skill %s: load packaging stores: %w", sk.Name, err)
		}
		files, n, err := s.safeSkillReferenceFiles(ctx, collectiveID, workspaceID, sk.Name, stores, total)
		if err != nil {
			return nil, err
		}
		total += n
		out = append(out, files...)
	}
	return out, nil
}

// safeSkillReferenceFiles wraps skillReferenceFiles so a backend that PANICS mid-fetch
// (e.g. a corrupt credential handed to AES-GCM) fails the export cleanly with an
// actionable error rather than crashing the registry. The fail-loud contract is "a
// packaging fetch failure fails the whole export" — a panic must honour it too.
func (s *server) safeSkillReferenceFiles(ctx context.Context, collectiveID string, workspaceID uuid.UUID, skillName string, stores []storeRow, running int64) (files []bundleFile, n int64, err error) {
	defer func() {
		if r := recover(); r != nil {
			files, n = nil, 0
			err = fmt.Errorf("skill %q: packaging fetch failed: %v", skillName, r)
		}
	}()
	return s.skillReferenceFiles(ctx, collectiveID, workspaceID, skillName, stores, running)
}

// skillReferenceFiles materialises a skill's packaging stores into FLAT bundle files
// under skills/<name>/references/. running is the bytes already accounted for across the
// bundle's packaging (for the cap check). All file items across all the skill's stores
// share one references/ namespace: a name collision between two stores' items FAILS the
// export loudly, naming both stores and the item (the store name must never disambiguate
// a path). All link items merge into one links.md, sectioned by source store.
func (s *server) skillReferenceFiles(ctx context.Context, collectiveID string, workspaceID uuid.UUID, skillName string, stores []storeRow, running int64) ([]bundleFile, int64, error) {
	base := fmt.Sprintf("skills/%s/references", sanitizeSegment(skillName))
	var files []bundleFile
	var added int64
	// name -> the store that first claimed it, so a collision names both stores.
	claimed := map[string]string{}
	// per-store link items, in store order, for the merged manifest.
	var linkSections []skillLinkSection

	for _, st := range stores {
		items, err := s.groundingItems(ctx, collectiveID, st)
		if err != nil {
			return nil, 0, fmt.Errorf("skill %q store %q: list items: %w", skillName, st.Name, err)
		}
		var links []storeItemRow
		for _, it := range items {
			if it.Kind == "link" {
				links = append(links, it)
				continue
			}
			name := sanitizeSegment(groundingItemName(it))
			if prev, ok := claimed[name]; ok {
				return nil, 0, fmt.Errorf("skill %q: reference name %q collides between stores %q and %q — rename an item so each reference is unique",
					skillName, name, prev, st.Name)
			}
			data, err := s.groundingFileBytes(ctx, collectiveID, workspaceID, st, it)
			if err != nil {
				return nil, 0, fmt.Errorf("skill %q store %q item %q: fetch: %w", skillName, st.Name, it.Title, err)
			}
			if running+added+int64(len(data)) > maxSkillGroundingBytes {
				return nil, 0, fmt.Errorf("skill %q store %q item %q: packaging exceeds the %d MiB bundle cap — trim the bound stores",
					skillName, st.Name, it.Title, maxSkillGroundingBytes>>20)
			}
			claimed[name] = st.Name
			added += int64(len(data))
			files = append(files, bundleFile{base + "/" + name, data})
		}
		if len(links) > 0 {
			linkSections = append(linkSections, skillLinkSection{store: st.Name, links: links})
		}
	}

	// One merged links.md per skill references dir, sectioned by source store. A
	// links.md name collision with a real file item fails the export too (same rule).
	if len(linkSections) > 0 {
		if prev, ok := claimed["links.md"]; ok {
			return nil, 0, fmt.Errorf("skill %q: reference name %q collides between store %q and the generated links manifest — rename the item",
				skillName, "links.md", prev)
		}
		md := renderSkillLinksManifest(skillName, linkSections)
		files = append(files, bundleFile{base + "/links.md", md})
		added += int64(len(md))
	}
	return files, added, nil
}

// groundingItems lists a store's items for export. native/link rows come from the DB;
// github-repo and s3 list live from the backing system (the read path's behaviour).
func (s *server) groundingItems(ctx context.Context, collectiveID string, st storeRow) ([]storeItemRow, error) {
	switch st.Backend {
	case "github-repo":
		token, repo, err := s.stores.GithubRepoCreds(ctx, collectiveID, st.ID, st.WorkspaceID, s.storeCrypto())
		if err != nil {
			return nil, err
		}
		backend := githubRepoBackend{client: newGithubHTTPContents(s.githubAPIBase, token, nil)}
		bitems, err := backend.List(ctx, StoreRef{StoreID: st.ID, WorkspaceID: st.WorkspaceID, Repo: repo})
		if err != nil {
			return nil, err
		}
		return backendItemsToRows(st.ID, bitems), nil
	case "s3":
		creds, err := s.stores.S3Creds(ctx, collectiveID, st.ID, st.WorkspaceID, s.storeCrypto())
		if err != nil {
			return nil, err
		}
		backend := newS3Backend(creds, nil)
		bitems, err := backend.List(ctx, StoreRef{StoreID: st.ID, WorkspaceID: st.WorkspaceID})
		if err != nil {
			return nil, err
		}
		return backendItemsToRows(st.ID, bitems), nil
	default:
		return s.stores.ListItems(ctx, collectiveID, st.ID, storeItemsInternalLimit, 0)
	}
}

// groundingFileBytes streams one file item's bytes for export, decrypting (native) or
// fetching from the backing system (github-repo/s3).
func (s *server) groundingFileBytes(ctx context.Context, collectiveID string, workspaceID uuid.UUID, st storeRow, it storeItemRow) ([]byte, error) {
	switch st.Backend {
	case "github-repo":
		token, repo, err := s.stores.GithubRepoCreds(ctx, collectiveID, st.ID, st.WorkspaceID, s.storeCrypto())
		if err != nil {
			return nil, err
		}
		backend := githubRepoBackend{client: newGithubHTTPContents(s.githubAPIBase, token, nil)}
		rc, _, err := backend.Get(ctx, StoreRef{StoreID: st.ID, WorkspaceID: st.WorkspaceID, Repo: repo}, it.BackendKey)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rc.Close() }()
		return io.ReadAll(io.LimitReader(rc, maxItemBytes+1))
	case "s3":
		creds, err := s.stores.S3Creds(ctx, collectiveID, st.ID, st.WorkspaceID, s.storeCrypto())
		if err != nil {
			return nil, err
		}
		backend := newS3Backend(creds, nil)
		rc, _, err := backend.Get(ctx, StoreRef{StoreID: st.ID, WorkspaceID: st.WorkspaceID}, it.BackendKey)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rc.Close() }()
		return io.ReadAll(io.LimitReader(rc, maxItemBytes+1))
	default:
		plain, _, err := s.stores.NativeContent(ctx, collectiveID, it.ID, st.WorkspaceID, s.storeCrypto())
		return plain, err
	}
}

// backendItemsToRows projects a backend's live item list to the storeItemRow shape the
// export reads (Kind=file; Title/BackendKey/Size from the backend).
func backendItemsToRows(storeID string, items []BackendItem) []storeItemRow {
	out := make([]storeItemRow, 0, len(items))
	for _, it := range items {
		out = append(out, storeItemRow{
			StoreID: storeID, Kind: "file", Title: it.Title, BackendKey: it.Key, SizeBytes: it.SizeBytes,
		})
	}
	return out
}

// groundingItemName picks the on-disk filename for an item in references/. The backend
// key (the real filename / repo path / object key) wins; the title is the fallback.
func groundingItemName(it storeItemRow) string {
	if it.BackendKey != "" {
		// github-repo / s3 keys may carry path segments — keep just the leaf.
		if i := strings.LastIndexByte(it.BackendKey, '/'); i >= 0 {
			return it.BackendKey[i+1:]
		}
		return it.BackendKey
	}
	if it.Title != "" {
		return it.Title
	}
	return "item"
}

// renderSkillLinksManifest renders all of a skill's stores' link items into one merged
// references/links.md, sectioned by source store. Links carry no bytes (ADR-0079), so a
// file in the tree would be a lie; a markdown list keeps the reference visible without
// inventing a fetch. Provenance (which store) is prose here, never a path segment.
func renderSkillLinksManifest(skillName string, sections []skillLinkSection) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — reference links\n\n", skillName)
	b.WriteString("Reference links packaged with this skill (no bytes travel; follow the URL).\n")
	// Deterministic section order by store name regardless of binding order.
	ordered := append([]skillLinkSection{}, sections...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].store < ordered[j].store })
	for _, sec := range ordered {
		fmt.Fprintf(&b, "\n## %s\n\n", sec.store)
		for _, l := range sec.links {
			title := l.Title
			if title == "" {
				title = l.URL
			}
			fmt.Fprintf(&b, "- [%s](%s)\n", title, l.URL)
		}
	}
	return []byte(b.String())
}

// sanitizeSegment keeps a skill/item name safe as a single path segment in the bundle
// tree: a path separator or traversal in a curated name must not escape the skill's
// references/ directory. Empty collapses to a placeholder so a row never yields "".
func sanitizeSegment(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "/", "-")
	name = strings.ReplaceAll(name, "\\", "-")
	for strings.Contains(name, "..") {
		name = strings.ReplaceAll(name, "..", ".")
	}
	name = strings.Trim(name, ". ")
	if name == "" {
		return "store"
	}
	return name
}
