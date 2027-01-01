// The stored eval suite of an agent (ADR-0177 §3): one per agent, in the
// evals.json format skills use. Anything that adds a case (an editor's save, or
// later a case saved from a test of the agent, ADR-0193) reads the suite,
// changes the document and saves it from the revision it read.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// maxAgentEvalCases keeps one run inside the worker's ten minutes.
const maxAgentEvalCases = 20

// agentEvalSuite is a stored suite. Revision counts its saves, from 1.
type agentEvalSuite struct {
	Evals    json.RawMessage
	Revision int
}

// agentEvalSuiteView is what GET returns. Evals is null and Revision 0 when
// nothing is stored; Example is then the suite shipped under the agent's name, if
// there is one. Nothing is stored until an editor saves.
type agentEvalSuiteView struct {
	Evals    json.RawMessage `json:"evals"`
	Revision int             `json:"revision"`
	Example  *evals.EvalsDoc `json:"example,omitempty"`
	MaxCases int             `json:"max_cases"`
	// Access says whether other members can ask the agent today: "everyone",
	// "named_members" or "nobody" (ADR-0177 §4). It is no part of any grade.
	Access string `json:"access,omitempty"`
}

// handleGetAgentEvals reads the agent's eval suite.
//
// GET /v1/agents/{id}/evals
func (s *server) handleGetAgentEvals(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.requireAgentEditor(w, r)
	if !ok {
		return
	}
	suite, found, err := s.agentEvals.GetAgentEvalSuite(r.Context(), sc.AgentID, sc.CollectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load evals"})
		return
	}
	view := agentEvalSuiteView{Evals: suite.Evals, Revision: suite.Revision, MaxCases: maxAgentEvalCases, Access: sc.MemberAccess}
	if !found {
		if doc, ok := s.agentEvalFixtures.Load(sc.Agent.Name); ok {
			view.Example = &doc
		}
	}
	httpx.RespondJSON(w, http.StatusOK, view)
}

// handlePutAgentEvals validates and saves the agent's eval suite. The body names
// the revision the editor started from (0 when none was stored); a suite saved
// since then answers 409 and keeps what it holds.
//
// PUT /v1/agents/{id}/evals
func (s *server) handlePutAgentEvals(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.requireAgentEditor(w, r)
	if !ok {
		return
	}
	var body struct {
		Evals    json.RawMessage `json:"evals"`
		Revision *int            `json:"revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Evals) == 0 || body.Revision == nil || *body.Revision < 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "request body needs an 'evals' document and the 'revision' it started from"})
		return
	}
	doc, cerrs, err := evals.ValidateEvals(body.Evals)
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if len(cerrs) > 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]any{"error": "some cases are invalid", "case_errors": cerrs})
		return
	}
	if len(doc.Evals) > maxAgentEvalCases {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("a suite holds at most %d cases; this one has %d", maxAgentEvalCases, len(doc.Evals))})
		return
	}
	// Re-marshal the validated doc so what we store is canonical.
	canonical, _ := json.Marshal(doc)
	revision, saved, err := s.agentEvals.SaveAgentEvalSuite(r.Context(), sc.AgentID, sc.CollectiveID, canonical, *body.Revision)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save evals"})
		return
	}
	if !saved {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": "the suite changed since that revision; read it again, then save"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"status": "saved", "revision": revision, "case_count": len(doc.Evals)})
}
