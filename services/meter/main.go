// Meter — projects per-(caller, agent, day, status) usage counts from the
// interactions table. Logger turns outbox events into interactions; meter
// turns interactions into rolled-up aggregates. Phase 1 grain is per-day;
// other rollups (per-collective, per-engagement-level, per-skill) layer in
// later from the same source.
//
// Endpoints:
//
//	GET /health
//	GET /v1/usage[?partner=<uuid>][&agent=<uuid>][&since=YYYY-MM-DD][&status=ok|denied:*]
//	     [&group_by=agent|caller|owner|day|week|month|status|collective][&format=csv]
//	GET /v1/analytics/agents[?since=YYYY-MM-DD][&to=YYYY-MM-DD]  (FR73, ADR-0040)
//	GET /v1/usage/distribution                    — per-Partner cost split (billing:read)
//
// PRD mapping: FR44 (metering consumer), FR45 (itemised usage),
// FR46 (cost distribution), FR47 (roll-up reports), FR73 (per-agent analytics).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/env"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/svcclient"
)

const consumerName = "meter"

// meterListTruncationLimit mirrors the LIMIT 500 defensive cap on
// domain-bounded list queries in this package (ADR-0139 S5). #394 interim
// mitigation: log a warning when a list hits the cap, so silent truncation
// is observable in production.
const meterListTruncationLimit = 500

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	port := getenv("METER_PORT", "7300")
	dbURL := getenv("DATABASE_URL", "postgres://collective:dev@localhost:5432/collective?sslmode=disable")
	issuers := parseIssuerURLs()
	audience := getenv("OIDC_AUDIENCE", "collective-platform")
	registryURL := getenv("REGISTRY_URL", "http://localhost:7101")
	pollIntervalMS := 500

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("postgres connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		logger.Error("postgres ping failed", "err", err)
		os.Exit(1)
	}

	if err := ensureCheckpoint(ctx, pool); err != nil {
		logger.Error("checkpoint init failed", "err", err)
		os.Exit(1)
	}

	collectives, err := newCollectiveCache(ctx, pool)
	if err != nil {
		logger.Error("collective cache init failed", "err", err)
		os.Exit(1)
	}

	// Validate forwarded partner JWTs locally (ADR-0031). Fails closed if
	// Keycloak is unreachable at startup.
	authn, err := NewAuthenticator(ctx, issuers, audience, auth.SQLMemberLookup(pool.QueryRow), logger)
	if err != nil {
		logger.Error("authenticator init failed", "err", err, "issuers", issuers)
		os.Exit(1)
	}
	logger.Info("authenticator ready", "issuers", issuers, "audience", audience)

	// Registry client for RBAC checks on billing endpoints (ADR-0037). The
	// caller's own bearer token is forwarded per request; the meter never
	// reads role_assignments itself.
	registryClient := svcclient.New(registryURL)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			respondJSON(w, http.StatusServiceUnavailable, map[string]string{"service": "meter", "status": "db_unreachable"})
			return
		}
		respondJSON(w, http.StatusOK, map[string]string{"service": "meter", "status": "ok"})
	})
	mux.HandleFunc("GET /v1/usage", func(w http.ResponseWriter, r *http.Request) {
		slug := collectiveSlugFromContext(r.Context()) // verified from the forwarded JWT
		cid, err := collectives.resolve(r.Context(), slug)
		if err != nil {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id: " + err.Error()})
			return
		}
		q := r.URL.Query()
		format := first(q, "format")
		groupBy := first(q, "group_by")

		// Grouped path
		if groupBy != "" {
			grouped, gb, err := queryGroupedUsage(r.Context(), pool, cid, q)
			if err != nil {
				logger.Error("grouped usage query failed", "err", err)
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

		// Granular path (existing). buildUsageQuery fetches limit+1 for has_more.
		limit := 50
		if v := first(q, "limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				limit = n
			}
		}
		if limit > 100 {
			limit = 100
		}
		offset := 0
		if v := first(q, "offset"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				offset = n
			}
		}
		rows, err := queryUsage(r.Context(), pool, cid, q)
		if err != nil {
			logger.Error("usage query failed", "err", err)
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
	})
	// Recent non-ok interactions for the Activity page drill-through.
	// Caller-scoped; returns the 20 most recent interactions with status != 'ok'.
	mux.HandleFunc("GET /v1/errors/recent", recentErrorsHandler(collectives,
		func(ctx context.Context, cid, partnerID string) ([]recentErrorRow, error) {
			return queryRecentErrors(ctx, pool, cid, partnerID)
		}, logger))

	// Phase 3 C6 — per-Partner cost distribution (FR46, ADR-0033/0037).
	// Handler logic lives on distributionAPI (distribution.go) behind seams so
	// its authz/dispatch/error branches are unit-tested.
	distAPI := newDistributionAPI(pgxDistributionStore{pool: pool}, registryClient, collectives, logger)
	mux.HandleFunc("GET /v1/usage/distribution", distAPI.handle)

	// ADR-0117 — true cost read surface: real LLM spend by (vendor, model),
	// summed from the llm_usage ledger. billing:read, like /v1/usage/distribution.
	costAPI := newCostAPI(pgxCostStore{pool: pool}, registryClient, collectives, logger)
	mux.HandleFunc("GET /v1/usage/cost", costAPI.handle)

	// ADR-0159 §6 (issue #505) — routed dispatches rolled up per skill: served
	// cost (fact) + a labelled projected saving computed at read time.
	// billing:read, same gate as /v1/usage/cost.
	routingSavingsAPI := newRoutingSavingsAPI(pgxRoutingSavingsStore{pool: pool}, registryClient, collectives, logger)
	mux.HandleFunc("GET /v1/usage/routing-savings", routingSavingsAPI.handle)

	// Phase 3 #5 — per-agent interaction analytics (FR73). Reads the
	// engagement_level-aware usage_aggregates projection (ADR-0040).
	mux.HandleFunc("GET /v1/analytics/agents", func(w http.ResponseWriter, r *http.Request) {
		slug := collectiveSlugFromContext(r.Context()) // verified from the forwarded JWT
		cid, err := collectives.resolve(r.Context(), slug)
		if err != nil {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id: " + err.Error()})
			return
		}
		agents, err := queryAgentAnalytics(r.Context(), pool, cid, r.URL.Query())
		if err != nil {
			logger.Error("agent analytics query failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": err.Error()})
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"agents": agents})
	})

	httpSrv := &http.Server{
		Addr:         ":" + port,
		Handler:      withRequestLogging(logger, authn.Middleware(mux)),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("meter listening", "port", port)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("meter http failed", "err", err)
			os.Exit(1)
		}
	}()

	// Projection loop
	ticker := time.NewTicker(time.Duration(pollIntervalMS) * time.Millisecond)
	defer ticker.Stop()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	logger.Info("meter projection loop starting", "poll_ms", pollIntervalMS)

	for {
		select {
		case <-stop:
			logger.Info("meter shutting down")
			shutdownCtx, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			_ = httpSrv.Shutdown(shutdownCtx)
			return
		case <-ticker.C:
			n, err := projectOnce(ctx, logger, pool)
			if err != nil {
				logger.Error("project batch failed", "err", err)
				continue
			}
			if n > 0 {
				logger.Info("projected batch", "rows", n)
			}
		}
	}
}

func ensureCheckpoint(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO meter_checkpoint (consumer)
		VALUES ($1)
		ON CONFLICT (consumer) DO NOTHING
	`, consumerName)
	return err
}

type interactionRow struct {
	collectiveID    string
	callerPartner   string
	agentID         string
	ownerPartner    string
	engagementLevel string
	status          string
	recordedAt      time.Time
	occurredAt      time.Time
}

func projectOnce(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) (int, error) {
	var since time.Time
	if err := pool.QueryRow(ctx, `SELECT last_recorded_at FROM meter_checkpoint WHERE consumer = $1`, consumerName).Scan(&since); err != nil {
		return 0, err
	}

	rows, err := pool.Query(ctx, `
		SELECT collective_id::text, caller_partner::text, agent_id::text,
		       owner_partner::text, engagement_level, status, recorded_at, occurred_at
		FROM interactions
		WHERE recorded_at > $1 AND NOT is_test
		ORDER BY recorded_at
		LIMIT 500
	`, since)
	if err != nil {
		return 0, err
	}

	var batch []interactionRow
	for rows.Next() {
		var r interactionRow
		if err := rows.Scan(&r.collectiveID, &r.callerPartner, &r.agentID, &r.ownerPartner, &r.engagementLevel, &r.status, &r.recordedAt, &r.occurredAt); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, r)
	}
	rows.Close()

	if len(batch) == meterListTruncationLimit {
		logger.Warn("interaction batch truncated at LIMIT cap",
			"since", since, "limit", meterListTruncationLimit)
	}

	if len(batch) == 0 {
		return 0, nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var maxRecordedAt time.Time
	for _, r := range batch {
		_, err := tx.Exec(ctx, `
			INSERT INTO usage_aggregates (collective_id, caller_partner, agent_id, owner_partner, engagement_level, period_day, status, interaction_count, last_updated)
			VALUES ($1, $2, $3, $4, $5, $6::date, $7, 1, now())
			ON CONFLICT (collective_id, caller_partner, agent_id, engagement_level, period_day, status)
			DO UPDATE SET
				interaction_count = usage_aggregates.interaction_count + 1,
				last_updated = now()
		`, r.collectiveID, r.callerPartner, r.agentID, r.ownerPartner, r.engagementLevel, r.occurredAt, r.status)
		if err != nil {
			return 0, err
		}
		if r.recordedAt.After(maxRecordedAt) {
			maxRecordedAt = r.recordedAt
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE meter_checkpoint SET last_recorded_at = $1, updated_at = now() WHERE consumer = $2
	`, maxRecordedAt, consumerName)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(batch), nil
}

type usageRow struct {
	CallerPartner    string `json:"caller_partner"`
	CallerUsername   string `json:"caller_username"`
	AgentID          string `json:"agent_id"`
	AgentName        string `json:"agent_name"`
	OwnerUsername    string `json:"owner_username"`
	PeriodDay        string `json:"period_day"`
	Status           string `json:"status"`
	InteractionCount int64  `json:"interaction_count"`
}

// buildUsageQuery assembles the SQL + positional args for /v1/usage from the
// HTTP query parameters. Pure function — no DB, no context — so it's testable
// without infra. See main_test.go for the filter-combination matrix.
// collectiveID is required (caller's resolved UUID) and is always the first
// WHERE condition for tenant scoping.
func buildUsageQuery(collectiveID string, q map[string][]string) (string, []any) {
	conds := []string{"ua.collective_id = $1::uuid"}
	args := []any{collectiveID}
	add := func(cond string, value any) {
		args = append(args, value)
		conds = append(conds, strings.Replace(cond, "$?", "$"+itoa(len(args)), 1))
	}
	if v := first(q, "partner"); v != "" {
		add("ua.caller_partner = $?::uuid", v)
	}
	if v := first(q, "agent"); v != "" {
		add("ua.agent_id = $?::uuid", v)
	}
	if v := first(q, "since"); v != "" {
		add("ua.period_day >= $?::date", v)
	}
	if v := first(q, "to"); v != "" {
		add("ua.period_day <= $?::date", v)
	}
	if v := first(q, "status"); v != "" {
		add("ua.status = $?", v)
	}

	where := "WHERE " + strings.Join(conds, " AND ")

	// limit/offset from query params; default 50, max 100.
	limit := 50
	if v := first(q, "limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	offset := 0
	if v := first(q, "offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	// Append limit+1 (for has_more detection) and offset as the final positional args.
	args = append(args, limit+1, offset)
	limitArg := "$" + itoa(len(args)-1)
	offsetArg := "$" + itoa(len(args))

	sql := `
		SELECT ua.caller_partner::text, COALESCE(p.username,''), ua.agent_id::text,
		       COALESCE(a.name,''), COALESCE(po.username,''), ua.period_day::text, ua.status, ua.interaction_count
		FROM usage_aggregates ua
		LEFT JOIN partners p  ON p.id  = ua.caller_partner
		LEFT JOIN partners po ON po.id = ua.owner_partner
		LEFT JOIN agents   a  ON a.id  = ua.agent_id
		` + where + `
		ORDER BY ua.period_day DESC, p.username, a.name, ua.status
		LIMIT ` + limitArg + ` OFFSET ` + offsetArg + `
	`
	return sql, args
}

func queryUsage(ctx context.Context, pool *pgxpool.Pool, collectiveID string, q map[string][]string) ([]usageRow, error) {
	sql, args := buildUsageQuery(collectiveID, q)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := []usageRow{}
	for rows.Next() {
		var r usageRow
		if err := rows.Scan(&r.CallerPartner, &r.CallerUsername, &r.AgentID, &r.AgentName, &r.OwnerUsername, &r.PeriodDay, &r.Status, &r.InteractionCount); err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, nil
}

type recentErrorRow struct {
	ID            string `json:"id"`
	AgentID       string `json:"agent_id"`
	AgentName     string `json:"agent_name"`
	OwnerUsername string `json:"owner_username"`
	Status        string `json:"status"`
	ErrorDetail   string `json:"error_detail"`
	OccurredAt    string `json:"occurred_at"`
}

// recentErrorsHandler serves GET /v1/errors/recent. The partner is always the
// verified caller: error detail is private to the Partner who triggered it, so
// no query parameter can select another one.
func recentErrorsHandler(collectives collectiveResolver, query func(ctx context.Context, collectiveID, callerPartner string) ([]recentErrorRow, error), logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cid, err := collectives.resolve(r.Context(), collectiveSlugFromContext(r.Context()))
		if err != nil {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id: " + err.Error()})
			return
		}
		rows, err := query(r.Context(), cid, callerFromContext(r.Context()))
		if err != nil {
			logger.Error("recent-errors query failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": err.Error()})
			return
		}
		respondJSON(w, http.StatusOK, map[string]any{"results": rows})
	}
}

func queryRecentErrors(ctx context.Context, pool *pgxpool.Pool, collectiveID, callerPartner string) ([]recentErrorRow, error) {
	rows, err := pool.Query(ctx, `
		SELECT i.id::text, i.agent_id::text, i.agent_name,
		       COALESCE(po.username,''), i.status,
		       COALESCE(i.response_payload->>'error', i.response_payload->>'message', ''),
		       i.occurred_at::text
		FROM interactions i
		LEFT JOIN partners po ON po.id = i.owner_partner
		WHERE i.collective_id = $1::uuid
		  AND i.caller_partner = $2::uuid
		  AND i.status != 'ok'
		  AND NOT i.is_test
		ORDER BY i.occurred_at DESC
		LIMIT 20
	`, collectiveID, callerPartner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := []recentErrorRow{}
	for rows.Next() {
		var r recentErrorRow
		if err := rows.Scan(&r.ID, &r.AgentID, &r.AgentName, &r.OwnerUsername, &r.Status, &r.ErrorDetail, &r.OccurredAt); err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, nil
}

func first(q map[string][]string, k string) string {
	if vs, ok := q[k]; ok && len(vs) > 0 {
		return strings.TrimSpace(vs[0])
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	const digits = "0123456789"
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = digits[n%10]
		n /= 10
	}
	return string(b[i:])
}

func respondJSON(w http.ResponseWriter, status int, body any) {
	httpx.RespondJSON(w, status, body)
}

func withRequestLogging(logger *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		h.ServeHTTP(sw, r)
		logger.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur_ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func getenv(k, def string) string {
	return env.Get(k, def)
}

// parseIssuerURLs reads OIDC_ISSUER_URLS (comma-separated, ADR-0104) and
// falls back to the single OIDC_ISSUER_URL for backward compatibility.
func parseIssuerURLs() []string {
	if v := os.Getenv("OIDC_ISSUER_URLS"); v != "" {
		parts := strings.Split(v, ",")
		for i, p := range parts {
			parts[i] = strings.TrimSpace(p)
		}
		return parts
	}
	return []string{getenv("OIDC_ISSUER_URL", "http://localhost:8080/realms/c0")}
}

// pgx is exposed here to ensure it's pulled in by go mod tidy even if unused in main paths.
var _ = pgx.Tx(nil)
