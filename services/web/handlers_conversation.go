// ADR-0078 — the stitched conversation page. The turns of one drawer/front-door
// conversation are separate asks (lens-at-read, not thread-at-write); this page
// reassembles them into one readable thread.
//
//	GET /collab/conversation/{id}   the conversation's asks in order (requireAuth)
//
// Party-guarded by the gateway: GET /v1/conversations/{id} returns the turns only
// to a party (caller or owner of a turn) and 404s a non-party (NFR10 deny-as-
// absent), so a non-party renders the same graceful "unavailable" page as a
// missing conversation — no existence leak. The conversation UUID never reaches
// the user: the page title is the first turn's question (collab.go's no-UUID rule).
package main

import (
	"context"
	"net/http"
	"net/url"
)

// handleConversation renders the stitched conversation thread. It reuses the
// Screen-3 collab.html template (the same ConvLine rendering the ask detail uses),
// so a conversation looks like the asks it groups — just all of them, in order.
func (s *server) handleConversation(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")

	detail, notes := s.conversationDetail(r.Context(), sess, id)
	s.markSubjectSeen(r.Context(), sess, id)
	title := detail.Title
	if title == "" {
		title = "Conversation"
	}
	s.render(w, "collab.html", CollabDetailPage{
		basePage: basePage{Title: title, Me: sess, Section: "home"},
		Detail:   detail,
		Notes:    notes,
	})
}

// conversationDetail assembles the stitched thread (ADR-0078). Best-effort, never
// errors: a failed/denied gateway read degrades to a graceful header + note (a
// non-party 404s and lands here too — same as missing, no existence leak). Each
// turn contributes the asker's question then the agent's answer — both BY NAME,
// the answer attributed to the agent (the AI disclosure), mirroring askDetail.
func (s *server) conversationDetail(ctx context.Context, sess *session, conversationID string) (CollabDetail, []string) {
	d := CollabDetail{ID: "conv:" + conversationID, Kind: "ask", Depth: "conversation", Title: "Conversation"}

	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/conversations/"+url.PathEscape(conversationID))
	if err != nil {
		return d, []string{"This conversation is unavailable right now."}
	}

	turns := listFromMap(resp, "turns")
	if len(turns) == 0 {
		return d, []string{"This conversation has no turns yet."}
	}

	// One id→name resolver, so every party/agent is a NAME, never a UUID.
	res := s.newResolver(ctx, sess)

	// Title is the FIRST turn's question (the gateway returns oldest-first and
	// echoes it as "title"); never the conversation UUID.
	d.Title = firstNonEmpty(truncateTitle(str(resp["title"]), 80), truncateTitle(str(turns[0]["question"]), 80), "Conversation")

	// Parties + counterparty: a conversation is one (asker, owner) pair across its
	// turns, so the first turn names them. Parties shows the AGENT that answered,
	// not the human owner — the owner never personally took part (every turn
	// below is attributed to the agent); the owner only surfaces as a
	// "(your agent)" suffix, and only to the owner themselves. State is the
	// latest turn's status.
	first := turns[0]
	asker := firstNonEmpty(str(first["asker_username"]), res.person(str(first["asker_partner"]), ""))
	owner := firstNonEmpty(str(first["owner_username"]), res.person(str(first["owner_partner"]), ""))
	agentName := firstNonEmpty(str(first["agent_name"]), res.agent(str(first["agent_id"]), ""))
	ownerPartner := str(first["owner_partner"])
	iAmOwner := ownerPartner != "" && sess != nil && ownerPartner == sess.PartnerID
	counterparty := firstNonEmpty(agentName, owner)
	if agentName != "" && iAmOwner {
		counterparty += " (your agent)"
	}
	d.Parties = partiesLine(asker, counterparty)
	d.State = firstNonEmpty(str(turns[len(turns)-1]["status"]), "answered")
	d.ReplyNote = "This is an agent conversation — each turn was answered by the agent from its configured skills."

	for _, t := range turns {
		when := str(t["occurred_at"])
		question := str(t["question"])
		answer := str(t["answer"])
		agentName := firstNonEmpty(str(t["agent_name"]), res.agent(str(t["agent_id"]), ""))
		turnAsker := firstNonEmpty(str(t["asker_username"]), res.person(str(t["asker_partner"]), ""), "you")
		if question != "" {
			d.Conversation = append(d.Conversation, ConvLine{Author: turnAsker, Body: question, When: when})
		}
		if answer != "" {
			d.Conversation = append(d.Conversation, ConvLine{Author: firstNonEmpty(agentName, "an agent") + " (agent)", Body: answer, When: when})
		}
	}

	// Store section (ADR-0079). A conversation is a lens over its turns, each an
	// ask (a collaboration keyed by its interaction id). Aggregate the party-
	// visible store payload across every turn so a store bound to any turn shows
	// here. Binding controls (owner only) key on the LATEST turn's id — the live
	// edge of the conversation; per-turn binding still lives on each ask detail.
	d.Store = s.conversationStorePayload(ctx, sess, turns)
	if iAmOwner {
		if latest := str(turns[len(turns)-1]["id"]); latest != "" {
			d.StoreBind = s.myStoreBindControls(ctx, sess, "collaboration", latest)
		}
	}

	return d, nil
}

// conversationStorePayload aggregates the store payload across a conversation's
// turns (each an interaction id). De-dupes stores by name; merges referenced
// items. Best-effort — a denied turn read contributes nothing.
func (s *server) conversationStorePayload(ctx context.Context, sess *session, turns []map[string]any) *StorePayload {
	agg := &StorePayload{}
	seenStore := map[string]bool{}
	for _, t := range turns {
		id := str(t["id"])
		if id == "" {
			continue
		}
		p := s.contextStorePayload(ctx, sess, "collaboration", id)
		if p == nil {
			continue
		}
		for _, st := range p.Stores {
			if seenStore[st.Name] {
				continue
			}
			seenStore[st.Name] = true
			agg.Stores = append(agg.Stores, st)
		}
		agg.Items = append(agg.Items, p.Items...)
	}
	if !agg.HasStore() {
		return nil
	}
	return agg
}
