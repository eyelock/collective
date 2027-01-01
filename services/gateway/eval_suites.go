// The list of suites a member may run (ADR-0156, ADR-0177): the skills and
// agents that have evals and whose evals the caller may run.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

const (
	suiteSkill = "skill"
	suiteAgent = "agent"

	// suiteBatch is how many suites are read at a time while filling a page.
	suiteBatch = 100
)

// suiteKey is where a suite stands in the list: by name, then kind, then id.
type suiteKey struct {
	Name string `json:"n"` // lower case, as the store sorts it
	Kind string `json:"k"`
	ID   string `json:"i"`
}

// evalSuiteRow is one skill or agent that has a suite, before the caller's
// right to run it is checked.
type evalSuiteRow struct {
	key suiteKey
	// workspaceID is the skill's; empty for an agent.
	workspaceID string
	item        evalSuiteItem
}

// evalSuiteItem is one row of the list.
type evalSuiteItem struct {
	Kind    string        `json:"kind"` // skill | agent
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Cases   int           `json:"cases"`
	LastRun *suiteLastRun `json:"last_run,omitempty"`
}

// suiteLastRun is the newest run of a suite.
type suiteLastRun struct {
	RunID string `json:"run_id"`
	// Tier is a skill run's; empty for an agent.
	Tier      string `json:"tier,omitempty"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

// evalSuiteStore reads the collective's suites in list order, those after a key.
type evalSuiteStore interface {
	ListEvalSuites(ctx context.Context, collectiveID string, after suiteKey, limit int) ([]evalSuiteRow, error)
}

func (k suiteKey) cursor() string {
	b, _ := json.Marshal(k)
	return base64.RawURLEncoding.EncodeToString(b)
}

// parseSuiteCursor reads ?after=; "" is the first page.
func parseSuiteCursor(s string) (suiteKey, bool) {
	var k suiteKey
	if s == "" {
		return k, true
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &k) != nil {
		return suiteKey{}, false
	}
	return k, true
}

// handleListEvalSuites lists the skills and agents whose evals the caller may
// run: a skill they can write to, an agent they can edit.
//
//	@Summary      List the eval suites you may run
//	@Description  The skills and agents that have evals and whose evals the caller may run, by name, each with its newest run. Paginated with limit and after, and a Link header (ADR-0139).
//	@Tags         evals
//	@Produce      json
//	@Security     BearerAuth
//	@Param        limit  query  int     false  "page size, default 50, max 100"
//	@Param        after  query  string  false  "cursor from the previous page's Link header"
//	@Router       /v1/evals/suites [get]
func (s *server) handleListEvalSuites(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	after, ok := parseSuiteCursor(r.URL.Query().Get("after"))
	if !ok {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid after cursor"})
		return
	}
	limit, _ := httpx.ParseLimitOffset(r)

	mayRun := s.suiteGate(r.Context(), collectiveID)
	// One more than the page, to know whether there is a next one.
	var page []evalSuiteRow
	for len(page) <= limit {
		rows, err := s.evalSuites.ListEvalSuites(r.Context(), collectiveID, after, suiteBatch)
		if err != nil {
			s.logger.Error("eval suites: list failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not list eval suites"})
			return
		}
		for _, row := range rows {
			after = row.key
			allowed, err := mayRun(&row)
			if err != nil {
				s.logger.Error("eval suites: permission check failed", "err", err, "kind", row.key.Kind, "id", row.key.ID)
				httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
				return
			}
			if !allowed {
				continue
			}
			if page = append(page, row); len(page) > limit {
				break
			}
		}
		if len(rows) < suiteBatch {
			break
		}
	}

	if len(page) > limit {
		page = page[:limit]
		httpx.SetNextLink(w, "/v1/evals/suites", url.Values{
			"limit": {strconv.Itoa(limit)}, "after": {page[limit-1].key.cursor()},
		})
	}
	items := make([]evalSuiteItem, 0, len(page))
	for _, row := range page {
		items = append(items, row.item)
	}
	httpx.RespondJSON(w, http.StatusOK, items)
}

// suiteGate says whether the caller may run a suite, with the same rules as the
// run routes. A workspace is checked once a request.
func (s *server) suiteGate(ctx context.Context, collectiveID string) func(*evalSuiteRow) (bool, error) {
	workspaces := map[string]bool{}
	slug, callerID := authctx.CollectiveSlug(ctx), authctx.PartnerID(ctx)
	return func(row *evalSuiteRow) (bool, error) {
		if row.key.Kind == suiteAgent {
			ar, err := s.agentEditors.ResolveEditor(ctx, slug, row.key.ID, callerID)
			if errors.Is(err, errAgentNotFound) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return ar.Manages, nil
		}
		if allowed, seen := workspaces[row.workspaceID]; seen {
			return allowed, nil
		}
		allowed, err := s.hasSkillAccess(ctx, row.workspaceID, collectiveID, skillWriteAccess)
		if err != nil {
			return false, err
		}
		workspaces[row.workspaceID] = allowed
		return allowed, nil
	}
}
