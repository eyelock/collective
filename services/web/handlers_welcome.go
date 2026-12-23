// Wave 3 C8 — guided onboarding entry point.
//
//	GET  /welcome              landing page for new Partners
//	POST /welcome/ask          fire one question to the onboarding-guide,
//	                           swap the response into the page via htmx
//
// The root handler (`GET /`) is extended: if a Partner's onboarding
// progress is < 3, they land on /welcome; otherwise the existing
// workspace overview.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

type WelcomePage struct {
	basePage
	Progress      int
	HasWorkspace  bool
	HasAgent      bool
	HasPublish    bool
	GuideResponse string
	GuideQuestion string
	Error         string
	// FR54: adaptive path
	Track string // "technical", "non-technical", or "" (not yet chosen)
	// FR56: live permission demo
	JokeAccessible bool
}

// handleWelcome renders the onboarding landing page.
func (s *server) handleWelcome(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := s.welcomePage(r, sess)
	s.render(w, "welcome.html", page)
}

// handleWelcomeTrack saves the partner's onboarding track (FR54) and redirects
// back to /welcome so the page re-renders with track-appropriate copy.
func (s *server) handleWelcomeTrack(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	track := r.FormValue("track")
	if track == "technical" || track == "non-technical" {
		body, _ := json.Marshal(map[string]string{"track": track})
		_, _, _ = s.registry.Call(r.Context(), http.MethodPatch,
			"/v1/partners/"+url.PathEscape(sess.Username)+"/onboarding", body,
			svcclient.Identity{Bearer: sess.AccessToken})
	}
	http.Redirect(w, r, "/welcome", http.StatusSeeOther)
}

// handleWelcomeAsk is the htmx target for "Ask the guide". POSTs a
// question at the onboarding-guide agent via the gateway and swaps the
// response area inline.
func (s *server) handleWelcomeAsk(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	question := strings.TrimSpace(r.FormValue("question"))
	if question == "" {
		question = "what's next?"
	}

	page := s.welcomePage(r, sess)
	page.GuideQuestion = question

	// ADR-0094 made the onboarding-guide collective-owned, so its id differs per
	// collective — resolve it by name, never a fixed UUID (#222).
	agentID := s.collectiveAgentID(r.Context(), sess, "onboarding-guide")
	if agentID == "" {
		page.Error = "The onboarding guide isn't available in this collective yet."
		s.renderFragment(w, "welcome_guide_response", page)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id": agentID,
		"payload":  map[string]string{"query": question, "question": question},
	})

	respBody, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	if err != nil {
		page.Error = "could not reach the onboarding guide: " + err.Error()
		s.renderFragment(w, "welcome_guide_response", page)
		return
	}
	if status != http.StatusOK {
		page.Error = fmt.Sprintf("guide returned status %d: %s", status, string(respBody))
		s.renderFragment(w, "welcome_guide_response", page)
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(respBody, &parsed)
	if result, ok := parsed["result"].(map[string]any); ok {
		// The agent's response_field is "guidance"; fall back to any string field.
		if g, ok := result["guidance"].(string); ok {
			page.GuideResponse = g
		} else {
			for _, v := range result {
				if s, ok := v.(string); ok && s != "" {
					page.GuideResponse = s
					break
				}
			}
		}
	}
	if page.GuideResponse == "" {
		page.GuideResponse = "(no response from guide — try again, or check the gateway is up)"
	}
	s.renderFragment(w, "welcome_guide_response", page)
}

// welcomePage assembles progress + base fields without firing the guide.
func (s *server) welcomePage(r *http.Request, sess *session) WelcomePage {
	page := WelcomePage{
		basePage: basePage{Title: "Welcome", Me: sess, Section: "welcome"},
	}
	// Progress derived from registry queries — same shape as the gateway
	// computes server-side, just over HTTP.
	if ws, err := s.registryGetJSON(r.Context(), sess,
		"/v1/workspaces/"+url.PathEscape(sess.Username)); err == nil && ws["workspace_id"] != nil {
		page.HasWorkspace = true
	}
	if agents, err := s.registryGetJSON(r.Context(), sess,
		"/v1/workspaces/"+url.PathEscape(sess.Username)+"/agents"); err == nil {
		if list, ok := agents["agents"].([]any); ok && len(list) > 0 {
			page.HasAgent = true
		}
	}
	// "Has publish" — check the collective marketplace; filter to this Partner.
	if mp, err := s.registryGetJSON(r.Context(), sess,
		"/v1/partners/"+url.PathEscape(sess.Username)+"/marketplace.json"); err == nil {
		if list, ok := mp["plugins"].([]any); ok && len(list) > 0 {
			page.HasPublish = true
		}
	}
	switch {
	case page.HasPublish:
		page.Progress = 3
	case page.HasAgent:
		page.Progress = 2
	case page.HasWorkspace:
		page.Progress = 1
	default:
		page.Progress = 0
	}

	// FR54: fetch the partner's chosen onboarding track.
	if resp, err := s.registryGetJSON(r.Context(), sess,
		"/v1/partners/"+url.PathEscape(sess.Username)+"/onboarding"); err == nil {
		if t, ok := resp["onboarding_track"].(string); ok {
			page.Track = t
		}
	}

	// FR56: live permission demo — can the Partner reach the open demo agent?
	// tell-me-a-joke is a collective template (open=full); resolve it by name,
	// since its id is not the c0 fixed one off-c0 (#222).
	if jokeID := s.collectiveAgentID(r.Context(), sess, "tell-me-a-joke"); jokeID != "" {
		if resp, err := s.registryGetJSON(r.Context(), sess,
			"/v1/agents/"+jokeID+"/access"); err == nil {
			if access, ok := resp["access"].(map[string]any); ok {
				if allowed, ok := access["allowed"].(bool); ok {
					page.JokeAccessible = allowed
				}
			}
		}
	}

	return page
}
