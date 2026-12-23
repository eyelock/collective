// handlers_core_agents.go — list/get/access-check agent endpoints.
package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

func (s *server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	// ADR-0127: agent names are non-unique (ADR-0095), so "@quillfox's joke agent"
	// can only be addressed by owner. owner filters to one Partner's agents by
	// username (case-insensitive); empty disables the clause. Composes with q.
	owner := strings.TrimSpace(r.URL.Query().Get("owner"))
	limit, offset := httpx.ParseLimitOffset(r)

	// ADR-0099: an Associate's agent surface is exactly the shares minted for
	// them on ACTIVE projects — partner-owned and collective-scoped agents alike
	// stay invisible until shared. shareSubject = '' disables the clause for
	// partner-standing callers (and identity-less service reads).
	shareSubject := ""
	if caller := callerFromContext(r.Context()); caller != "" {
		if _, err := uuid.Parse(caller); err == nil {
			standing, err := s.visibility.Standing(r.Context(), cid, caller)
			if err != nil {
				s.logger.Error("standing check failed", "err", err)
				respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "standing check failed"})
				return
			}
			if standing != "partner" {
				shareSubject = "partner:" + caller
			}
		}
	}

	var rows pgx.Rows
	var err error
	// LEFT JOIN (ADR-0094): a collective-owned agent has a NULL owner_partner, so
	// an inner JOIN would silently drop it from /v1/agents — the very console
	// meant to manage it. COALESCE owner_partner/username to '' for those rows.
	// is_template + hidden_at (ADR-0095) ride along so consumers can filter:
	// templates render in admin only; hidden copies drop from discovery surfaces.
	// The owner clause ($N = '' OR lower(p.username) = lower($N)) is a pure AND
	// narrowing on top of the ADR-0099 visibility filter — it can only shrink the
	// visible set, never widen it, and never bypasses the share-subject gate.
	// owner_partner is NULL for collective-owned agents, so a non-empty owner
	// excludes them (asking for a Partner's agents must not surface platform ones).
	if q == "" {
		rows, err = s.db.Query(r.Context(), `
			SELECT a.id::text, a.name, COALESCE(a.description,''), a.classification, a.owner_scope,
			       a.is_template, COALESCE(to_char(a.hidden_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
			       COALESCE(a.owner_partner::text,''), COALESCE(p.username,''), a.system_prompt, a.response_field, a.runtime_url, a.requires_approval
			FROM agents a
			LEFT JOIN partners p ON p.id = a.owner_partner
			WHERE a.collective_id = $1 AND a.withdrawn_at IS NULL
			  AND (a.owner_partner IS NULL OR p.deactivated_at IS NULL)
			  AND ($4 = '' OR EXISTS (SELECT 1 FROM project_shares ps
			                          JOIN projects pr ON pr.id = ps.project_id AND pr.status = 'active'
			                          WHERE ps.collective_id = $1 AND ps.agent_id = a.id AND ps.subject = $4))
			  AND ($5 = '' OR lower(p.username) = lower($5))
			ORDER BY a.name
			LIMIT $2 OFFSET $3
		`, cid, limit+1, offset, shareSubject, owner)
	} else {
		// Tokenised AND-across-tokens search (see agent_search.go). q's tokens are
		// appended to args first so their placeholders ($6, $7, ...) come after the
		// fixed positional args below; searchClause is pure SQL text built only from
		// placeholder numbers, never from q itself, so this stays injection-safe.
		args := []any{cid}                         // $1
		clause, args := agentSearchClause(q, args) // appends token patterns
		args = append(args, limit+1)               // limit
		limitIdx := len(args)
		args = append(args, offset) // offset
		offsetIdx := len(args)
		args = append(args, shareSubject) // share subject
		shareIdx := len(args)
		args = append(args, owner) // owner filter
		ownerIdx := len(args)

		query := `
			SELECT a.id::text, a.name, COALESCE(a.description,''), a.classification, a.owner_scope,
			       a.is_template, COALESCE(to_char(a.hidden_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
			       COALESCE(a.owner_partner::text,''), COALESCE(p.username,''), a.system_prompt, a.response_field, a.runtime_url, a.requires_approval
			FROM agents a
			LEFT JOIN partners p ON p.id = a.owner_partner
			WHERE a.collective_id = $1 AND a.withdrawn_at IS NULL
			  AND (a.owner_partner IS NULL OR p.deactivated_at IS NULL)
			  AND ` + clause + `
			  AND ($` + itoa(shareIdx) + ` = '' OR EXISTS (SELECT 1 FROM project_shares ps
			                          JOIN projects pr ON pr.id = ps.project_id AND pr.status = 'active'
			                          WHERE ps.collective_id = $1 AND ps.agent_id = a.id AND ps.subject = $` + itoa(shareIdx) + `))
			  AND ($` + itoa(ownerIdx) + ` = '' OR lower(p.username) = lower($` + itoa(ownerIdx) + `))
			ORDER BY a.name
			LIMIT $` + itoa(limitIdx) + ` OFFSET $` + itoa(offsetIdx)
		rows, err = s.db.Query(r.Context(), query, args...)
	}
	if err != nil {
		s.logger.Error("list agents failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	defer rows.Close()

	results := []Agent{}
	for rows.Next() {
		var a Agent
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.Classification, &a.OwnerScope, &a.IsTemplate, &a.HiddenAt, &a.OwnerPartner, &a.OwnerUsername, &a.SystemPrompt, &a.ResponseField, &a.RuntimeURL, &a.RequiresApproval); err != nil {
			s.logger.Error("list agents scan failed", "err", err)
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "scan failed"})
			return
		}
		results = append(results, a)
	}
	hasMore := len(results) > limit
	if hasMore {
		results = results[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}

	// X-Total-Count (ADR-0139 §8): the count of all matching agents, independent
	// of the page window, so the admin console can render "N of M". COUNT(*) over
	// this collective-scoped, filtered set is cheap. The total is opt-in metadata,
	// so a count failure is non-fatal — the page still returns, just without the
	// size hint (the caller treats an absent header as "unknown").
	if total, cerr := s.countAgents(r.Context(), cid, q, shareSubject, owner); cerr != nil {
		s.logger.Error("count agents failed", "err", cerr)
	} else {
		httpx.SetTotalCount(w, total)
	}

	respondJSON(w, http.StatusOK, results)
}

// countAgents returns the number of agents matching the same collective +
// visibility (share-subject) + q + owner filters handleListAgents pages over —
// the total before LIMIT/OFFSET. It mirrors the two query branches of the list
// so the count can never disagree with the rows the caller sees.
func (s *server) countAgents(ctx context.Context, cid, q, shareSubject, owner string) (int, error) {
	var n int
	var err error
	if q == "" {
		err = s.db.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM agents a
			LEFT JOIN partners p ON p.id = a.owner_partner
			WHERE a.collective_id = $1 AND a.withdrawn_at IS NULL
			  AND (a.owner_partner IS NULL OR p.deactivated_at IS NULL)
			  AND ($2 = '' OR EXISTS (SELECT 1 FROM project_shares ps
			                          JOIN projects pr ON pr.id = ps.project_id AND pr.status = 'active'
			                          WHERE ps.collective_id = $1 AND ps.agent_id = a.id AND ps.subject = $2))
			  AND ($3 = '' OR lower(p.username) = lower($3))
		`, cid, shareSubject, owner).Scan(&n)
	} else {
		args := []any{cid} // $1
		clause, args := agentSearchClause(q, args)
		args = append(args, shareSubject)
		shareIdx := len(args)
		args = append(args, owner)
		ownerIdx := len(args)
		query := `
			SELECT COUNT(*)
			FROM agents a
			LEFT JOIN partners p ON p.id = a.owner_partner
			WHERE a.collective_id = $1 AND a.withdrawn_at IS NULL
			  AND (a.owner_partner IS NULL OR p.deactivated_at IS NULL)
			  AND ` + clause + `
			  AND ($` + itoa(shareIdx) + ` = '' OR EXISTS (SELECT 1 FROM project_shares ps
			                          JOIN projects pr ON pr.id = ps.project_id AND pr.status = 'active'
			                          WHERE ps.collective_id = $1 AND ps.agent_id = a.id AND ps.subject = $` + itoa(shareIdx) + `))
			  AND ($` + itoa(ownerIdx) + ` = '' OR lower(p.username) = lower($` + itoa(ownerIdx) + `))
		`
		err = s.db.QueryRow(ctx, query, args...).Scan(&n)
	}
	return n, err
}

func (s *server) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	a, err := s.loadAgent(r.Context(), cid, id)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	respondJSON(w, http.StatusOK, a)
}

func (s *server) handleAccessCheck(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	agentID := r.PathValue("id")
	caller := callerFromContext(r.Context())
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	if _, err := uuid.Parse(caller); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "caller not resolved from token"})
		return
	}

	a, err := s.loadAgent(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}

	decision := s.resolveAccess(r.Context(), cid, agentID, caller, a.OwnerPartner)
	respondJSON(w, http.StatusOK, AccessResponse{Agent: a, Access: decision})
}

func (s *server) loadAgent(ctx context.Context, cid, id string) (Agent, error) {
	var a Agent
	// LEFT JOIN (ADR-0094): collective-owned agents have NULL owner_partner —
	// an inner JOIN would 404 them on every access check. COALESCE owner to ''.
	err := s.db.QueryRow(ctx, `
		SELECT a.id::text, a.name, COALESCE(a.description,''), a.classification, a.owner_scope,
		       a.is_template, COALESCE(to_char(a.hidden_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		       COALESCE(a.owner_partner::text,''), COALESCE(p.username,''), a.system_prompt, a.response_field, a.runtime_url, a.requires_approval,
		       COALESCE(a.risk_level,''), COALESCE(a.preferred_model,''), COALESCE(a.preferred_vendor,'')
		FROM agents a
		LEFT JOIN partners p ON p.id = a.owner_partner
		WHERE a.collective_id = $1 AND a.id = $2 AND a.withdrawn_at IS NULL
	`, cid, id).Scan(&a.ID, &a.Name, &a.Description, &a.Classification, &a.OwnerScope, &a.IsTemplate, &a.HiddenAt, &a.OwnerPartner, &a.OwnerUsername, &a.SystemPrompt, &a.ResponseField, &a.RuntimeURL, &a.RequiresApproval, &a.RiskLevel, &a.PreferredModel, &a.PreferredVendor)
	return a, err
}

func (s *server) resolveAccess(ctx context.Context, cid, agentID, caller, owner string) AccessDecision {
	rows, err := s.db.Query(ctx, `SELECT subject, level FROM agent_acls WHERE collective_id = $1 AND agent_id = $2 LIMIT 500`, cid, agentID)
	if err != nil {
		s.logger.Error("acl query failed", "err", err)
		return AccessDecision{Allowed: false, Level: "denied", Reason: "acl query failed"}
	}
	defer rows.Close()

	var acls []ACLRow
	for rows.Next() {
		var r ACLRow
		if err := rows.Scan(&r.Subject, &r.Level); err != nil {
			s.logger.Error("acl scan failed", "err", err)
			return AccessDecision{Allowed: false, Level: "denied", Reason: "acl scan failed"}
		}
		acls = append(acls, r)
	}
	if len(acls) == listTruncationLimit {
		s.logger.Warn("ACL list truncated at LIMIT cap",
			"collective_id", cid, "agent_id", agentID, "limit", listTruncationLimit)
	}
	// ADR-0099: an Associate is admitted only by grants minted for them —
	// narrow the rows (and forgo the owner rung) before the canonical resolve.
	standing, err := s.visibility.Standing(ctx, cid, caller)
	if err != nil {
		s.logger.Error("standing check failed", "err", err)
		return AccessDecision{Allowed: false, Level: "denied", Reason: "standing check failed"}
	}
	if standing != "partner" {
		return decideAccess(aclRowsForStanding(acls, standing, caller), caller, "")
	}
	return decideAccess(acls, caller, owner)
}
