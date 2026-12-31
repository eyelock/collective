// Package projectsuggest implements FR23 (ADR-0045) — the Concierge
// recognises multi-Partner work and suggests creating a project. This is a
// READ-SIDE derivation over `interactions` — NOT a new demand_signals
// signal_type. demand_signals records UNMATCHED demand ("a gap has no
// agent", ADR-0034); FR23 is the opposite — work that DID match ≥2 Partners
// and has outgrown bilateral Q&A. The suggestion is computed on demand;
// accepting it is a client-side project-create against the registry (no new
// store, no persisted suggestion, dismissal-state deferred).
//
// Extracted ADR-0176 — the first handler-bearing domain moved under the
// proposed Deps-struct pattern: HandleProjectSuggestions is a method on Deps
// rather than *server, and Deps holds exactly the fields it needs.
package projectsuggest

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"

	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/dateparam"
)

// Collaborator is one (other-Partner, agent) the caller has engaged recently —
// the raw material for the FR23 project suggestion. It is derived purely from
// interactions (caller_partner × owner_partner), the substrate that already
// records every cross-Partner engagement (ADR-0045: FR23 is read-side, not a
// new demand_signals signal_type — demand_signals records UNMATCHED demand,
// the opposite of this).
type Collaborator struct {
	OwnerPartner  string
	OwnerUsername string
	AgentID       string
	AgentName     string
	Interactions  int64
	LastSeen      time.Time
}

// Store is the read seam for FR23 (ADR-0030/0045). Deps depends on this
// interface, not *pgxpool.Pool, so the clustering + response shaping
// (buildProjectSuggestion) is unit-testable with a fake.
type Store interface {
	// RecentCollaborators returns, for the caller, one row per (other-Partner,
	// agent) they engaged since `since`, with interaction counts — excluding the
	// caller's own agents. Capped at `limit` rows.
	RecentCollaborators(ctx context.Context, collectiveID, callerID string, since time.Time, limit int) ([]Collaborator, error)
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) RecentCollaborators(ctx context.Context, collectiveID, callerID string, since time.Time, limit int) ([]Collaborator, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT i.owner_partner::text, p.username, i.agent_id::text, i.agent_name,
		       count(*) AS interactions, max(i.occurred_at) AS last_seen
		FROM interactions i
		JOIN partners p ON p.id = i.owner_partner
		WHERE i.collective_id = $1
		  AND i.caller_partner = $2
		  AND i.owner_partner <> $2
		  AND i.occurred_at >= $3
		  AND NOT i.is_test
		GROUP BY i.owner_partner, p.username, i.agent_id, i.agent_name
		ORDER BY interactions DESC, last_seen DESC
		LIMIT $4
	`, collectiveID, callerID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Collaborator{}
	for rows.Next() {
		var c Collaborator
		if err := rows.Scan(&c.OwnerPartner, &c.OwnerUsername, &c.AgentID, &c.AgentName, &c.Interactions, &c.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type SuggestedPartner struct {
	PartnerID    string `json:"partner_id"`
	Username     string `json:"username"`
	Interactions int64  `json:"interactions"`
}

type SuggestedAgent struct {
	AgentID       string `json:"agent_id"`
	Name          string `json:"name"`
	OwnerUsername string `json:"owner_username"`
}

type ProjectSuggestion struct {
	Partners          []SuggestedPartner `json:"partners"`
	Agents            []SuggestedAgent   `json:"agents"`
	TotalInteractions int64              `json:"total_interactions"`
	Rationale         string             `json:"rationale"`
}

type ProjectSuggestionResponse struct {
	Suggested  bool               `json:"suggested"`
	Since      string             `json:"since,omitempty"`
	Suggestion *ProjectSuggestion `json:"suggestion,omitempty"`
}

// buildProjectSuggestion clusters the caller's recent collaborators into a
// single project suggestion. It fires only when the work spans at least
// minPartners distinct OTHER Partners — that is what makes it "multi-Partner"
// rather than a bilateral exchange (which questions/reviews already cover).
// Pure: the diff-coverage-relevant branch (ADR-0036).
func buildProjectSuggestion(collaborators []Collaborator, minPartners int) (*ProjectSuggestion, bool) {
	type partnerAgg struct {
		username     string
		interactions int64
	}
	partners := map[string]*partnerAgg{}
	agents := []SuggestedAgent{}
	seenAgent := map[string]bool{}
	var total int64

	for _, c := range collaborators {
		pa := partners[c.OwnerPartner]
		if pa == nil {
			pa = &partnerAgg{username: c.OwnerUsername}
			partners[c.OwnerPartner] = pa
		}
		pa.interactions += c.Interactions
		total += c.Interactions
		if !seenAgent[c.AgentID] {
			seenAgent[c.AgentID] = true
			agents = append(agents, SuggestedAgent{AgentID: c.AgentID, Name: c.AgentName, OwnerUsername: c.OwnerUsername})
		}
	}

	if len(partners) < minPartners {
		return nil, false
	}

	out := make([]SuggestedPartner, 0, len(partners))
	for id, pa := range partners {
		out = append(out, SuggestedPartner{PartnerID: id, Username: pa.username, Interactions: pa.interactions})
	}
	// Deterministic order: most-engaged first, then username for ties.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Interactions != out[j].Interactions {
			return out[i].Interactions > out[j].Interactions
		}
		return out[i].Username < out[j].Username
	})
	sort.Slice(agents, func(i, j int) bool { return agents[i].Name < agents[j].Name })

	return &ProjectSuggestion{
		Partners:          out,
		Agents:            agents,
		TotalInteractions: total,
		Rationale: fmt.Sprintf(
			"You've engaged %d other Partners' agents recently — a shared project would let them collaborate directly instead of through separate one-to-one exchanges.",
			len(partners)),
	}, true
}

// Deps holds exactly the dependencies HandleProjectSuggestions needs.
type Deps struct {
	Store       Store
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// HandleProjectSuggestions surfaces the FR23 project suggestion for the caller.
//
//	@Summary      Project collaboration suggestion
//	@Description  Returns a suggestion to create a shared project when the caller has engaged multiple Partners' agents recently (FR23, ADR-0045).
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        since  query     string  false  "Window start (YYYY-MM-DD or RFC3339, default 30 days ago)"
//	@Param        min    query     int     false  "Minimum distinct other-Partners to trigger a suggestion (default 2)"
//	@Success      200    {object}  ProjectSuggestionResponse
//	@Router       /v1/projects/suggestions [get]
func (d *Deps) HandleProjectSuggestions(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	if _, err := uuid.Parse(callerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "partner_id claim is not a valid UUID"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}

	since := time.Now().AddDate(0, 0, -30)
	if v := strings.TrimSpace(r.URL.Query().Get("since")); v != "" {
		t, err := dateparam.ParseSince(v)
		if err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "since must be YYYY-MM-DD or RFC3339"})
			return
		}
		since = t
	}

	minPartners := 2
	if v := strings.TrimSpace(r.URL.Query().Get("min")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 20 {
			minPartners = n
		}
	}

	collaborators, err := d.Store.RecentCollaborators(r.Context(), collectiveID, callerID, since, 100)
	if err != nil {
		d.Logger.Error("project suggestion query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}

	suggestion, ok := buildProjectSuggestion(collaborators, minPartners)
	httpx.RespondJSON(w, http.StatusOK, ProjectSuggestionResponse{
		Suggested:  ok,
		Since:      since.UTC().Format(time.RFC3339),
		Suggestion: suggestion,
	})
}
