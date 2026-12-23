// Bring-on-board (invitations), nominations + the invite-accept (magic-link)
// web UI — ADR-0077 (FR58/FR63/FR64/FR72). The assignment surface is gone: a
// 2-party project covers that use case (share controls live on project detail,
// the durable relationship lives in My Associates on /network).
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

// ---- Bring on board (FR64/FR72) — folded into the Network page -------------
//
// An invitation is now struck FROM a contractor card (card_id), minting a
// durable Associate on acceptance (ADR-0077 §2). The "bring on board" action
// posts here from each active card row; success re-renders Network with the
// once-shown activation link, the way the old invite flow surfaced its token.

func (s *server) handleInvitationCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	cardID := strings.TrimSpace(r.FormValue("card_id"))
	if cardID == "" {
		s.renderNetwork(w, r, sess, "Pick a card to bring on board.", "", "")
		return
	}
	body, _ := json.Marshal(map[string]string{"card_id": cardID})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(sess.Username)+"/invitations", body)
	if err != nil {
		s.renderNetwork(w, r, sess, "Couldn't reach the collective — the invitation wasn't created.", "", "")
		return
	}
	if status != http.StatusOK {
		s.renderNetwork(w, r, sess, aclErrorReason(resp, "The collective refused the invitation."), "", "")
		return
	}
	// Surface the raw token + activation link exactly once (it's never stored plain).
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(resp, &out)
	join := ""
	if out.Token != "" {
		join = s.publicBaseFor(r) + "/public?invite=" + url.QueryEscape(out.Token)
	}
	s.renderNetwork(w, r, sess, "", out.Token, join)
}

func (s *server) handleInvitationRevoke(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.proxyAndRedirect(w, r, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(sess.Username)+"/invitations/"+url.PathEscape(r.PathValue("id"))+"/revoke",
		nil, "/network")
}

// handleInvitationResend re-strikes a fresh single-use link for a card whose
// invitation is stalling (lost email, expiring soon, etc). There is no
// "resend the same token" — the raw token is never stored (#328), so this
// revokes the stale invitation and mints a new one from the same card,
// composing the two already-authorized invitation endpoints (revoke + the
// bring-on-board create used by the Cards section). No new backend
// capability, no change to who may accept — acceptance still only ever
// happens via the invitee's own magic link (ADR-0077 §2).
func (s *server) handleInvitationResend(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	cardID := strings.TrimSpace(r.FormValue("card_id"))
	if cardID == "" {
		s.renderNetwork(w, r, sess, "Couldn't resend — this invitation has no card on file.", "", "")
		return
	}
	// Best-effort revoke: if it already lapsed (expired/accepted elsewhere)
	// between page load and click, still proceed to mint a fresh one.
	_, _, _ = s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(sess.Username)+"/invitations/"+url.PathEscape(r.PathValue("id"))+"/revoke", nil)

	body, _ := json.Marshal(map[string]string{"card_id": cardID})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(sess.Username)+"/invitations", body)
	if err != nil {
		s.renderNetwork(w, r, sess, "Couldn't reach the collective — the invitation wasn't resent.", "", "")
		return
	}
	if status != http.StatusOK {
		s.renderNetwork(w, r, sess, aclErrorReason(resp, "The collective refused the resend."), "", "")
		return
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(resp, &out)
	join := ""
	if out.Token != "" {
		join = s.publicBaseFor(r) + "/public?invite=" + url.QueryEscape(out.Token)
	}
	s.renderNetwork(w, r, sess, "", out.Token, join)
}

// ---- Nominations (FR63) ----------------------------------------------------

type NominationsPage struct {
	basePage
	Nominations []map[string]any
	Forbidden   bool
	Error       string
	// ADR-0109: partner-agent → collective ownership-transfer queue, shown as a
	// sibling section on the same page. Gated independently (agent:manage_collective).
	AgentNominations []map[string]any
	AgentForbidden   bool
	AgentError       string
}

// isForbidden reports whether err is a registry/gateway 403 (svcclient.StatusError),
// so a call site can distinguish "not allowed to see this" from a real fetch
// failure and render the page's own Forbidden state instead of an error banner.
func isForbidden(err error) bool {
	var se *svcclient.StatusError
	return errors.As(err, &se) && se.Status == http.StatusForbidden
}

func (s *server) handleNominations(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := NominationsPage{basePage: basePage{Title: "Nominations", Me: sess, Section: "nominations"}}

	// Partner-membership nominations (FR63). /v1/nominations IS paginated
	// server-side (httpx.ParseLimitOffset) — registryListAll follows Link:
	// rel="next" to exhaustion so a pending queue past one page never silently
	// loses rows off the bottom (the single-fetch call this replaced did
	// exactly that with no error or indication anything was missing).
	rows, err := s.registryListAll(r.Context(), sess, "/v1/nominations?status=pending")
	switch {
	case isForbidden(err):
		page.Forbidden = true
	case err != nil:
		page.Error = "nominations fetch failed: " + err.Error()
	default:
		page.Nominations = rows
	}

	// Agent ownership-transfer nominations (ADR-0109) — same fix, same reason:
	// /v1/ownership-transfers is paginated server-side too.
	aRows, aErr := s.registryListAll(r.Context(), sess, "/v1/ownership-transfers?status=pending")
	switch {
	case isForbidden(aErr):
		page.AgentForbidden = true
	case aErr != nil:
		page.AgentError = "agent nominations fetch failed: " + aErr.Error()
	default:
		page.AgentNominations = aRows
	}

	s.render(w, "nominations.html", page)
}

// handleNominate is posted from the network page (nominate an Associate).
func (s *server) handleNominate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	body, _ := json.Marshal(map[string]string{
		"username":  strings.TrimSpace(r.FormValue("username")),
		"rationale": r.FormValue("rationale"),
	})
	s.proxyAndRedirect(w, r, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(sess.Username)+"/nominations", body, returnTo(r, "/network?notice=Nomination+filed."))
}

func (s *server) handleNominationApprove(w http.ResponseWriter, r *http.Request) {
	s.proxyAndRedirect(w, r, http.MethodPost,
		"/v1/nominations/"+url.PathEscape(r.PathValue("id"))+"/approve", nil, "/nominations")
}

func (s *server) handleNominationDecline(w http.ResponseWriter, r *http.Request) {
	s.proxyAndRedirect(w, r, http.MethodPost,
		"/v1/nominations/"+url.PathEscape(r.PathValue("id"))+"/decline", nil, "/nominations")
}

// ---- Agent ownership-transfer nominations (ADR-0109) -----------------------

// handleAgentNominate is posted from the owner's agent-detail Promote tab. The
// "kind" radio maps to is_template: singleton (false) vs per-partner template (true).
func (s *server) handleAgentNominate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	_ = r.ParseForm()
	body, _ := json.Marshal(map[string]any{
		"is_template": r.FormValue("kind") == "template",
		"rationale":   r.FormValue("rationale"),
		// Owner's explicit acknowledgement that promoting a private agent is a step
		// toward exposing it (#257). The checkbox only renders for private agents;
		// the registry enforces it regardless.
		"confirm_expose": r.FormValue("confirm_expose") != "",
	})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+url.PathEscape(agentID)+"/ownership-transfers", body)
	if err != nil {
		http.Error(w, "couldn't reach the registry — your nomination wasn't filed", http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, aclErrorReason(resp, "the collective refused the nomination"), status)
		return
	}
	// No flash needed — the agent page shows a persistent "nominated, pending
	// review" alert off .PendingNomination (ADR-0109).
	http.Redirect(w, r, "/workspace/agents/"+url.PathEscape(agentID), http.StatusSeeOther)
}

func (s *server) handleAgentNominationApprove(w http.ResponseWriter, r *http.Request) {
	s.proxyAndRedirect(w, r, http.MethodPost,
		"/v1/ownership-transfers/"+url.PathEscape(r.PathValue("id"))+"/approve", nil, "/nominations")
}

func (s *server) handleAgentNominationDecline(w http.ResponseWriter, r *http.Request) {
	s.proxyAndRedirect(w, r, http.MethodPost,
		"/v1/ownership-transfers/"+url.PathEscape(r.PathValue("id"))+"/decline", nil, "/nominations")
}

// ---- Invite accept (magic link, FR58/FR72) ---------------------------------

// GET /join?token= — back-compat. Older invite links pointed here; activation
// now happens on the public showcase (ADR-0069), so redirect there.
func (s *server) handleJoin(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	http.Redirect(w, r, "/public?invite="+url.QueryEscape(token), http.StatusSeeOther)
}
