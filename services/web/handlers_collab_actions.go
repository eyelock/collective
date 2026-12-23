// Collaboration actions (ADR-0073 Pass B) — the WRITE side of Screen 3. The
// opened collaboration's reply box and header dials post here; both dispatch on
// the internal source prefix (recovered from the readable {kind} path segment
// via collab.go's kindToPrefix) to the right backend endpoint, then redirect
// back to the readable /collab/{kind}/{id} URL so the page re-renders with the
// new turn / status.
//
//	POST /collab/{kind}/{id}/reply    add a turn/comment/message to the conversation
//	POST /collab/{kind}/{id}/action   advance/resolve the collaboration (status,
//	                                   promote, close, resolve, accept, decline)
//
// All writes funnel to the existing gateway endpoints — no new backend state.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// collabBackURL is the readable /collab/{kind}/{id} URL a write redirects back
// to. The kind word is taken straight from the request path so it round-trips
// even for an unknown kind (where the prefix lookup would fail).
func collabBackURL(kind, rawID string) string {
	return "/collab/" + url.PathEscape(kind) + "/" + url.PathEscape(rawID)
}

// handleCollabReply posts a reply to the opened collaboration, kind-aware by the
// {kind} path segment (mapped to the internal source prefix). After posting it
// redirects back to /collab/{kind}/{id} so the page re-renders with the new
// turn. Questions are answered by the agent, not the owner, so question replies
// are not accepted here (the form shows a labelled note instead) — guarded with
// a friendly redirect.
func (s *server) handleCollabReply(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	kind := r.PathValue("kind")
	raw := r.PathValue("id")
	back := collabBackURL(kind, raw)
	prefix := kindToPrefix[kind]
	if prefix == "" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(r.FormValue("text"))
	if text == "" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	switch prefix {
	case "tkt":
		body, _ := json.Marshal(map[string]string{"text": text})
		_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost,
			"/v1/tickets/"+url.PathEscape(raw)+"/comments", body)
	case "disc":
		body, _ := json.Marshal(map[string]string{"text": text})
		_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost,
			"/v1/discussions/"+url.PathEscape(raw)+"/messages", body)
	case "rev":
		// Review reply needs the agent_id off the thread (mirrors handleReviewReply).
		agentID := ""
		if thread, err := s.gatewayGetJSON(r.Context(), sess, "/v1/reviews/"+url.PathEscape(raw)); err == nil {
			agentID = str(thread["agent_id"])
		}
		body, _ := json.Marshal(map[string]any{
			"agent_id":         agentID,
			"engagement_level": "review",
			"payload":          map[string]any{"thread_id": raw, "text": text},
		})
		_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	case "con":
		// Consultancy reply needs the agent_id off the engagement (mirrors
		// handleConsultancyReply).
		agentID := ""
		if eng, err := s.gatewayGetJSON(r.Context(), sess, "/v1/consultancies/"+url.PathEscape(raw)); err == nil {
			agentID = str(eng["agent_id"])
		}
		body, _ := json.Marshal(map[string]any{
			"agent_id":         agentID,
			"engagement_level": "consultancy",
			"payload":          map[string]any{"engagement_id": raw, "text": text},
		})
		_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	default:
		// q: (answered by the agent) and proj: (no single thread) have no reply
		// path here — fall through to a plain redirect.
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handleCollabAction advances or resolves the opened collaboration. The {kind}
// path segment selects the family (mapped to the internal source prefix); the
// "action" form field selects the verb within it:
//
//	task:        status (todo|in_progress|blocked|done) · promote · close
//	review:      resolve
//	consultancy: accept · decline · resolve
//
// Each verb maps to its existing gateway endpoint. Always redirects back to the
// collaboration so the header dials reflect the new state.
func (s *server) handleCollabAction(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	kind := r.PathValue("kind")
	raw := r.PathValue("id")
	back := collabBackURL(kind, raw)
	prefix := kindToPrefix[kind]
	if prefix == "" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	action := strings.TrimSpace(r.FormValue("action"))

	switch prefix {
	case "tkt":
		switch action {
		case "status":
			status := strings.TrimSpace(r.FormValue("status"))
			if !validTicketStatus(status) {
				http.Redirect(w, r, back, http.StatusSeeOther)
				return
			}
			body, _ := json.Marshal(map[string]string{"status": status})
			_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPatch,
				"/v1/tickets/"+url.PathEscape(raw), body)
		case "promote":
			_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost,
				"/v1/tickets/"+url.PathEscape(raw)+"/promote", nil)
		case "close":
			body, _ := json.Marshal(map[string]string{"resolution": strings.TrimSpace(r.FormValue("resolution"))})
			_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost,
				"/v1/tickets/"+url.PathEscape(raw)+"/close", body)
		}
	case "rev":
		if action == "resolve" {
			_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost,
				"/v1/reviews/"+url.PathEscape(raw)+"/resolve", nil)
		}
	case "con":
		switch action {
		case "accept", "decline", "resolve":
			_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost,
				"/v1/consultancies/"+url.PathEscape(raw)+"/"+action, nil)
		}
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handleCollabAddTask spawns a task linked to the opened collaboration (ADR-0073).
// Only the conversational kinds that carry a Tasks section accept it — review /
// consultancy / discussion (matching CollabDetail.CanAddTask + the gateway
// source_kind vocab). The task is a gateway ticket (POST /v1/tickets) created
// with source_kind/source_id set, so it shows up in THIS collaboration's Tasks
// list. Redirects back to the collaboration.
func (s *server) handleCollabAddTask(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	kind := r.PathValue("kind")
	raw := r.PathValue("id")
	back := collabBackURL(kind, raw)
	switch kind {
	case "review", "consultancy", "discussion":
	default:
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	body := strings.TrimSpace(r.FormValue("body"))
	if title == "" || body == "" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	payload := map[string]string{
		"title":       title,
		"body":        body,
		"source_kind": kind,
		"source_id":   raw,
	}
	// Optional assignee, name-picked as "partner:<id>" or "agent:<id>" (no UUIDs
	// in the UI — the select carries the id, the label is the name).
	if a := strings.TrimSpace(r.FormValue("assignee")); a != "" {
		if k, id, ok := strings.Cut(a, ":"); ok && id != "" {
			switch k {
			case "partner":
				payload["assignee_partner"] = id
			case "agent":
				payload["assignee_agent"] = id
			}
		}
	}
	reqBody, _ := json.Marshal(payload)
	_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/tickets", reqBody)
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handleQuestionAnswer is the target Partner answering a question from the collab
// detail (D1). A question is asked of an agent at the `question` engagement level
// but answered by the TARGET Partner; the gateway's POST /v1/questions/{id}/answers
// records it (and 403s a non-target). The web form carries {answer}; the question
// id comes from the path on both sides, then we redirect back to
// /collab/question/{id} so the page shows the answer in the conversation.
//
//	POST /collab/question/{id}/answer   {answer} → gateway /v1/questions/{id}/answers
func (s *server) handleQuestionAnswer(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	raw := r.PathValue("id")
	back := collabBackURL("question", raw)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	answer := strings.TrimSpace(r.FormValue("answer"))
	if answer == "" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	body, _ := json.Marshal(map[string]string{"answer": answer})
	_, _, _ = s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/questions/"+url.PathEscape(raw)+"/answers", body)
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handleAskHandoff is the agent→human handoff (ADR-0074 slice 2). The asker, on
// reading their agent answer and not being sure, "continues this with <owner>":
// it opens a REVIEW on the same agent, linked back to the ask (source_kind=ask),
// pre-seeding the opening turn with the quoted Q→A plus the asker's new message.
// The gateway verifies the caller IS the ask's asker and records the handoff
// transition in the same flow; here we just compose the opening turn and post
// it, then redirect into the new review's collab detail.
//
//	POST /collab/ask/{id}/handoff   {message} → opens the review → /collab/review/{thread}
func (s *server) handleAskHandoff(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	raw := r.PathValue("id")
	back := collabBackURL("ask", raw)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	// Load the ask so we can quote the Q→A into the opening turn and find the
	// agent to open the review on. The gateway 404s a non-party, so a failed read
	// just bounces back to the ask (no review opened).
	ask, err := s.gatewayGetJSON(r.Context(), sess, "/v1/interactions/"+url.PathEscape(raw))
	if err != nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	agentID := str(ask["agent_id"])
	if agentID == "" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	message := strings.TrimSpace(r.FormValue("message"))
	opening := handoffOpeningTurn(str(ask["question"]), str(ask["answer"]), str(ask["agent_name"]), message)
	topic := handoffTopic(str(ask["question"]))

	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": "review",
		"payload": map[string]any{
			"topic":       topic,
			"text":        opening,
			"source_kind": "ask",
			"source_id":   raw,
		},
	})
	respRaw, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	if err != nil || status != http.StatusOK {
		// Couldn't open the review — bounce back to the ask rather than a 500.
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(respRaw, &parsed)
	if tid := str(parsed["thread_id"]); tid != "" {
		http.Redirect(w, r, collabHref("rev", tid), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handoffOpeningTurn composes the review's opening turn: the original exchange
// quoted as markdown (so the human owner has the context their agent gave), then
// the asker's new message. Either part may be empty (a bare handoff still seeds
// the quoted exchange). Pure.
func handoffOpeningTurn(question, answer, agentName, message string) string {
	var b strings.Builder
	if question != "" {
		b.WriteString("> ")
		b.WriteString(question)
		b.WriteString("\n")
	}
	if answer != "" {
		who := firstNonEmpty(agentName, "the agent")
		b.WriteString("> ")
		b.WriteString(who)
		b.WriteString("'s answer: ")
		b.WriteString(answer)
		b.WriteString("\n")
	}
	if message != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(message)
	}
	if b.Len() == 0 {
		// Never open with an empty body — the gateway requires non-empty text.
		return "Continuing this with you."
	}
	return b.String()
}

// handoffTopic derives the review topic from the ask's question (truncated), so
// the new thread is recognisable without asking the user to retype a title.
func handoffTopic(question string) string {
	t := truncateTitle(question, 80)
	if t == "" {
		return "Continuing an ask"
	}
	return t
}

// validTicketStatus is the allow-list for the task status dial (ADR-0072 vocab).
func validTicketStatus(s string) bool {
	switch s {
	case "todo", "in_progress", "blocked", "done":
		return true
	default:
		return false
	}
}
