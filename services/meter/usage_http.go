// HTTP handlers for GET /v1/usage and GET /v1/analytics/agents. The queries sit
// behind usageStore so the scoping and dispatch are unit-tested without a DB.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/svcclient"
	"github.com/eyelock/collective/libs/usagequery"
)

// usageStore is the data-access seam for the usage and analytics reads. Every
// method takes the viewer, so no read can leave out who is asking.
type usageStore interface {
	Usage(ctx context.Context, collectiveID string, v viewer, q map[string][]string) ([]usageRow, error)
	GroupedUsage(ctx context.Context, collectiveID string, v viewer, q map[string][]string) ([]groupedRow, string, error)
	AgentAnalytics(ctx context.Context, collectiveID string, v viewer, q map[string][]string) ([]agentAnalytics, error)
}

type usageAPI struct {
	store       usageStore
	registry    svcclient.Caller
	collectives collectiveResolver
	logger      *slog.Logger
}

// scope resolves the collective and the viewer. It writes the error response
// itself and reports false. A failed admin check is a 502, never a guess.
func (a usageAPI) scope(w http.ResponseWriter, r *http.Request) (string, viewer, bool) {
	cid, err := a.collectives.resolve(r.Context(), collectiveSlugFromContext(r.Context()))
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id: " + err.Error()})
		return "", viewer{}, false
	}
	v := viewer{partnerID: callerFromContext(r.Context())}
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	v.admin, err = checkPermission(r.Context(), a.registry, bearer, v.partnerID, cid, "collective:admin")
	if err != nil {
		a.logger.Error("usage authz check failed", "err", err)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "authorization check failed"})
		return "", viewer{}, false
	}
	return cid, v, true
}

// usage serves GET /v1/usage in its granular, grouped and CSV forms.
func (a usageAPI) usage(w http.ResponseWriter, r *http.Request) {
	cid, v, ok := a.scope(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	format := first(q, usagequery.Format)

	// Grouped path
	if first(q, usagequery.GroupBy) != "" {
		grouped, gb, err := a.store.GroupedUsage(r.Context(), cid, v, q)
		if err != nil {
			a.logger.Error("grouped usage query failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": err.Error()})
			return
		}
		if gb == "" {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "unknown group_by: must be one of agent|caller|owner|day|week|month|status|collective"})
			return
		}
		if format == "csv" {
			writeCSV(w, nil, grouped, gb)
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"group_by": gb, "results": grouped})
		return
	}

	// Granular path. buildUsageQuery fetches limit+1 for has_more.
	limit := 50
	if s := first(q, "limit"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	offset := 0
	if s := first(q, "offset"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			offset = n
		}
	}
	rows, err := a.store.Usage(r.Context(), cid, v, q)
	if err != nil {
		a.logger.Error("usage query failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": err.Error()})
		return
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	if format == "csv" {
		writeCSV(w, rows, nil, "")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"results": rows, "limit": limit, "offset": offset, "has_more": hasMore})
}

// agents serves GET /v1/analytics/agents (FR73).
func (a usageAPI) agents(w http.ResponseWriter, r *http.Request) {
	cid, v, ok := a.scope(w, r)
	if !ok {
		return
	}
	agents, err := a.store.AgentAnalytics(r.Context(), cid, v, r.URL.Query())
	if err != nil {
		a.logger.Error("agent analytics query failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": err.Error()})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

// pgxUsageStore is the Postgres-backed usageStore.
type pgxUsageStore struct{ pool *pgxpool.Pool }

func (s pgxUsageStore) Usage(ctx context.Context, collectiveID string, v viewer, q map[string][]string) ([]usageRow, error) {
	return queryUsage(ctx, s.pool, collectiveID, v, q)
}

func (s pgxUsageStore) GroupedUsage(ctx context.Context, collectiveID string, v viewer, q map[string][]string) ([]groupedRow, string, error) {
	return queryGroupedUsage(ctx, s.pool, collectiveID, v, q)
}

func (s pgxUsageStore) AgentAnalytics(ctx context.Context, collectiveID string, v viewer, q map[string][]string) ([]agentAnalytics, error) {
	return queryAgentAnalytics(ctx, s.pool, collectiveID, v, q)
}
