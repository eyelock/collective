// Name pickers (ADR-0073 global rule: NO UUIDs in the UI). Every create form
// that needs a person / agent / project / forum offers a <select> whose options
// show the NAME — the option *value* carries the id the backend needs, but the
// user only ever sees and picks a name. These loaders assemble those option
// lists from the same name sources the resolver uses (/v1/members, /v1/agents +
// the caller's workspace agents, /v1/projects, /v1/forums).
//
// Every loader is best-effort: a dead source yields an empty list (the form
// renders an empty select with its "—" placeholder), never an error.
package main

import (
	"context"
	"net/url"
	"sort"
)

// NameOption is one <option>: Label is the NAME shown to the user, Value is the
// id/slug sent on submit. The template renders <option value="{{.Value}}">{{.Label}}</option>.
type NameOption struct {
	Label string
	Value string
}

// peopleOptions lists collective members as name options (value = partner_id).
// Sorted by label so the dropdown is stable.
func (s *server) peopleOptions(ctx context.Context, sess *session) []NameOption {
	var out []NameOption
	if members, err := s.allMembers(ctx, sess); err == nil {
		for _, m := range members {
			id := str(m["partner_id"])
			if id == "" {
				continue
			}
			label := firstNonEmpty(str(m["username"]), str(m["display_name"]), "a member")
			out = append(out, NameOption{Label: label, Value: id})
		}
	}
	sortOptions(out)
	return out
}

// memberUsernameOptions lists collective members for the project member-add
// picker. The registry's project-members endpoint keys on USERNAME (not
// partner_id), so the option value IS the username (label is the same handle) —
// a name picker, consistent with the agent-add select, no free-typed handle.
func (s *server) memberUsernameOptions(ctx context.Context, sess *session) []NameOption {
	var out []NameOption
	if members, err := s.allMembers(ctx, sess); err == nil {
		for _, m := range members {
			u := str(m["username"])
			if u == "" {
				continue
			}
			out = append(out, NameOption{Label: u, Value: u})
		}
	}
	sortOptions(out)
	return out
}

// aclSubjectChoices builds the <select> options for the agent-builder ACL step
// and a canonical-subject → display-label map for read-back rendering. Option
// VALUES are the canonical subjects the registry validates ("open",
// "collective", or "partner:<uuid>"); LABELS are the username (or open/
// collective) — so the Partner picks a name and the wizard submits the
// resolved subject directly, never a free-typed "partner:<username>" token
// (the silent-no-op trap) and never a UUID shown in the UI. Mirrors the
// detail-page ACL editor's member dropdown.
func (s *server) aclSubjectChoices(ctx context.Context, sess *session) ([]NameOption, map[string]string) {
	opts := []NameOption{
		{Label: "open · anyone authenticated", Value: "open"},
		{Label: "collective · every member", Value: "collective"},
	}
	display := map[string]string{
		"open":       "open · anyone authenticated",
		"collective": "collective · every member",
	}
	if members, err := s.allMembers(ctx, sess); err == nil {
		var people []NameOption
		for _, m := range members {
			id := str(m["partner_id"])
			u := str(m["username"])
			if id == "" || u == "" {
				continue
			}
			subj := "partner:" + id
			people = append(people, NameOption{Label: u, Value: subj})
			display[subj] = u
		}
		sortOptions(people)
		opts = append(opts, people...)
	}
	return opts, display
}

// agentOptions lists agents the caller can address as name options (value =
// agent_id). It merges the collective-wide published listing (/v1/agents
// "results") with the caller's own workspace agents (so private agents are
// pickable too), deduped by id. Labels are the agent name and its owner, since
// names repeat across owners. Templates and hidden copies are left out, as in
// the Directory.
func (s *server) agentOptions(ctx context.Context, sess *session) []NameOption {
	seen := map[string]bool{}
	var out []NameOption

	add := func(id, name, owner string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		label := firstNonEmpty(name, "an agent")
		if owner != "" {
			label += " · " + owner
		}
		out = append(out, NameOption{Label: label, Value: id})
	}

	if rows, err := s.registryListAll(ctx, sess, "/v1/agents"); err == nil {
		for _, a := range rows {
			id := str(a["agent_id"])
			if isTemplate, _ := a["is_template"].(bool); isTemplate || str(a["hidden_at"]) != "" {
				seen[id] = true
				continue
			}
			owner := str(a["owner_username"])
			if str(a["owner_scope"]) == "collective" {
				owner = "collective"
			}
			add(id, str(a["name"]), owner)
		}
	}
	if sess != nil && sess.Username != "" {
		if resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/agents"); err == nil {
			for _, a := range listFromMap(resp, "agents") {
				add(str(a["agent_id"]), str(a["name"]), sess.Username)
			}
		}
	}
	sortOptions(out)
	return out
}

// myAgentOptions lists only the caller's own workspace agents (value = agent_id).
// Used by the Task assignee picker so it can offer "people + my agents" — you
// assign work to your own agents, not arbitrary published ones.
func (s *server) myAgentOptions(ctx context.Context, sess *session) []NameOption {
	var out []NameOption
	if sess == nil || sess.Username == "" {
		return out
	}
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/agents"); err == nil {
		for _, a := range listFromMap(resp, "agents") {
			id := str(a["agent_id"])
			if id == "" {
				continue
			}
			out = append(out, NameOption{Label: firstNonEmpty(str(a["name"]), "an agent"), Value: id})
		}
	}
	sortOptions(out)
	return out
}

// projectOptions lists the collective's projects as name options. The value is
// the project SLUG (clean URLs, no UUIDs) — the task-create form passes the slug
// and the handler resolves it to the project_id the gateway needs.
func (s *server) projectOptions(ctx context.Context, sess *session) []NameOption {
	var out []NameOption
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/projects"); err == nil {
		for _, p := range listFromMap(resp, "projects") {
			slug := str(p["slug"])
			if slug == "" {
				continue
			}
			out = append(out, NameOption{Label: firstNonEmpty(str(p["display_name"]), slug), Value: slug})
		}
	}
	sortOptions(out)
	return out
}

// forumOptions lists the collective's forums as name options (value = forum_id).
func (s *server) forumOptions(ctx context.Context, sess *session) []NameOption {
	var out []NameOption
	if resp, err := s.gatewayGetJSON(ctx, sess, "/v1/forums"); err == nil {
		for _, f := range listFromMap(resp, "forums") {
			id := str(f["forum_id"])
			if id == "" {
				continue
			}
			out = append(out, NameOption{Label: firstNonEmpty(str(f["name"]), str(f["slug"]), "a forum"), Value: id})
		}
	}
	sortOptions(out)
	return out
}

// projectIDForSlug resolves a project SLUG to its project_id via the registry
// overview read. The task-create form picks a project by slug (no UUIDs in the
// UI); the gateway's /v1/tickets wants the project_id. Best-effort: a failed
// lookup returns "" and the task is created standalone (project optional).
func (s *server) projectIDForSlug(ctx context.Context, sess *session, slug string) string {
	if slug == "" {
		return ""
	}
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/projects/"+url.PathEscape(slug)); err == nil {
		if proj, ok := resp["project"].(map[string]any); ok {
			return str(proj["project_id"])
		}
	}
	return ""
}

// agentIDForHandle resolves a person's handle to one of THEIR published agents'
// id, for pre-selecting the agent picker when you open "Start something" from a
// person's context (questions/reviews/consultancy are addressed to an agent, not
// a person). Returns the first published agent the handle owns, else "".
func (s *server) agentIDForHandle(ctx context.Context, sess *session, handle string) string {
	if handle == "" {
		return ""
	}
	if rows, err := s.registryListAll(ctx, sess, "/v1/agents"); err == nil {
		for _, a := range rows {
			if str(a["owner_username"]) == handle {
				if id := str(a["agent_id"]); id != "" {
					return id
				}
			}
		}
	}
	return ""
}

// partnerIDForHandle resolves a handle → partner_id, for pre-selecting the
// people picker (Task assignee, Consultancy client). Best-effort.
func (s *server) partnerIDForHandle(ctx context.Context, sess *session, handle string) string {
	id, _ := s.partnerForHandle(ctx, sess, handle)
	return id
}

// partnerForHandle resolves a handle → (partner_id, display_name). Booking's
// "Book time with X" heading was rendering the raw username (e.g. "ds_yuki",
// a seed-data artifact) instead of the human display name ("Yuki
// (Structures)") — found in the S6 walkthrough. displayName falls back to
// handle when the lookup fails or the member has no display_name set.
func (s *server) partnerForHandle(ctx context.Context, sess *session, handle string) (id, displayName string) {
	if handle == "" {
		return "", ""
	}
	if members, err := s.allMembers(ctx, sess); err == nil {
		for _, m := range members {
			if str(m["username"]) == handle {
				return str(m["partner_id"]), firstNonEmpty(str(m["display_name"]), handle)
			}
		}
	}
	return "", ""
}

// sortOptions sorts options by label (case-sensitive is fine for handles) so
// dropdowns are stable across renders.
func sortOptions(opts []NameOption) {
	sort.SliceStable(opts, func(i, j int) bool { return opts[i].Label < opts[j].Label })
}
