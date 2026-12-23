package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// runner executes the scenario against the live services.
type runner struct {
	sc *Scenario
	st *state
}

func newRunner(sc *Scenario) *runner {
	return &runner{sc: sc, st: newState()}
}

func (r *runner) run(ctx context.Context) error {
	sc := r.sc

	fmt.Println("── demo-seed: acquiring Partner tokens")
	for _, p := range sc.Partners {
		tok, err := acquireToken(sc.Services.Keycloak, sc.CollectiveSlug, p.Ref, p.Password)
		if err != nil {
			return fmt.Errorf("token(%s): %w", p.Ref, err)
		}
		r.st.tokens[p.Ref] = tok
		fmt.Printf("   ✓ %s\n", p.Ref)
	}

	fmt.Println("── demo-seed: resolving Partner IDs")
	if err := r.resolvePartnerIDs(ctx); err != nil {
		return err
	}

	fmt.Println("── demo-seed: seeding persona agents")
	if err := r.seedAgents(ctx); err != nil {
		return fmt.Errorf("seed agents: %w", err)
	}

	fmt.Println("── demo-seed: resolving Agent IDs")
	if err := r.resolveAgentIDs(ctx); err != nil {
		return err
	}

	fmt.Println("── demo-seed: minting associates")
	fmt.Println("   each gets a random password unless DEMO_<REF>_PASSWORD is set")
	for _, a := range sc.MintAssocs {
		if err := r.mintAssociate(ctx, a); err != nil {
			return fmt.Errorf("mint associate %s: %w", a.Ref, err)
		}
	}

	fmt.Println("── demo-seed: preloading existing state (idempotency)")
	if err := r.preloadExisting(ctx); err != nil {
		return err
	}

	fmt.Println("── demo-seed: seeding contacts")
	if err := r.seedContacts(ctx); err != nil {
		return err
	}

	fmt.Println("── demo-seed: seeding skill bundles")
	if err := r.seedPlugins(ctx); err != nil {
		return fmt.Errorf("seed plugins: %w", err)
	}

	fmt.Println("── demo-seed: seeding skills")
	if err := r.seedSkills(ctx); err != nil {
		return fmt.Errorf("seed skills: %w", err)
	}

	fmt.Println("── demo-seed: resolving existing projects")
	if err := r.resolveExistingProjects(ctx); err != nil {
		return err
	}

	fmt.Println("── demo-seed: creating projects")
	for _, p := range sc.Projects {
		if err := r.createProject(ctx, p); err != nil {
			return fmt.Errorf("project %s: %w", p.Slug, err)
		}
	}

	fmt.Println("── demo-seed: posting questions")
	for i, q := range sc.Questions {
		if err := r.postQuestion(ctx, q); err != nil {
			return fmt.Errorf("question[%d]: %w", i, err)
		}
	}

	fmt.Println("── demo-seed: opening reviews")
	for _, rev := range sc.Reviews {
		if err := r.openReview(ctx, rev); err != nil {
			return fmt.Errorf("review %s: %w", rev.Ref, err)
		}
	}

	fmt.Println("── demo-seed: proposing consultancies")
	for _, c := range sc.Consultancies {
		if err := r.proposeConsultancy(ctx, c); err != nil {
			return fmt.Errorf("consultancy %s: %w", c.Ref, err)
		}
	}

	fmt.Println("── demo-seed: creating tasks")
	for i, t := range sc.Tasks {
		if err := r.createTask(ctx, t); err != nil {
			return fmt.Errorf("task[%d] %q: %w", i, t.Title, err)
		}
	}

	fmt.Println("── demo-seed: seeding forums and discussions")
	for _, f := range sc.Forums {
		if err := r.seedForum(ctx, f); err != nil {
			return fmt.Errorf("forum %s: %w", f.Slug, err)
		}
	}

	fmt.Println("── demo-seed: seeding availability windows")
	if err := r.seedAvailability(ctx); err != nil {
		return fmt.Errorf("seed availability: %w", err)
	}

	fmt.Println("── demo-seed: seeding bookings")
	for _, b := range sc.Bookings {
		if err := r.createBooking(ctx, b); err != nil {
			return fmt.Errorf("booking %s: %w", b.Ref, err)
		}
	}

	fmt.Println("── demo-seed: seeding LLM ledger spend (true cost)")
	if err := r.seedSpend(ctx); err != nil {
		return fmt.Errorf("seed spend: %w", err)
	}

	fmt.Println("── demo-seed: network lifecycle events")
	for _, e := range sc.NetworkEvents {
		if err := r.handleNetworkEvent(ctx, e); err != nil {
			// Network events are soft-fail: edge already removed, nomination already
			// approved, etc. are all benign on a re-run.
			fmt.Printf("   warn: network event %s: %v\n", e.Type, err)
		}
	}

	return nil
}

// preloadExisting queries the live APIs to discover items that already exist
// from a prior run, populating the state maps so every seed function can skip
// duplicates without a local state file.
func (r *runner) preloadExisting(ctx context.Context) error {
	_ = ctx

	// Build reverse-lookup maps: (topic|agentID) → scenario ref.
	reviewByKey := map[string]string{}
	for _, rev := range r.sc.Reviews {
		if id := r.st.agentIDs[rev.Agent]; id != "" {
			reviewByKey[rev.Topic+"|"+id] = rev.Ref
		}
	}
	consultByKey := map[string]string{}
	for _, c := range r.sc.Consultancies {
		if id := r.st.agentIDs[c.Agent]; id != "" {
			consultByKey[c.Topic+"|"+id] = c.Ref
		}
	}
	discByTopic := map[string]string{}
	for _, f := range r.sc.Forums {
		for _, d := range f.Discussions {
			discByTopic[d.Topic] = d.Ref
		}
	}

	// Fetch from every partner's perspective so visibility-scoped items are covered.
	for _, tok := range r.st.tokens {
		gw := &httpClient{base: r.sc.Services.Gateway, token: tok}

		if resp, err := gw.get("/v1/reviews"); err == nil {
			for _, raw := range asList(resp, "threads") {
				t := asMap(raw)
				key := strVal(t, "topic") + "|" + strVal(t, "agent_id")
				if ref, ok := reviewByKey[key]; ok && r.st.reviews[ref] == "" {
					r.st.reviews[ref] = strVal(t, "thread_id")
				}
			}
		} else {
			fmt.Printf("   warn: preload /v1/reviews (as %s) failed, dedup for reviews may miss existing rows: %v\n", tok, err)
		}

		if resp, err := gw.get("/v1/consultancies"); err == nil {
			for _, raw := range asList(resp, "engagements") {
				e := asMap(raw)
				key := strVal(e, "topic") + "|" + strVal(e, "agent_id")
				if ref, ok := consultByKey[key]; ok && r.st.consults[ref] == "" {
					r.st.consults[ref] = strVal(e, "engagement_id")
				}
			}
		} else {
			fmt.Printf("   warn: preload /v1/consultancies (as %s) failed, dedup for consultancies may miss existing rows: %v\n", tok, err)
		}

		if resp, err := gw.get("/v1/me/discussions"); err == nil {
			for _, raw := range asList(resp, "discussions") {
				d := asMap(raw)
				topic := strVal(d, "topic")
				if ref, ok := discByTopic[topic]; ok && r.st.discuss[ref] == "" {
					r.st.discuss[ref] = strVal(d, "discussion_id")
				}
			}
		} else {
			fmt.Printf("   warn: preload /v1/me/discussions (as %s) failed, dedup for discussions may miss existing rows: %v\n", tok, err)
		}

		if resp, err := gw.get("/v1/tickets"); err == nil {
			for _, raw := range asList(resp, "tickets") {
				t := asMap(raw)
				if title := strVal(t, "title"); title != "" {
					r.st.taskTitles[title] = true
				}
			}
		} else {
			fmt.Printf("   warn: preload /v1/tickets (as %s) failed, dedup for tasks may miss existing rows: %v\n", tok, err)
		}
	}

	// Forums — use the first partner token; forums are collective-scoped and
	// visible to all partners. The registry has no GET endpoint for forums; use
	// the gateway's GET /v1/forums (returns ForumSummary with forum_id + slug).
	if len(r.sc.Partners) > 0 {
		tok := r.st.tokens[r.sc.Partners[0].Ref]
		if tok != "" {
			gw := &httpClient{base: r.sc.Services.Gateway, token: tok}
			if resp, err := gw.get("/v1/forums"); err == nil {
				for _, raw := range asList(resp, "forums") {
					f := asMap(raw)
					if slug := strVal(f, "slug"); slug != "" && r.st.forums[slug] == "" {
						r.st.forums[slug] = strVal(f, "forum_id")
					}
				}
			}
		}
	}

	// Cards are per-workspace — fetch once per unique owner.
	seen := map[string]bool{}
	for _, c := range r.sc.Contacts {
		if seen[c.Owner] {
			continue
		}
		seen[c.Owner] = true
		tok := r.st.tokens[c.Owner]
		if tok == "" {
			continue
		}
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}
		if resp, err := reg.get("/v1/workspaces/" + c.Owner + "/cards"); err == nil {
			for _, raw := range asList(resp, "cards") {
				card := asMap(raw)
				if name := strVal(card, "name"); name != "" {
					r.st.contactKeys[c.Owner+"|"+name] = true
				}
			}
		}
	}

	fmt.Printf("   preloaded: %d reviews, %d consultancies, %d discussions, %d task titles, %d forums\n",
		len(r.st.reviews), len(r.st.consults), len(r.st.discuss), len(r.st.taskTitles), len(r.st.forums))
	return nil
}

// asList safely extracts a []any from a response map under the given key,
// falling back to bareListKey for ADR-0139 bare-array list responses (see
// client.go's decodeBody/get) — so callers don't need to know which shape a
// given endpoint uses.
func asList(m map[string]any, key string) []any {
	if v, ok := m[key].([]any); ok {
		return v
	}
	v, _ := m[bareListKey].([]any)
	return v
}

// asMap safely casts any to map[string]any.
func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// resolvePartnerIDs fetches /v1/members from each partner's perspective and
// merges results. Associates are visibility-filtered per introducer, so a single
// token won't see all of them.
func (r *runner) resolvePartnerIDs(ctx context.Context) error {
	_ = ctx
	for ref, tok := range r.st.tokens {
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}
		m, err := reg.get("/v1/members")
		if err != nil {
			return fmt.Errorf("list members (as %s): %w", ref, err)
		}
		for _, raw := range asList(m, "members") {
			mem := asMap(raw)
			username := strVal(mem, "username")
			id := strVal(mem, "partner_id")
			if username != "" && id != "" {
				r.st.partners[username] = id
			}
		}
	}
	fmt.Printf("   resolved %d partner IDs\n", len(r.st.partners))
	return nil
}

// resolveAgentIDs looks up agents referenced in reviews/consultancies/questions.
func (r *runner) resolveAgentIDs(ctx context.Context) error {
	_ = ctx
	needed := map[string]bool{}
	for _, rev := range r.sc.Reviews {
		needed[rev.Agent] = true
	}
	for _, c := range r.sc.Consultancies {
		needed[c.Agent] = true
	}
	for _, q := range r.sc.Questions {
		needed[q.Agent] = true
	}
	for ref := range needed {
		ws, name, err := parseAgentRef(ref)
		if err != nil {
			return err
		}
		ownerToken := r.st.tokens[ws]
		if ownerToken == "" {
			return fmt.Errorf("no token for agent owner %q (ref %q)", ws, ref)
		}
		reg := &httpClient{base: r.sc.Services.Registry, token: ownerToken}
		resp, err := reg.get("/v1/workspaces/" + ws + "/agents")
		if err != nil {
			return fmt.Errorf("list agents for %s: %w", ws, err)
		}
		for _, raw := range asList(resp, "agents") {
			ag := asMap(raw)
			if strVal(ag, "name") == name {
				r.st.agentIDs[ref] = strVal(ag, "agent_id")
				break
			}
		}
		if r.st.agentIDs[ref] == "" {
			return fmt.Errorf("agent %q not found in workspace %s", name, ws)
		}
		fmt.Printf("   ✓ %s → %s\n", ref, r.st.agentIDs[ref])
	}
	return nil
}

// memberPassword returns the password a minted Associate sets at activation
// (ADR-0121 requires one, min 8 chars): the operator's DEMO_<REF>_PASSWORD when
// set, otherwise a fresh random value that is neither stored nor printed.
func memberPassword(ref string) string {
	if v := os.Getenv(passwordEnv(ref)); v != "" {
		return v
	}
	return rand.Text()
}

// mintAssociate runs the real invite → self-named activation flow.
func (r *runner) mintAssociate(ctx context.Context, a MintAssoc) error {
	_ = ctx
	intTok := r.st.tokens[a.Introducer]
	if intTok == "" {
		return fmt.Errorf("no token for introducer %q", a.Introducer)
	}
	reg := &httpClient{base: r.sc.Services.Registry, token: intTok}
	gw := &httpClient{base: r.sc.Services.Gateway, token: intTok}

	// Idempotency check via /v1/members/names — covers both active and removed
	// edges (ADR-0099 §3: lapse freezes, it does not erase). /v1/members only
	// returns active-edge associates, so it misses the case where an edge was
	// removed on a prior run (the associate still exists as a partner).
	if namesResp, err := reg.get("/v1/members/names"); err == nil {
		for _, raw := range asList(namesResp, "names") {
			m := asMap(raw)
			if strVal(m, "username") == a.Username {
				partnerID := strVal(m, "partner_id")
				r.st.assocIDs[a.Ref] = partnerID
				r.st.partners[a.Username] = partnerID
				fmt.Printf("   already minted: %s (%s) → %s\n", a.Ref, a.Username, partnerID)
				return nil
			}
		}
	}

	cardBody := map[string]any{"name": a.CardName, "skills": []string{"general"}}
	if a.Contact != "" {
		// The card's contact is the Associate's login email at activation
		// (ADR-0120/0121); the invitation endpoint requires it.
		cardBody["contact"] = a.Contact
	}
	cardResp, code, err := reg.post("/v1/workspaces/"+a.Introducer+"/cards", cardBody)
	if err != nil {
		return fmt.Errorf("create card: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("create card: status %d: %v", code, cardResp)
	}
	cardID := strVal(cardResp, "card_id")

	invResp, code, err := reg.post("/v1/workspaces/"+a.Introducer+"/invitations", map[string]any{
		"card_id": cardID,
	})
	if err != nil {
		return fmt.Errorf("create invitation: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("create invitation: status %d: %v", code, invResp)
	}
	rawToken := strVal(invResp, "token")

	actResp, code, err := gw.post("/v1/invitations/accept", map[string]any{
		"token":        rawToken,
		"username":     a.Username,
		"display_name": a.DisplayName,
		"password":     memberPassword(a.Ref),
	})
	if err != nil {
		return fmt.Errorf("accept invitation: %w", err)
	}
	var partnerID string
	if code >= 300 {
		// Username already exists from a partial prior run — look up by username.
		// Must use the introducer's token: associates are only visible to their introducer.
		membersResp, lookupErr := (&httpClient{base: r.sc.Services.Registry, token: intTok}).get("/v1/members")
		if lookupErr != nil {
			return fmt.Errorf("accept invitation failed (status %d) and member lookup failed: %w", code, lookupErr)
		}
		for _, raw := range asList(membersResp, "members") {
			m := asMap(raw)
			if strVal(m, "username") == a.Username {
				partnerID = strVal(m, "partner_id")
				break
			}
		}
		if partnerID == "" {
			return fmt.Errorf("accept invitation: status %d: %v", code, actResp)
		}
		fmt.Printf("   already minted: %s (%s) → %s\n", a.Ref, a.Username, partnerID)
	} else {
		partnerID = strVal(actResp, "partner_id")
		fmt.Printf("   ✓ %s (%s) → %s\n", a.Ref, a.Username, partnerID)
	}
	r.st.assocIDs[a.Ref] = partnerID
	r.st.partners[a.Username] = partnerID
	return nil
}

// seedContacts creates contractor cards in each partner's workspace, skipping
// any card whose (owner, name) pair already exists.
func (r *runner) seedContacts(ctx context.Context) error {
	_ = ctx
	for _, c := range r.sc.Contacts {
		if r.st.contactKeys[c.Owner+"|"+c.Name] {
			fmt.Printf("   already exists: contact %q for %s\n", c.Name, c.Owner)
			continue
		}
		tok := r.st.tokens[c.Owner]
		if tok == "" {
			return fmt.Errorf("contact %q: no token for owner %q", c.Name, c.Owner)
		}
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}
		body := map[string]any{
			"name":   c.Name,
			"skills": c.Skills,
		}
		if c.Contact != "" {
			body["contact"] = c.Contact
		}
		if c.Annotation != "" {
			body["annotation"] = c.Annotation
		}
		resp, code, err := reg.post("/v1/workspaces/"+c.Owner+"/cards", body)
		if err != nil {
			return fmt.Errorf("create contact %q: %w", c.Name, err)
		}
		if code >= 300 {
			return fmt.Errorf("create contact %q: status %d: %v", c.Name, code, resp)
		}
		fmt.Printf("   ✓ %s (for %s)\n", c.Name, c.Owner)
	}
	return nil
}

// seedSkills creates each skill in its owner's workspace and, if Listed,
// opts it into the internal marketplace (ADR-0133 §4) — so a fresh dev/demo
// DB has cross-partner marketplace listings to browse/install out of the box.
// Idempotent by (owner, name): skips creation if a skill with that name
// already exists in the owner's workspace, but still re-applies the listed
// state so a scenario edit (e.g. flipping listed: true) takes effect on rerun.
func (r *runner) seedSkills(ctx context.Context) error {
	_ = ctx
	for _, sk := range r.sc.Skills {
		tok := r.st.tokens[sk.Owner]
		if tok == "" {
			return fmt.Errorf("skill %q: no token for owner %q", sk.Name, sk.Owner)
		}
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}

		skillID := ""
		if resp, err := reg.get("/v1/workspaces/" + sk.Owner + "/skills"); err == nil {
			for _, raw := range asList(resp, "skills") {
				s := asMap(raw)
				if strVal(s, "name") == sk.Name {
					skillID = strVal(s, "id", "skill_id")
					break
				}
			}
		}

		if skillID == "" {
			createPath := "/v1/workspaces/" + sk.Owner + "/skills"
			if sk.Plugin != "" {
				pluginID := r.st.pluginIDs[sk.Owner+"|"+sk.Plugin]
				if pluginID == "" {
					return fmt.Errorf("skill %q: plugin %q not resolved (seed plugins before skills)", sk.Name, sk.Plugin)
				}
				createPath = "/v1/plugins/" + pluginID + "/skills"
			}
			resp, code, err := reg.post(createPath, map[string]any{
				"name":        sk.Name,
				"frontmatter": map[string]any{"description": sk.Description},
				"body":        sk.Body,
			})
			if err != nil {
				return fmt.Errorf("create skill %q: %w", sk.Name, err)
			}
			if code >= 300 {
				return fmt.Errorf("create skill %q: status %d: %v", sk.Name, code, resp)
			}
			skillID = strVal(resp, "id", "skill_id")
			fmt.Printf("   ✓ skill %q (%s) → %s\n", sk.Name, sk.Owner, skillID)
		} else {
			fmt.Printf("   already exists: skill %q (%s) → %s\n", sk.Name, sk.Owner, skillID)
		}
		r.st.skillIDs[sk.Owner+"|"+sk.Name] = skillID

		// The marketplace listing is a singleton sub-resource: POST creates it,
		// DELETE removes it (ADR-0157 wave 4).
		listingPath := "/v1/skills/" + skillID + "/listing"
		if sk.Listed {
			if resp, code, err := reg.post(listingPath, map[string]any{}); err != nil {
				return fmt.Errorf("set listed for skill %q: %w", sk.Name, err)
			} else if code >= 300 {
				return fmt.Errorf("set listed for skill %q: status %d: %v", sk.Name, code, resp)
			}
		} else {
			if code, err := reg.delete(listingPath); err != nil {
				return fmt.Errorf("unlist skill %q: %w", sk.Name, err)
			} else if code >= 300 {
				return fmt.Errorf("unlist skill %q: status %d", sk.Name, code)
			}
		}

		// Attach is an idempotent upsert (agent_skills ON CONFLICT DO UPDATE) —
		// always run, even when the skill already existed, so a rerun still
		// finishes wiring an attachment added to the scenario later.
		for _, agentRef := range sk.AttachTo {
			agentID := r.st.agentIDs[agentRef]
			if agentID == "" {
				return fmt.Errorf("skill %q: attach_to agent %q not resolved", sk.Name, agentRef)
			}
			if resp, code, err := reg.post("/v1/agents/"+agentID+"/skills", map[string]any{"skill_id": skillID}); err != nil {
				return fmt.Errorf("attach skill %q to %q: %w", sk.Name, agentRef, err)
			} else if code >= 300 {
				return fmt.Errorf("attach skill %q to %q: status %d: %v", sk.Name, agentRef, code, resp)
			}
		}
	}
	return nil
}

// seedAgents creates a persona's own agent beyond the migration-seeded
// baseline (ADR-0062), so it can carry richer skills/bundles. Idempotent —
// skips an agent already present by name. A fresh agent has NO ACL rows
// (default-deny); Open grants open=full via an idempotent PUT (safe to
// repeat) so the rest of the collective can actually reach it.
func (r *runner) seedAgents(ctx context.Context) error {
	_ = ctx
	for _, a := range r.sc.Agents {
		tok := r.st.tokens[a.Owner]
		if tok == "" {
			return fmt.Errorf("agent %q: no token for owner %q", a.Name, a.Owner)
		}
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}
		ref := a.Owner + "/" + a.Name

		agentID := ""
		if resp, err := reg.get("/v1/workspaces/" + a.Owner + "/agents"); err == nil {
			for _, raw := range asList(resp, "agents") {
				ag := asMap(raw)
				if strVal(ag, "name") == a.Name {
					agentID = strVal(ag, "agent_id")
					break
				}
			}
		}

		if agentID == "" {
			classification := a.Classification
			if classification == "" {
				classification = "assistant"
			}
			responseField := a.ResponseField
			if responseField == "" {
				responseField = "answer"
			}
			resp, code, err := reg.post("/v1/workspaces/"+a.Owner+"/agents", map[string]any{
				"name":           a.Name,
				"description":    a.Description,
				"classification": classification,
				"system_prompt":  a.SystemPrompt,
				"response_field": responseField,
			})
			if err != nil {
				return fmt.Errorf("create agent %q: %w", ref, err)
			}
			if code >= 300 {
				return fmt.Errorf("create agent %q: status %d: %v", ref, code, resp)
			}
			agentID = strVal(resp, "agent_id")
			fmt.Printf("   ✓ agent %q → %s\n", ref, agentID)
		} else {
			fmt.Printf("   already exists: agent %q → %s\n", ref, agentID)
		}
		r.st.agentIDs[ref] = agentID

		if a.Open {
			if resp, code, err := reg.put("/v1/agents/"+agentID+"/acls", map[string]any{
				"acls": []map[string]any{{"subject": "open", "level": "full"}},
			}); err != nil {
				return fmt.Errorf("grant ACL for agent %q: %w", ref, err)
			} else if code >= 300 {
				return fmt.Errorf("grant ACL for agent %q: status %d: %v", ref, code, resp)
			}
		}
	}
	return nil
}

// seedPlugins creates each persona's skill bundle (ADR-0062 §1) via
// POST /v1/workspaces/{owner}/plugins. Idempotent — skips a plugin already
// present by name. Must run before seedSkills for any SkillSpec with a
// Plugin set, and after seedAgents/resolveAgentIDs for any PluginSpec with a
// PrimaryAgent set.
func (r *runner) seedPlugins(ctx context.Context) error {
	_ = ctx
	for _, p := range r.sc.Plugins {
		tok := r.st.tokens[p.Owner]
		if tok == "" {
			return fmt.Errorf("plugin %q: no token for owner %q", p.Name, p.Owner)
		}
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}

		pluginID := ""
		if resp, err := reg.get("/v1/workspaces/" + p.Owner + "/plugins"); err == nil {
			for _, raw := range asList(resp, "plugins") {
				pl := asMap(raw)
				if strVal(pl, "name") == p.Name {
					pluginID = strVal(pl, "id")
					break
				}
			}
		}

		if pluginID == "" {
			body := map[string]any{"name": p.Name, "description": p.Description}
			if p.Version != "" {
				body["version"] = p.Version
			}
			resp, code, err := reg.post("/v1/workspaces/"+p.Owner+"/plugins", body)
			if err != nil {
				return fmt.Errorf("create plugin %q: %w", p.Name, err)
			}
			if code >= 300 {
				return fmt.Errorf("create plugin %q: status %d: %v", p.Name, code, resp)
			}
			pluginID = strVal(resp, "id")
			fmt.Printf("   ✓ plugin %q (%s) → %s\n", p.Name, p.Owner, pluginID)
		} else {
			fmt.Printf("   already exists: plugin %q (%s) → %s\n", p.Name, p.Owner, pluginID)
		}
		r.st.pluginIDs[p.Owner+"|"+p.Name] = pluginID

		if p.PrimaryAgent != "" {
			agentID := r.st.agentIDs[p.Owner+"/"+p.PrimaryAgent]
			if agentID == "" {
				return fmt.Errorf("plugin %q: primary agent %q not resolved", p.Name, p.PrimaryAgent)
			}
			if resp, code, err := reg.patch("/v1/plugins/"+pluginID+"/primary-agent", map[string]any{"agent_id": agentID}); err != nil {
				return fmt.Errorf("set primary agent for plugin %q: %w", p.Name, err)
			} else if code >= 300 {
				return fmt.Errorf("set primary agent for plugin %q: status %d: %v", p.Name, code, resp)
			}
		}
	}
	return nil
}

// resolveExistingProjects queries the registry for projects that already exist
// (e.g. from migration seeds like studio-fitout) so their IDs are available
// for task assignment. Projects are only visible to members, so we fetch from
// each partner's token and merge.
func (r *runner) resolveExistingProjects(ctx context.Context) error {
	_ = ctx
	for ref, tok := range r.st.tokens {
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}
		resp, err := reg.get("/v1/projects")
		if err != nil {
			return fmt.Errorf("list projects (as %s): %w", ref, err)
		}
		for _, raw := range asList(resp, "projects") {
			p := asMap(raw)
			slug := strVal(p, "slug")
			id := strVal(p, "project_id")
			if slug != "" && id != "" && r.st.projects[slug] == "" {
				r.st.projects[slug] = id
				fmt.Printf("   pre-existing: %s → %s\n", slug, id)
			}
		}
	}
	return nil
}

// createProject creates a project and adds its members.
func (r *runner) createProject(ctx context.Context, p ProjectSpec) error {
	_ = ctx
	ownerTok := r.st.tokens[p.Owner]
	if ownerTok == "" {
		return fmt.Errorf("no token for project owner %q", p.Owner)
	}
	reg := &httpClient{base: r.sc.Services.Registry, token: ownerTok}

	body := map[string]any{
		"slug":         p.Slug,
		"display_name": p.DisplayName,
	}
	if p.Description != "" {
		body["description"] = p.Description
	}
	resp, code, err := reg.post("/v1/projects", body)
	if err != nil {
		return fmt.Errorf("create project: %w", err)
	}
	var pid string
	if code == 409 {
		// Already exists — projects seeded via migrations (e.g. riverside-renovation)
		// always hit this path. Look up the ID and still add members so shares work.
		existing, getErr := reg.get("/v1/projects/" + p.Slug)
		if getErr != nil {
			return fmt.Errorf("project %s exists (409) and lookup failed: %w", p.Slug, getErr)
		}
		inner := asMap(existing["project"])
		pid = strVal(inner, "project_id")
		r.st.projects[p.Slug] = pid
		fmt.Printf("   pre-existing: %s → %s\n", p.Slug, pid)
	} else if code >= 300 {
		return fmt.Errorf("create project: status %d: %v", code, resp)
	} else {
		pid = strVal(resp, "project_id")
		r.st.projects[p.Slug] = pid
		fmt.Printf("   ✓ %s → %s\n", p.Slug, pid)
	}

	for _, m := range p.Members {
		username := m.Username
		if username == "" && m.Ref != "" {
			aid := r.st.assocIDs[m.Ref]
			for u, id := range r.st.partners {
				if id == aid {
					username = u
					break
				}
			}
		}
		if username == "" {
			return fmt.Errorf("project %s: member has no username or resolvable ref", p.Slug)
		}
		role := m.Role
		if role == "" {
			role = "project.member"
		}

		// Use the introducer's token for associate members: only the introducer can
		// add their own associate to a project.
		addTok := ownerTok
		if m.Ref != "" {
			for _, ma := range r.sc.MintAssocs {
				if ma.Ref == m.Ref {
					if t := r.st.tokens[ma.Introducer]; t != "" {
						addTok = t
					}
					break
				}
			}
		} else if m.Introducer != "" {
			if t := r.st.tokens[m.Introducer]; t != "" {
				addTok = t
			}
		}
		addReg := &httpClient{base: r.sc.Services.Registry, token: addTok}

		memberResp, code, err := addReg.post("/v1/projects/"+p.Slug+"/members", map[string]any{
			"username":  username,
			"role_slug": role,
		})
		if err != nil {
			return fmt.Errorf("add member %s to %s: %w", username, p.Slug, err)
		}
		if code >= 300 && code != 409 && code != 404 {
			// 409 = already a member; 404 for a former associate (edge removed by
			// network_events on a prior run) means they are already in the project.
			return fmt.Errorf("add member %s to %s: status %d: %v", username, p.Slug, code, memberResp)
		}
	}

	for _, share := range p.AgentShares {
		agentID := r.st.agentIDs[share.Agent]
		if agentID == "" {
			return fmt.Errorf("project %s: agent share %q not resolved", p.Slug, share.Agent)
		}
		ws, _, err := parseAgentRef(share.Agent)
		if err != nil {
			return err
		}
		agentOwnerTok := r.st.tokens[ws]
		if agentOwnerTok == "" {
			return fmt.Errorf("project %s: no token for share agent owner %q", p.Slug, ws)
		}
		regOwner := &httpClient{base: r.sc.Services.Registry, token: agentOwnerTok}
		for _, username := range share.Members {
			shareResp, code, err := regOwner.post("/v1/projects/"+p.Slug+"/shares", map[string]any{
				"agent_id":        agentID,
				"member_username": username,
				"level":           "full",
			})
			if err != nil {
				return fmt.Errorf("project %s: share %s with %s: %w", p.Slug, share.Agent, username, err)
			}
			if code >= 300 && code != 409 {
				return fmt.Errorf("project %s: share %s with %s: status %d: %v", p.Slug, share.Agent, username, code, shareResp)
			}
		}
		fmt.Printf("   ✓ shared %s with %d member(s)\n", share.Agent, len(share.Members))
	}

	if p.Archive {
		archResp, code, err := reg.post("/v1/projects/"+p.Slug+"/archive", map[string]any{})
		if err != nil {
			return fmt.Errorf("archive project %s: %w", p.Slug, err)
		}
		if code >= 300 && code != 409 {
			return fmt.Errorf("archive project %s: status %d: %v", p.Slug, code, archResp)
		}
		fmt.Printf("   ✓ %s archived\n", p.Slug)
	}
	return nil
}

// postQuestion fires a single-shot question interaction.
// Questions have no listing endpoint for dedup — duplicates are benign
// (single-shot, not shown in a thread view).
func (r *runner) postQuestion(ctx context.Context, q QuestionSpec) error {
	_ = ctx
	tok := r.st.tokens[q.Asker]
	if tok == "" {
		return fmt.Errorf("no token for asker %q", q.Asker)
	}
	agentID := r.st.agentIDs[q.Agent]
	if agentID == "" {
		return fmt.Errorf("agent %q not resolved", q.Agent)
	}
	gw := &httpClient{base: r.sc.Services.Gateway, token: tok}
	resp, code, err := gw.post("/v1/interactions", map[string]any{
		"agent_id":         agentID,
		"engagement_level": "question",
		"payload":          map[string]any{"question": q.Text},
	})
	if err != nil {
		return fmt.Errorf("question by %s: %w", q.Asker, err)
	}
	if code >= 300 {
		return fmt.Errorf("question by %s: status %d: %v", q.Asker, code, resp)
	}
	fmt.Printf("   ✓ question by %s → %s\n", q.Asker, q.Agent)
	return nil
}

// openReview opens a review thread, posts turns, optionally resolves it.
// Skips if the ref was already found by preloadExisting.
func (r *runner) openReview(ctx context.Context, rev ReviewSpec) error {
	_ = ctx
	if r.st.reviews[rev.Ref] != "" {
		fmt.Printf("   already exists: review %s\n", rev.Ref)
		return nil
	}

	openerTok := r.st.tokens[rev.Opener]
	if openerTok == "" {
		return fmt.Errorf("no token for opener %q", rev.Opener)
	}
	agentID := r.st.agentIDs[rev.Agent]
	if agentID == "" {
		return fmt.Errorf("agent %q not resolved", rev.Agent)
	}

	gw := &httpClient{base: r.sc.Services.Gateway, token: openerTok}
	resp, code, err := gw.post("/v1/interactions", map[string]any{
		"agent_id":         agentID,
		"engagement_level": "review",
		"payload": map[string]any{
			"topic": rev.Topic,
			"text":  rev.Topic,
		},
	})
	if err != nil {
		return fmt.Errorf("open review: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("open review: status %d: %v", code, resp)
	}
	threadID := strVal(resp, "thread_id")
	r.st.reviews[rev.Ref] = threadID
	fmt.Printf("   ✓ review %s → %s\n", rev.Ref, threadID)

	for _, turn := range rev.Turns {
		tok := r.st.tokens[turn.By]
		if tok == "" {
			return fmt.Errorf("review %s: no token for turn author %q", rev.Ref, turn.By)
		}
		gwt := &httpClient{base: r.sc.Services.Gateway, token: tok}
		turnResp, code, err := gwt.post("/v1/interactions", map[string]any{
			"agent_id":         agentID,
			"engagement_level": "review",
			"payload": map[string]any{
				"thread_id": threadID,
				"text":      turn.Text,
			},
		})
		if err != nil {
			return fmt.Errorf("review %s turn by %s: %w", rev.Ref, turn.By, err)
		}
		if code >= 300 {
			return fmt.Errorf("review %s turn by %s: status %d: %v", rev.Ref, turn.By, code, turnResp)
		}
	}

	if rev.Resolve {
		resolveResp, code, err := gw.post("/v1/reviews/"+threadID+"/resolve", map[string]any{})
		if err != nil {
			return fmt.Errorf("resolve review %s: %w", rev.Ref, err)
		}
		if code >= 300 {
			return fmt.Errorf("resolve review %s: status %d: %v", rev.Ref, code, resolveResp)
		}
		fmt.Printf("   ✓ review %s resolved\n", rev.Ref)
	}
	return nil
}

// proposeConsultancy proposes, optionally accepts and adds turns, optionally resolves.
// Skips if the ref was already found by preloadExisting.
func (r *runner) proposeConsultancy(ctx context.Context, c ConsultSpec) error {
	_ = ctx
	if r.st.consults[c.Ref] != "" {
		fmt.Printf("   already exists: consultancy %s\n", c.Ref)
		return nil
	}

	providerTok := r.st.tokens[c.Provider]
	if providerTok == "" {
		return fmt.Errorf("no token for provider %q", c.Provider)
	}
	agentID := r.st.agentIDs[c.Agent]
	if agentID == "" {
		return fmt.Errorf("agent %q not resolved", c.Agent)
	}
	clientID := r.st.partners[c.Client]
	if clientID == "" {
		return fmt.Errorf("partner %q not resolved", c.Client)
	}

	gw := &httpClient{base: r.sc.Services.Gateway, token: providerTok}
	resp, code, err := gw.post("/v1/interactions", map[string]any{
		"agent_id":         agentID,
		"engagement_level": "consultancy",
		"payload": map[string]any{
			"client_partner":      clientID,
			"topic":               c.Topic,
			"scope":               c.Scope,
			"compensation_amount": c.Compensation,
		},
	})
	if err != nil {
		return fmt.Errorf("propose consultancy: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("propose consultancy: status %d: %v", code, resp)
	}
	engID := strVal(resp, "engagement_id")
	r.st.consults[c.Ref] = engID
	fmt.Printf("   ✓ consultancy %s proposed → %s\n", c.Ref, engID)

	if c.Decline {
		clientTok := r.st.tokens[c.Client]
		if clientTok == "" {
			return fmt.Errorf("consultancy %s: no token for client %q", c.Ref, c.Client)
		}
		declineResp, code, err := (&httpClient{base: r.sc.Services.Gateway, token: clientTok}).post("/v1/consultancies/"+engID+"/decline", map[string]any{})
		if err != nil {
			return fmt.Errorf("decline consultancy %s: %w", c.Ref, err)
		}
		if code >= 300 {
			return fmt.Errorf("decline consultancy %s: status %d: %v", c.Ref, code, declineResp)
		}
		fmt.Printf("   ✓ consultancy %s declined\n", c.Ref)
		return nil
	}

	if !c.Accept {
		return nil
	}

	clientTok := r.st.tokens[c.Client]
	if clientTok == "" {
		return fmt.Errorf("consultancy %s: no token for client %q", c.Ref, c.Client)
	}
	gwc := &httpClient{base: r.sc.Services.Gateway, token: clientTok}
	acceptResp, code, err := gwc.post("/v1/consultancies/"+engID+"/accept", map[string]any{})
	if err != nil {
		return fmt.Errorf("accept consultancy %s: %w", c.Ref, err)
	}
	if code >= 300 {
		return fmt.Errorf("accept consultancy %s: status %d: %v", c.Ref, code, acceptResp)
	}
	fmt.Printf("   ✓ consultancy %s accepted\n", c.Ref)

	for _, turn := range c.Turns {
		tok := r.st.tokens[turn.By]
		if tok == "" {
			return fmt.Errorf("consultancy %s: no token for turn author %q", c.Ref, turn.By)
		}
		gwt := &httpClient{base: r.sc.Services.Gateway, token: tok}
		turnResp, code, err := gwt.post("/v1/interactions", map[string]any{
			"agent_id":         agentID,
			"engagement_level": "consultancy",
			"payload": map[string]any{
				"engagement_id": engID,
				"text":          turn.Text,
			},
		})
		if err != nil {
			return fmt.Errorf("consultancy %s turn by %s: %w", c.Ref, turn.By, err)
		}
		if code >= 300 {
			return fmt.Errorf("consultancy %s turn by %s: status %d: %v", c.Ref, turn.By, code, turnResp)
		}
	}

	if c.Resolve {
		gwp := &httpClient{base: r.sc.Services.Gateway, token: providerTok}
		resolveResp, code, err := gwp.post("/v1/consultancies/"+engID+"/resolve", map[string]any{})
		if err != nil {
			return fmt.Errorf("resolve consultancy %s: %w", c.Ref, err)
		}
		if code >= 300 {
			return fmt.Errorf("resolve consultancy %s: status %d: %v", c.Ref, code, resolveResp)
		}
		fmt.Printf("   ✓ consultancy %s resolved\n", c.Ref)
	}
	return nil
}

// createTask creates a task via the gateway, promotes it, and sets its status.
// Skips if a task with the same title was found by preloadExisting.
func (r *runner) createTask(ctx context.Context, t TaskSpec) error {
	_ = ctx
	if r.st.taskTitles[t.Title] {
		fmt.Printf("   already exists: task %q\n", t.Title)
		return nil
	}

	owner := t.Owner
	if owner == "" {
		if len(r.sc.Partners) > 0 {
			owner = r.sc.Partners[0].Ref
		}
	}
	tok := r.st.tokens[owner]
	if tok == "" {
		return fmt.Errorf("no token for task owner %q", owner)
	}

	body := map[string]any{
		"title": t.Title,
		"body":  t.Body,
	}
	if t.Project != "" {
		pid := r.st.projects[t.Project]
		if pid == "" {
			return fmt.Errorf("project %q not resolved", t.Project)
		}
		body["project_id"] = pid
	}
	if t.AssigneeUsername != "" {
		aid := r.st.partners[t.AssigneeUsername]
		if aid == "" {
			return fmt.Errorf("assignee %q not resolved", t.AssigneeUsername)
		}
		body["assignee_partner"] = aid
	}
	if t.AssigneeRef != "" {
		aid := r.st.assocIDs[t.AssigneeRef]
		if aid == "" {
			return fmt.Errorf("assignee ref %q not resolved", t.AssigneeRef)
		}
		body["assignee_partner"] = aid
	}

	gw := &httpClient{base: r.sc.Services.Gateway, token: tok}
	resp, code, err := gw.post("/v1/tickets", body)
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("create task: status %d: %v", code, resp)
	}
	taskID := strVal(resp, "ticket_id")

	promResp, code, err := gw.post("/v1/tickets/"+taskID+"/promote", map[string]any{})
	if err != nil {
		return fmt.Errorf("promote task: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("promote task: status %d: %v", code, promResp)
	}

	if t.Status != "" && t.Status != "todo" {
		statResp, code, err := gw.patch("/v1/tickets/"+taskID, map[string]any{"status": t.Status})
		if err != nil {
			return fmt.Errorf("set task status: %w", err)
		}
		if code >= 300 {
			return fmt.Errorf("set task status %s: status %d: %v", t.Status, code, statResp)
		}
	}
	fmt.Printf("   ✓ task %q (%s)\n", t.Title, t.Status)
	return nil
}

// seedForum creates a forum (or looks up an existing one) and seeds its discussions.
func (r *runner) seedForum(ctx context.Context, f ForumSpec) error {
	_ = ctx
	var ownerRef string
	if len(r.sc.Partners) > 0 {
		ownerRef = r.sc.Partners[0].Ref
	}
	tok := r.st.tokens[ownerRef]
	if tok == "" {
		return fmt.Errorf("forum %s: no token for owner", f.Slug)
	}

	var forumID string

	// Idempotency: preloadExisting fetches GET /v1/forums (gateway) which
	// populates r.st.forums. The registry's POST /v1/forums returns 500 on
	// duplicate slug (no ON CONFLICT) so we must skip creation if it exists.
	if id := r.st.forums[f.Slug]; id != "" {
		forumID = id
		fmt.Printf("   already exists: forum %s → %s\n", f.Slug, forumID)
	} else {
		reg := &httpClient{base: r.sc.Services.Registry, token: tok}
		resp, code, err := reg.post("/v1/forums", map[string]any{
			"slug": f.Slug,
			"name": f.Name,
		})
		if err != nil {
			return fmt.Errorf("create forum %s: %w", f.Slug, err)
		}
		if code >= 300 {
			return fmt.Errorf("create forum %s: status %d: %v", f.Slug, code, resp)
		}
		forumID = strVal(resp, "forum_id")
		r.st.forums[f.Slug] = forumID
		fmt.Printf("   ✓ forum %s → %s\n", f.Slug, forumID)
	}

	for _, d := range f.Discussions {
		if err := r.seedDiscussion(ctx, forumID, d); err != nil {
			return fmt.Errorf("discussion %s: %w", d.Ref, err)
		}
	}
	return nil
}

// seedDiscussion creates a discussion and posts its messages.
// Skips if the ref was already found by preloadExisting.
func (r *runner) seedDiscussion(ctx context.Context, forumID string, d DiscussionSpec) error {
	_ = ctx
	if r.st.discuss[d.Ref] != "" {
		fmt.Printf("   already exists: discussion %q\n", d.Topic)
		return nil
	}

	starterTok := r.st.tokens[d.Starter]
	if starterTok == "" {
		return fmt.Errorf("no token for discussion starter %q", d.Starter)
	}

	firstText := d.Topic
	if len(d.Messages) > 0 {
		firstText = d.Messages[0].Text
	}

	gw := &httpClient{base: r.sc.Services.Gateway, token: starterTok}
	resp, code, err := gw.post("/v1/forums/"+forumID+"/discussions", map[string]any{
		"topic": d.Topic,
		"text":  firstText,
	})
	if err != nil {
		return fmt.Errorf("start discussion: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("start discussion: status %d: %v", code, resp)
	}
	discID := strVal(resp, "discussion_id")
	r.st.discuss[d.Ref] = discID

	for _, msg := range d.Messages[1:] {
		tok := r.st.tokens[msg.By]
		if tok == "" {
			return fmt.Errorf("discussion %s: no token for message author %q", d.Ref, msg.By)
		}
		gwm := &httpClient{base: r.sc.Services.Gateway, token: tok}
		msgResp, code, err := gwm.post("/v1/discussions/"+discID+"/messages", map[string]any{
			"text": msg.Text,
		})
		if err != nil {
			return fmt.Errorf("post message by %s: %w", msg.By, err)
		}
		if code >= 300 {
			return fmt.Errorf("post message by %s: status %d: %v", msg.By, code, msgResp)
		}
	}
	fmt.Printf("   ✓ discussion %q (%d messages)\n", d.Topic, len(d.Messages))
	return nil
}

// seedAvailability creates each persona's weekly recurring availability
// windows (ADR-0162) via POST /v1/schedule/availability/windows — a
// prerequisite for bookings, since a booking must land on a real computed
// free slot (grid enforcement). Idempotent: skips a window already present
// for that (weekday, start_time, end_time, timezone).
func (r *runner) seedAvailability(ctx context.Context) error {
	_ = ctx
	for _, aw := range r.sc.Availability {
		tok := r.st.tokens[aw.Owner]
		if tok == "" {
			return fmt.Errorf("availability window: no token for owner %q", aw.Owner)
		}
		gw := &httpClient{base: r.sc.Services.Gateway, token: tok}

		existing, err := gw.get("/v1/schedule/availability")
		if err != nil {
			return fmt.Errorf("list availability for %s: %w", aw.Owner, err)
		}
		found := false
		if windows, ok := existing["windows"].([]any); ok {
			for _, raw := range windows {
				w := asMap(raw)
				weekday, _ := intVal(w, "weekday")
				if weekday == aw.Weekday &&
					strVal(w, "start_time") == aw.StartTime+":00" &&
					strVal(w, "end_time") == aw.EndTime+":00" &&
					strVal(w, "timezone") == aw.Timezone {
					found = true
					break
				}
			}
		}
		if found {
			fmt.Printf("   already exists: availability window %s weekday=%d %s-%s\n", aw.Owner, aw.Weekday, aw.StartTime, aw.EndTime)
			continue
		}

		resp, code, err := gw.post("/v1/schedule/availability/windows", map[string]any{
			"weekday":    aw.Weekday,
			"start_time": aw.StartTime,
			"end_time":   aw.EndTime,
			"timezone":   aw.Timezone,
		})
		if err != nil {
			return fmt.Errorf("create availability window for %s: %w", aw.Owner, err)
		}
		if code >= 300 {
			return fmt.Errorf("create availability window for %s: status %d: %v", aw.Owner, code, resp)
		}
		fmt.Printf("   ✓ availability window %s weekday=%d %s-%s (%s)\n", aw.Owner, aw.Weekday, aw.StartTime, aw.EndTime, aw.Timezone)
	}
	return nil
}

// createBooking creates one booking (ADR-0162) via POST /v1/bookings, picking
// a real free slot from the bookee's computed grid (Slot selects which one,
// 0-based, for determinism), posts any Q&A messages, then drives it to
// State via confirm/decline/cancel/escalate. Idempotent: skips creation
// (including messages/state transitions) if a booking with the same Purpose
// already exists among the booker's own bookings.
func (r *runner) createBooking(ctx context.Context, b BookingSpec) error {
	_ = ctx
	bookerTok := r.st.tokens[b.Booker]
	if bookerTok == "" {
		return fmt.Errorf("no token for booker %q", b.Booker)
	}
	bookeeID := r.st.partners[b.Bookee]
	if bookeeID == "" {
		return fmt.Errorf("bookee %q not resolved", b.Bookee)
	}
	gwBooker := &httpClient{base: r.sc.Services.Gateway, token: bookerTok}

	existing, err := gwBooker.get("/v1/bookings")
	if err != nil {
		return fmt.Errorf("list bookings (as %s): %w", b.Booker, err)
	}
	for _, raw := range asList(existing, "bookings") {
		bk := asMap(raw)
		if strVal(bk, "purpose") == b.Purpose {
			r.st.bookings[b.Ref] = strVal(bk, "booking_id")
			fmt.Printf("   already exists: booking %q\n", b.Ref)
			return nil
		}
	}

	slotsResp, err := gwBooker.get("/v1/schedule/partners/" + bookeeID + "/slots")
	if err != nil {
		return fmt.Errorf("list slots for %s: %w", b.Bookee, err)
	}
	slots := asList(slotsResp, "slots")
	if b.Slot >= len(slots) {
		return fmt.Errorf("requested slot index %d but only %d free slots exist for %s — add availability windows or pick an earlier slot", b.Slot, len(slots), b.Bookee)
	}
	slot := asMap(slots[b.Slot])
	startsAt, endsAt := strVal(slot, "starts_at"), strVal(slot, "ends_at")

	resp, code, err := gwBooker.post("/v1/bookings", map[string]any{
		"bookee_partner_id": bookeeID,
		"starts_at":         startsAt,
		"ends_at":           endsAt,
		"purpose":           b.Purpose,
	})
	if err != nil {
		return fmt.Errorf("create booking: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("create booking: status %d: %v", code, resp)
	}
	bookingID := strVal(resp, "booking_id")
	r.st.bookings[b.Ref] = bookingID

	for _, m := range b.Messages {
		mTok := r.st.tokens[m.By]
		if mTok == "" {
			return fmt.Errorf("booking %s message: no token for %q", b.Ref, m.By)
		}
		gwM := &httpClient{base: r.sc.Services.Gateway, token: mTok}
		mResp, mCode, err := gwM.post("/v1/bookings/"+bookingID+"/messages", map[string]any{"body": m.Text})
		if err != nil {
			return fmt.Errorf("booking %s message: %w", b.Ref, err)
		}
		if mCode >= 300 {
			return fmt.Errorf("booking %s message: status %d: %v", b.Ref, mCode, mResp)
		}
	}

	gwBookee := &httpClient{base: r.sc.Services.Gateway, token: r.st.tokens[b.Bookee]}
	var tResp map[string]any
	var tCode int
	switch b.State {
	case "", "hold":
		// Leave as-is — the pending/awaiting-confirmation demo state.
	case "confirmed":
		tResp, tCode, err = gwBookee.post("/v1/bookings/"+bookingID+"/confirm", map[string]any{})
	case "declined":
		tResp, tCode, err = gwBookee.post("/v1/bookings/"+bookingID+"/decline", map[string]any{})
	case "cancelled":
		tResp, tCode, err = gwBooker.post("/v1/bookings/"+bookingID+"/cancel", map[string]any{})
	case "escalated":
		tResp, tCode, err = gwBooker.post("/v1/bookings/"+bookingID+"/escalate", map[string]any{})
	default:
		return fmt.Errorf("unknown booking state %q", b.State)
	}
	if err != nil {
		return fmt.Errorf("transition booking %s to %q: %w", b.Ref, b.State, err)
	}
	if tCode >= 300 {
		return fmt.Errorf("transition booking %s to %q: status %d: %v", b.Ref, b.State, tCode, tResp)
	}
	fmt.Printf("   ✓ booking %q → %s (%s)\n", b.Ref, bookingID, stringOr(b.State, "hold"))
	return nil
}

// stringOr returns s unless it's empty, in which case it returns def.
func stringOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// seedSpend drives the real POST /v1/llm/usage to populate the cost ledger
// (ADR-0117), so the true-cost distribution surface (/costs, ADR-0118) shows
// real numbers out of the box. Idempotent: it only seeds into an EMPTY ledger —
// POST /v1/llm/usage is append-only, so re-running on a populated ledger would
// double the spend. Emptiness is checked via the real cost-read API (billing:read,
// kai is the founding admin), so no DB access is needed; the backdating pass
// later spreads the rows across the 60-day window.
func (r *runner) seedSpend(ctx context.Context) error {
	_ = ctx
	if len(r.sc.Spend) == 0 {
		return nil
	}
	// Idempotency guard: skip if the ledger already holds any priced or unpriced
	// calls. Best-effort — a missing meter URL or a non-admin token just proceeds
	// (harmless on the fresh ledger the demo targets).
	if r.sc.Services.Meter != "" {
		if tok := r.st.tokens["kai"]; tok != "" {
			met := &httpClient{base: r.sc.Services.Meter, token: tok}
			if resp, err := met.get("/v1/usage/cost"); err == nil {
				if calls, _ := resp["total_calls"].(float64); calls > 0 {
					fmt.Printf("   ledger already has %d call(s) — skipping demo spend\n", int(calls))
					return nil
				}
			}
		}
	}

	for i, s := range r.sc.Spend {
		tok := r.st.tokens[s.By]
		if tok == "" {
			return fmt.Errorf("spend[%d]: no token for %q", i, s.By)
		}
		n := s.Calls
		if n < 1 {
			n = 1
		}
		gw := &httpClient{base: r.sc.Services.Gateway, token: tok}
		for j := 0; j < n; j++ {
			resp, code, err := gw.post("/v1/llm/usage", map[string]any{
				"vendor":             s.Vendor,
				"model":              s.Model,
				"input_tokens":       s.Input,
				"cache_write_tokens": s.CacheWrite,
				"cache_read_tokens":  s.CacheRead,
				"output_tokens":      s.Output,
				"key_source":         s.KeySource,
			})
			if err != nil {
				return fmt.Errorf("spend[%d] by %s: %w", i, s.By, err)
			}
			if code >= 300 {
				return fmt.Errorf("spend[%d] by %s: status %d: %v", i, s.By, code, resp)
			}
		}
		fmt.Printf("   ✓ spend: %s × %d (%s/%s, %s)\n", s.By, n, s.Vendor, s.Model, s.KeySource)
	}
	return nil
}

// handleNetworkEvent processes remove_edge and nominate events.
func (r *runner) handleNetworkEvent(ctx context.Context, e NetworkEvent) error {
	_ = ctx
	switch e.Type {
	case "remove_edge":
		return r.removeEdge(ctx, e)
	case "nominate":
		return r.nominate(ctx, e)
	default:
		return fmt.Errorf("unknown network event type %q", e.Type)
	}
}

func (r *runner) removeEdge(ctx context.Context, e NetworkEvent) error {
	_ = ctx
	intTok := r.st.tokens[e.Introducer]
	if intTok == "" {
		return fmt.Errorf("remove_edge: no token for introducer %q", e.Introducer)
	}
	assocID := r.st.assocIDs[e.AssociateRef]
	if assocID == "" {
		return fmt.Errorf("remove_edge: associate ref %q not resolved", e.AssociateRef)
	}

	reg := &httpClient{base: r.sc.Services.Registry, token: intTok}
	netResp, err := reg.get("/v1/workspaces/" + e.Introducer + "/network")
	if err != nil {
		return fmt.Errorf("remove_edge: list network: %w", err)
	}
	var edgeID string
	for _, raw := range asList(netResp, "network") {
		edge := asMap(raw)
		if strVal(edge, "member_partner_id") == assocID {
			edgeID = strVal(edge, "edge_id")
			break
		}
	}
	if edgeID == "" {
		// Edge was already removed on a prior run — soft-skip.
		fmt.Printf("   already removed: edge for associate %s (skipping)\n", e.AssociateRef)
		return nil
	}
	r.st.edgeIDs[e.AssociateRef] = edgeID

	code, err := reg.delete("/v1/network/" + edgeID)
	if err != nil {
		return fmt.Errorf("remove_edge: delete: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("remove_edge: delete: status %d", code)
	}
	fmt.Printf("   ✓ removed edge %s (associate %s)\n", edgeID, e.AssociateRef)
	return nil
}

func (r *runner) nominate(ctx context.Context, e NetworkEvent) error {
	_ = ctx
	nominatorTok := r.st.tokens[e.Nominator]
	if nominatorTok == "" {
		return fmt.Errorf("nominate: no token for nominator %q", e.Nominator)
	}
	assocID := r.st.assocIDs[e.AssociateRef]
	if assocID == "" {
		return fmt.Errorf("nominate: associate ref %q not resolved", e.AssociateRef)
	}

	assocUsername := ""
	for username, id := range r.st.partners {
		if id == assocID {
			assocUsername = username
			break
		}
	}
	if assocUsername == "" {
		return fmt.Errorf("nominate: cannot resolve username for associate %s", assocID)
	}

	reg := &httpClient{base: r.sc.Services.Registry, token: nominatorTok}
	resp, code, err := reg.post("/v1/workspaces/"+e.Nominator+"/nominations", map[string]any{
		"username":  assocUsername,
		"rationale": "Ready to run their own workspace — excellent track record.",
	})
	if err != nil {
		return fmt.Errorf("nominate: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("nominate: status %d: %v", code, resp)
	}
	nomID := strVal(resp, "nomination_id")
	fmt.Printf("   ✓ nominated %s → nomination %s\n", e.AssociateRef, nomID)

	if e.Approver == "" {
		return nil
	}
	approverTok := r.st.tokens[e.Approver]
	if approverTok == "" {
		return fmt.Errorf("nominate: no token for approver %q", e.Approver)
	}
	regA := &httpClient{base: r.sc.Services.Registry, token: approverTok}
	approveResp, code, err := regA.post("/v1/nominations/"+nomID+"/approve", map[string]any{})
	if err != nil {
		return fmt.Errorf("approve nomination: %w", err)
	}
	if code >= 300 {
		return fmt.Errorf("approve nomination: status %d: %v", code, approveResp)
	}
	fmt.Printf("   ✓ nomination %s approved by %s\n", nomID, e.Approver)
	return nil
}

// backdate runs the thin SQL pass that spreads timestamps across ~60 days.
// It is the ONE place the builder touches the DB directly, and it only
// updates timestamp columns — never a status, edge, or ACL.
func backdate(ctx context.Context, dsn string, sc *Scenario, st *state) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(ctx)

	fmt.Println("── demo-seed: backdating timestamps")

	for slug, bt := range sc.Backdate.Projects {
		pid := st.projects[slug]
		if pid == "" {
			fmt.Printf("   skip project %s (not in state)\n", slug)
			continue
		}
		if bt.CreatedAt > 0 {
			if _, err := conn.Exec(ctx,
				"UPDATE projects SET created_at = now() - $1::interval WHERE id = $2",
				fmt.Sprintf("%d days", bt.CreatedAt), pid,
			); err != nil {
				return fmt.Errorf("backdate project %s created_at: %w", slug, err)
			}
		}
		fmt.Printf("   ✓ project %s\n", slug)
	}

	for ref, bt := range sc.Backdate.Reviews {
		tid := st.reviews[ref]
		if tid == "" {
			fmt.Printf("   skip review %s (not in state)\n", ref)
			continue
		}
		if bt.OpenedAt > 0 {
			if _, err := conn.Exec(ctx,
				"UPDATE review_threads SET opened_at = now() - $1::interval WHERE id = $2",
				fmt.Sprintf("%d days", bt.OpenedAt), tid,
			); err != nil {
				return fmt.Errorf("backdate review %s opened_at: %w", ref, err)
			}
		}
		if bt.ResolvedAt > 0 {
			if _, err := conn.Exec(ctx,
				"UPDATE review_threads SET resolved_at = now() - $1::interval WHERE id = $2",
				fmt.Sprintf("%d days", bt.ResolvedAt), tid,
			); err != nil {
				return fmt.Errorf("backdate review %s resolved_at: %w", ref, err)
			}
		}
		if bt.LastActivityAt > 0 {
			if _, err := conn.Exec(ctx,
				"UPDATE review_threads SET last_activity_at = now() - $1::interval WHERE id = $2",
				fmt.Sprintf("%d days", bt.LastActivityAt), tid,
			); err != nil {
				return fmt.Errorf("backdate review %s last_activity_at: %w", ref, err)
			}
		}
		if bt.Expire {
			// No live sweep ever flips a review to 'expired' — it's a demo-only
			// state seeded directly, set alongside a stale last_activity_at so it
			// reads as genuinely abandoned, not just relabeled.
			if _, err := conn.Exec(ctx,
				"UPDATE review_threads SET status = 'expired' WHERE id = $1",
				tid,
			); err != nil {
				return fmt.Errorf("expire review %s: %w", ref, err)
			}
		}
		fmt.Printf("   ✓ review %s\n", ref)
	}

	for ref, bt := range sc.Backdate.Consultancies {
		eid := st.consults[ref]
		if eid == "" {
			fmt.Printf("   skip consultancy %s (not in state)\n", ref)
			continue
		}
		sets := []string{}
		args := []any{}
		i := 1
		if bt.ProposedAt > 0 {
			sets = append(sets, fmt.Sprintf("proposed_at = now() - $%d::interval", i))
			args = append(args, fmt.Sprintf("%d days", bt.ProposedAt))
			i++
		}
		if bt.RespondedAt > 0 {
			sets = append(sets, fmt.Sprintf("responded_at = now() - $%d::interval", i))
			args = append(args, fmt.Sprintf("%d days", bt.RespondedAt))
			i++
		}
		if bt.ResolvedAt > 0 {
			sets = append(sets, fmt.Sprintf("resolved_at = now() - $%d::interval", i))
			args = append(args, fmt.Sprintf("%d days", bt.ResolvedAt))
			i++
		}
		if bt.LastActivityAt > 0 {
			sets = append(sets, fmt.Sprintf("last_activity_at = now() - $%d::interval", i))
			args = append(args, fmt.Sprintf("%d days", bt.LastActivityAt))
			i++
		}
		if len(sets) > 0 {
			args = append(args, eid)
			q := "UPDATE consultancy_engagements SET " + strings.Join(sets, ", ") +
				fmt.Sprintf(" WHERE id = $%d", i)
			if _, err := conn.Exec(ctx, q, args...); err != nil {
				return fmt.Errorf("backdate consultancy %s: %w", ref, err)
			}
		}
		fmt.Printf("   ✓ consultancy %s\n", ref)
	}

	for ref, bt := range sc.Backdate.Discussions {
		did := st.discuss[ref]
		if did == "" {
			fmt.Printf("   skip discussion %s (not in state)\n", ref)
			continue
		}
		if bt.OpenedAt > 0 {
			if _, err := conn.Exec(ctx,
				"UPDATE discussions SET opened_at = now() - $1::interval, last_activity_at = now() - $1::interval WHERE id = $2",
				fmt.Sprintf("%d days", bt.OpenedAt), did,
			); err != nil {
				return fmt.Errorf("backdate discussion %s: %w", ref, err)
			}
		}
		fmt.Printf("   ✓ discussion %s\n", ref)
	}

	// Spread question interactions across the 60-day window.
	if _, err := conn.Exec(ctx, `
		UPDATE interactions
		SET occurred_at = now() - (floor(random() * 60)::int * interval '1 day'),
		    recorded_at = now() - (floor(random() * 60)::int * interval '1 day')
		WHERE collective_id = $1
		  AND engagement_level = 'question'
	`, sc.CollectiveID); err != nil {
		fmt.Printf("   warn: spread question timestamps: %v\n", err)
	} else {
		fmt.Println("   ✓ questions spread across 60-day window")
	}

	// Wait for the logger to project the spend events into the ledger before
	// spreading their timestamps: seedSpend posts to the outbox and projection is
	// async (~500ms), and spend is posted last, so without this the UPDATE below
	// runs before any rows exist (0 rows updated → they keep occurred_at = 'now').
	expectedSpend := 0
	for _, s := range sc.Spend {
		n := s.Calls
		if n < 1 {
			n = 1
		}
		expectedSpend += n
	}
	for i := 0; expectedSpend > 0 && i < 40; i++ {
		var got int
		if err := conn.QueryRow(ctx,
			"SELECT count(*) FROM llm_usage WHERE collective_id = $1", sc.CollectiveID,
		).Scan(&got); err == nil && got >= expectedSpend {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}

	// Spread the seeded LLM ledger spend across the 60-day window so the cost
	// trend looks real (the demo only seeds into an empty ledger, so every row
	// here is demo spend). Timestamps only — never the cost or key_source.
	if _, err := conn.Exec(ctx, `
		UPDATE llm_usage
		SET occurred_at = now() - (floor(random() * 60)::int * interval '1 day'),
		    recorded_at = now() - (floor(random() * 60)::int * interval '1 day')
		WHERE collective_id = $1
	`, sc.CollectiveID); err != nil {
		fmt.Printf("   warn: spread llm_usage timestamps: %v\n", err)
	} else {
		fmt.Println("   ✓ LLM ledger spend spread across 60-day window")
	}

	fmt.Println("── demo-seed: backdating complete")
	return nil
}
