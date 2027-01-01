// Wave 3 C6 — grouped usage + CSV export.
//
// Extends the existing GET /v1/usage with:
//   - group_by={agent|caller|day|week|month|status|collective}
//     → SUM(interaction_count) rolled up to one row per dimension value
//     (week/month bucket period_day via date_trunc; collective totals the
//     whole tenant into a single row)
//   - to=<YYYY-MM-DD>                     → upper bound on period_day
//   - format=csv                          → respond with text/csv instead
//     of JSON, headers per group_by
//
// When group_by is unset, behaviour is identical to the existing
// granular response (buildUsageQuery in main.go).
package main

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eyelock/collective/libs/usagequery"
)

// groupedRow holds an aggregated row. Only the fields relevant to the
// active group_by are populated; the rest are empty strings.
type groupedRow struct {
	AgentID          string `json:"agent_id,omitempty"`
	AgentName        string `json:"agent_name,omitempty"`
	CallerPartner    string `json:"caller_partner,omitempty"`
	CallerUsername   string `json:"caller_username,omitempty"`
	OwnerPartner     string `json:"owner_partner,omitempty"`
	OwnerUsername    string `json:"owner_username,omitempty"`
	PeriodDay        string `json:"period_day,omitempty"`
	Period           string `json:"period,omitempty"` // week/month bucket start (date_trunc)
	Status           string `json:"status,omitempty"`
	CollectiveID     string `json:"collective_id,omitempty"`
	InteractionCount int64  `json:"interaction_count"`
}

// buildGroupedQuery returns SQL + args for an aggregated usage query.
// Returns an empty string if group_by is missing or unknown — caller
// should fall back to buildUsageQuery in that case.
func buildGroupedQuery(collectiveID string, v viewer, q map[string][]string) (string, []any, string) {
	groupBy := first(q, usagequery.GroupBy)
	if groupBy == "" {
		return "", nil, ""
	}

	var groupCol, selectCols, orderBy string
	switch groupBy {
	case "agent":
		groupCol = "ua.agent_id, a.name"
		selectCols = "ua.agent_id::text, COALESCE(a.name,'')"
		orderBy = "SUM(ua.interaction_count) DESC"
	case "caller":
		groupCol = "ua.caller_partner, p.username"
		selectCols = "ua.caller_partner::text, COALESCE(p.username,'')"
		orderBy = "SUM(ua.interaction_count) DESC"
	case "owner":
		groupCol = "ua.owner_partner, po.username"
		selectCols = "ua.owner_partner::text, COALESCE(po.username,'')"
		orderBy = "SUM(ua.interaction_count) DESC"
	case "day":
		groupCol = "ua.period_day"
		selectCols = "ua.period_day::text"
		orderBy = "ua.period_day DESC"
	case "week":
		groupCol = "date_trunc('week', ua.period_day)"
		selectCols = "date_trunc('week', ua.period_day)::date::text"
		orderBy = "date_trunc('week', ua.period_day) DESC"
	case "month":
		groupCol = "date_trunc('month', ua.period_day)"
		selectCols = "date_trunc('month', ua.period_day)::date::text"
		orderBy = "date_trunc('month', ua.period_day) DESC"
	case "status":
		groupCol = "ua.status"
		selectCols = "ua.status"
		orderBy = "SUM(ua.interaction_count) DESC"
	case "collective":
		groupCol = "ua.collective_id"
		selectCols = "ua.collective_id::text"
		orderBy = "SUM(ua.interaction_count) DESC"
	default:
		// Unknown group_by — fall back
		return "", nil, ""
	}

	conds := []string{"ua.collective_id = $1::uuid"}
	args := []any{collectiveID}
	add := func(cond string, value any) {
		args = append(args, value)
		conds = append(conds, strings.Replace(cond, "$?", "$"+strconv.Itoa(len(args)), 1))
	}
	if s := first(q, usagequery.Partner); s != "" {
		add("ua.caller_partner = $?::uuid", s)
	}
	if s := first(q, usagequery.Agent); s != "" {
		add("ua.agent_id = $?::uuid", s)
	}
	if s := first(q, usagequery.Since); s != "" {
		add("ua.period_day >= $?::date", s)
	}
	if s := first(q, usagequery.To); s != "" {
		add("ua.period_day <= $?::date", s)
	}
	if s := first(q, "status"); s != "" {
		add("ua.status = $?", s)
	}
	conds, args = v.restrict(usageVisibility, conds, args)

	sql := `
		SELECT ` + selectCols + `, SUM(ua.interaction_count)::bigint
		FROM usage_aggregates ua
		LEFT JOIN partners p  ON p.id  = ua.caller_partner
		LEFT JOIN partners po ON po.id = ua.owner_partner
		LEFT JOIN agents   a  ON a.id  = ua.agent_id
		WHERE ` + strings.Join(conds, " AND ") + `
		GROUP BY ` + groupCol + `
		ORDER BY ` + orderBy + `
		LIMIT 500
	`
	return sql, args, groupBy
}

// writeCSV emits a CSV file with headers per the active group_by mode.
// If group_by is empty, falls back to the granular row shape.
func writeCSV(w http.ResponseWriter, granular []usageRow, grouped []groupedRow, groupBy string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"usage.csv\"")
	cw := csv.NewWriter(w)
	defer cw.Flush()

	switch groupBy {
	case "agent":
		_ = cw.Write([]string{"agent_id", "agent_name", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.AgentID, r.AgentName, fmt.Sprint(r.InteractionCount)})
		}
	case "caller":
		_ = cw.Write([]string{"caller_partner", "caller_username", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.CallerPartner, r.CallerUsername, fmt.Sprint(r.InteractionCount)})
		}
	case "owner":
		_ = cw.Write([]string{"owner_partner", "owner_username", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.OwnerPartner, r.OwnerUsername, fmt.Sprint(r.InteractionCount)})
		}
	case "day":
		_ = cw.Write([]string{"period_day", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.PeriodDay, fmt.Sprint(r.InteractionCount)})
		}
	case "week":
		_ = cw.Write([]string{"week_start", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.Period, fmt.Sprint(r.InteractionCount)})
		}
	case "month":
		_ = cw.Write([]string{"month_start", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.Period, fmt.Sprint(r.InteractionCount)})
		}
	case "status":
		_ = cw.Write([]string{"status", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.Status, fmt.Sprint(r.InteractionCount)})
		}
	case "collective":
		_ = cw.Write([]string{"collective_id", "interaction_count"})
		for _, r := range grouped {
			_ = cw.Write([]string{r.CollectiveID, fmt.Sprint(r.InteractionCount)})
		}
	default:
		_ = cw.Write([]string{"caller_partner", "caller_username", "agent_id", "agent_name", "period_day", "status", "interaction_count"})
		for _, r := range granular {
			_ = cw.Write([]string{r.CallerPartner, r.CallerUsername, r.AgentID, r.AgentName, r.PeriodDay, r.Status, fmt.Sprint(r.InteractionCount)})
		}
	}
}
