package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/auth"
)

type pgxPartnerDB struct {
	pool *pgxpool.Pool
}

// memberVisibilityCTE + memberVisibilityWhere are shared, verbatim, between
// ListMembersFiltered and CountMembersFiltered/CountMembersByTier — this is
// ADR-0099 authorization logic (who can see whom), and a divergent copy
// between "list" and "count" would be a silent visibility leak/undercount
// the moment either drifts. $1 collective, $2 caller, $3 isAdmin (FR69
// profile-privacy relax only — no relationship bypass), $4 skill filter
// (empty disables), $5 tier filter (empty disables, else 'partner'/'associate').
const memberVisibilityCTE = `
	WITH standing AS (
	  SELECT p.id,
	         CASE WHEN EXISTS (SELECT 1 FROM network_membership nm
	                           WHERE nm.collective_id = $1 AND nm.member_partner_id = p.id
	                             AND nm.tier = 'associate' AND nm.status = 'active') THEN 'associate'
	              WHEN EXISTS (SELECT 1 FROM network_membership nm
	                           WHERE nm.collective_id = $1 AND nm.member_partner_id = p.id AND nm.tier = 'associate')
	                   AND NOT EXISTS (SELECT 1 FROM nominations n
	                           WHERE n.collective_id = $1 AND n.associate_partner_id = p.id AND n.status = 'approved') THEN 'former'
	              ELSE 'partner' END AS tier
	  FROM partners p WHERE p.collective_id = $1
	),
	shared_active AS (
	  SELECT DISTINCT ra2.partner_id AS id
	  FROM role_assignments ra1
	  JOIN role_assignments ra2 ON ra2.scope_type = 'project' AND ra2.scope_id = ra1.scope_id
	  JOIN projects pr ON pr.id = ra1.scope_id AND pr.collective_id = $1 AND pr.status = 'active'
	  WHERE ra1.scope_type = 'project' AND ra1.partner_id = $2::uuid
	)
`

const memberVisibilityWhere = `
	  p.collective_id = $1
	  AND p.deactivated_at IS NULL
	  AND (p.profile_visibility != 'private' OR p.id = $2::uuid OR $3)
	  AND ($4 = '' OR EXISTS (
	        SELECT 1 FROM unnest(COALESCE(cp.skills, '{}')) sk WHERE sk ILIKE '%' || $4 || '%'
	      ))
	  AND ($5 = '' OR st.tier = $5)
	  AND (
	    p.id = $2::uuid
	    OR (st.tier = 'partner'
	        AND (SELECT tier FROM standing WHERE id = $2::uuid) = 'partner')
	    OR (st.tier = 'partner'
	        AND (SELECT tier FROM standing WHERE id = $2::uuid) = 'associate'
	        AND (EXISTS (SELECT 1 FROM network_membership nm
	                     WHERE nm.collective_id = $1 AND nm.introducer_partner_id = p.id
	                       AND nm.member_partner_id = $2::uuid
	                       AND nm.tier = 'associate' AND nm.status = 'active')
	          OR p.id IN (SELECT id FROM shared_active)))
	    OR (st.tier = 'associate'
	        AND (SELECT tier FROM standing WHERE id = $2::uuid) = 'partner'
	        AND (EXISTS (SELECT 1 FROM network_membership nm
	                     WHERE nm.collective_id = $1 AND nm.introducer_partner_id = $2::uuid
	                       AND nm.member_partner_id = p.id
	                       AND nm.tier = 'associate' AND nm.status = 'active')
	          OR p.id IN (SELECT id FROM shared_active)))
	    OR (st.tier = 'associate'
	        AND (SELECT tier FROM standing WHERE id = $2::uuid) = 'associate'
	        -- one Partner Bubble (same introducer): co-associates see each other
	        AND EXISTS (SELECT 1 FROM network_membership nm1
	                    JOIN network_membership nm2 ON nm2.introducer_partner_id = nm1.introducer_partner_id
	                                               AND nm2.collective_id = nm1.collective_id
	                    WHERE nm1.collective_id = $1
	                      AND nm1.member_partner_id = $2::uuid AND nm2.member_partner_id = p.id
	                      AND nm1.tier = 'associate' AND nm2.tier = 'associate'
	                      AND nm1.status = 'active' AND nm2.status = 'active'))
	  )
`

// ListMembersFiltered pages the visibility-scoped member list (ADR-0139):
// callers pass limit+1 rows so the handler can detect a next page the same
// way admin_http.go does. tier ("" | "partner" | "associate") narrows to one
// tier so a filtered Directory view pages over the filtered set, not the
// mixed set sliced client-side. ORDER BY carries an id tiebreaker — username
// alone is not guaranteed a total order under concurrent inserts (ADR-0139).
func (s pgxPartnerDB) ListMembersFiltered(ctx context.Context, collectiveID, callerID string, isAdmin bool, skill, tier string, limit, offset int) ([]partnerMemberRow, error) {
	rows, err := s.pool.Query(ctx, memberVisibilityCTE+`
		SELECT p.id::text, p.username, p.display_name,
		       COALESCE(p.profile_visibility, 'collective'), st.tier,
		       EXISTS (SELECT 1 FROM network_membership nm
		               WHERE nm.collective_id = $1 AND nm.introducer_partner_id = $2::uuid
		                 AND nm.member_partner_id = p.id
		                 AND nm.tier = 'associate' AND nm.status = 'active') AS introduced_by_me,
		       COALESCE(cp.skills, '{}')
		FROM partners p
		JOIN standing st ON st.id = p.id
		LEFT JOIN contractor_profiles cp ON cp.partner_id = p.id
		WHERE`+memberVisibilityWhere+`
		ORDER BY p.username, p.id
		LIMIT $6 OFFSET $7
	`, collectiveID, callerID, isAdmin, skill, tier, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []partnerMemberRow
	for rows.Next() {
		var row partnerMemberRow
		if err := rows.Scan(&row.PartnerID, &row.Username, &row.DisplayName, &row.Visibility, &row.Tier, &row.IntroducedByMe, &row.Skills); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// CountMembersFiltered is X-Total-Count for ListMembersFiltered's current
// query (same visibility + skill + tier filter, minus the page bound) — the
// grand total for whichever slice (all / one tier) the caller is paging.
// Accepted as a second query despite re-running the visibility CTE: a
// collective's member list is bounded by its own size, not a firehose, so
// this is a deliberate exception to ADR-0139 §8's "only where cheap" default.
func (s pgxPartnerDB) CountMembersFiltered(ctx context.Context, collectiveID, callerID string, isAdmin bool, skill, tier string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, memberVisibilityCTE+`
		SELECT COUNT(*)
		FROM partners p
		JOIN standing st ON st.id = p.id
		LEFT JOIN contractor_profiles cp ON cp.partner_id = p.id
		WHERE`+memberVisibilityWhere,
		collectiveID, callerID, isAdmin, skill, tier).Scan(&n)
	return n, err
}

// CountMembersByTier backs GET /v1/members/counts — the Directory filter
// chips' Partners/Associates breakdown (skill/tier both disabled: this is
// always the caller's full unfiltered visible set, independent of whatever
// filter is currently active on the page). One GROUP BY query, not two
// separate COUNT(*) calls, so the visibility CTE only runs once.
func (s pgxPartnerDB) CountMembersByTier(ctx context.Context, collectiveID, callerID string, isAdmin bool) (partner, associate int, err error) {
	rows, err := s.pool.Query(ctx, memberVisibilityCTE+`
		SELECT st.tier, COUNT(*)
		FROM partners p
		JOIN standing st ON st.id = p.id
		LEFT JOIN contractor_profiles cp ON cp.partner_id = p.id
		WHERE`+memberVisibilityWhere+`
		GROUP BY st.tier
	`, collectiveID, callerID, isAdmin, "", "")
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var tier string
		var n int
		if err := rows.Scan(&tier, &n); err != nil {
			return 0, 0, err
		}
		switch tier {
		case "partner":
			partner = n
		case "associate":
			associate = n
		}
	}
	return partner, associate, rows.Err()
}

func (s pgxPartnerDB) PartnerByUsername(ctx context.Context, collectiveID, username string) (id, displayName, visibility string, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT id::text, display_name, COALESCE(profile_visibility,'collective') FROM partners WHERE collective_id=$1 AND username=$2`,
		collectiveID, username).Scan(&id, &displayName, &visibility)
	return
}

func (s pgxPartnerDB) PatchPartner(ctx context.Context, collectiveID, partnerID, displayName, visibility string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE partners SET display_name=$1, profile_visibility=$2 WHERE collective_id=$3 AND id=$4::uuid`,
		displayName, visibility, collectiveID, partnerID)
	return err
}

func (s pgxPartnerDB) CollectiveMeta(ctx context.Context, id string) (name, tagline string, err error) {
	var tl *string
	err = s.pool.QueryRow(ctx, `SELECT name, public_tagline FROM collectives WHERE id=$1`, id).Scan(&name, &tl)
	if err == nil && tl != nil {
		tagline = *tl
	}
	return
}

func (s pgxPartnerDB) ListPublicAgents(ctx context.Context, collectiveID string) ([]publicAgentRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.name, p.username, COALESCE(a.description,''), a.classification
		FROM agents a
		JOIN partners p ON p.id = a.owner_partner
		WHERE a.collective_id=$1
		  AND a.hidden_at IS NULL
		  AND p.profile_visibility='public'
		  AND p.deactivated_at IS NULL
		  AND EXISTS(
		        SELECT 1 FROM agent_acls acl
		        WHERE acl.agent_id=a.id
		          AND acl.subject='open'
		          AND acl.level!='denied'
		      )
		ORDER BY a.name
	`, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []publicAgentRow
	for rows.Next() {
		var a publicAgentRow
		if err := rows.Scan(&a.Name, &a.OwnerUsername, &a.Description, &a.Classification); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// DeactivateMember stamps deactivated_at on the partner row and atomically
// cancels all in-flight items that require the partner's future action
// (ADR-0142): pending invitations they sent, pending interaction approvals
// awaiting them, and pending nominations for them.
// Keycloak disable is the caller's responsibility (gateway).
func (s pgxPartnerDB) DeactivateMember(ctx context.Context, collectiveID, partnerID, actorPartnerID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := keepOnePlatformModelAdmin(ctx, tx, collectiveID, partnerID); err != nil {
		return err
	}

	tag, err := tx.Exec(ctx,
		`UPDATE partners SET deactivated_at = now() WHERE collective_id=$1 AND id=$2::uuid AND deactivated_at IS NULL`,
		collectiveID, partnerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errAlreadyDeactivated
	}

	// Revoke pending invitations the partner sent — invitees can no longer accept.
	if _, err := tx.Exec(ctx,
		`UPDATE invitations SET status='revoked' WHERE collective_id=$1 AND inviter_partner_id=$2::uuid AND status='pending'`,
		collectiveID, partnerID); err != nil {
		return err
	}

	// Stop the approvals waiting on this partner and tell each requester.
	if err := stopWaitingApprovals(ctx, tx, collectiveID, partnerID, actorPartnerID); err != nil {
		return err
	}

	// Auto-decline pending nominations for this partner's full membership.
	if _, err := tx.Exec(ctx,
		`UPDATE nominations SET status='declined' WHERE collective_id=$1 AND associate_partner_id=$2::uuid AND status='pending'`,
		collectiveID, partnerID); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// ReactivateMember clears deactivated_at (ADR-0142). Keycloak re-enable is
// the caller's responsibility (gateway).
func (s pgxPartnerDB) ReactivateMember(ctx context.Context, collectiveID, partnerID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE partners SET deactivated_at = NULL WHERE collective_id=$1 AND id=$2::uuid AND deactivated_at IS NOT NULL`,
		collectiveID, partnerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotDeactivated
	}
	return nil
}

// PurgeMember hard-deletes the partner row after confirming the partner has no
// history (no interactions, discussions, or project role assignments). Their
// claims to external handles go with them, in the same transaction. The caller
// must have already disabled the Keycloak user.
func (s pgxPartnerDB) PurgeMember(ctx context.Context, collectiveID, partnerID string) error {
	// Pre-check: block purge if the partner has any traceable history.
	var hasInteraction bool
	_ = s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM interactions WHERE collective_id=$1 AND caller_partner=$2::uuid LIMIT 1)`,
		collectiveID, partnerID).Scan(&hasInteraction)
	if hasInteraction {
		return errPurgeBlockedHistory
	}
	// discussion_messages.author_partner is the correct column (discussions.started_by
	// is the thread opener, but messages are the durable content that would orphan).
	var hasDiscussion bool
	_ = s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM discussion_messages WHERE author_partner=$2::uuid LIMIT 1)`,
		collectiveID, partnerID).Scan(&hasDiscussion)
	if hasDiscussion {
		return errPurgeBlockedHistory
	}
	var hasProject bool
	_ = s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM role_assignments WHERE scope_type='project' AND partner_id=$1::uuid LIMIT 1)`,
		partnerID).Scan(&hasProject)
	if hasProject {
		return errPurgeBlockedHistory
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Purging the account would take its grant with it (cascade).
	if err := keepOnePlatformModelAdmin(ctx, tx, collectiveID, partnerID); err != nil {
		return err
	}
	if err := clearExternalIdentities(ctx, tx, collectiveID, partnerID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`DELETE FROM partners WHERE collective_id=$1 AND id=$2::uuid`,
		collectiveID, partnerID)
	if err != nil {
		// Other tables (agents, consultancy_engagements, project_agents,
		// pending_interactions, integrations, role_assignments.granted_by, ...)
		// reference partners(id) without ON DELETE CASCADE. Rather than
		// enumerate every such table here (and re-drift the moment a new one
		// is added), treat any FK violation on the delete itself as the same
		// "still has history, deactivate instead" case as the pre-checks above.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return errPurgeBlockedHistory
		}
		return err
	}
	return tx.Commit(ctx)
}

// clearExternalIdentities takes a member out of the handle records before they
// are purged. Unproven links, email links and codes are deleted. A proof made
// through an integration is kept with no member, ended if it was not already, so
// a later holder of the handle is never credited with the earlier messages.
func clearExternalIdentities(ctx context.Context, tx pgx.Tx, collectiveID, partnerID string) error {
	for _, q := range []string{
		`DELETE FROM external_identity_challenges WHERE collective_id=$1 AND partner_id=$2::uuid`,
		`DELETE FROM external_identities
		 WHERE collective_id=$1 AND partner_id=$2::uuid AND (proven_at IS NULL OR adapter='email')`,
		`UPDATE external_identities
		 SET partner_id=NULL, ended_at=COALESCE(ended_at, now()), end_reason=COALESCE(end_reason, 'purged')
		 WHERE collective_id=$1 AND partner_id=$2::uuid`,
	} {
		if _, err := tx.Exec(ctx, q, collectiveID, partnerID); err != nil {
			return err
		}
	}
	return nil
}

// keepOnePlatformModelAdmin refuses, with errLastPlatformAdmin, to take the
// account out of use when it is the only active platform model admin.
func keepOnePlatformModelAdmin(ctx context.Context, tx pgx.Tx, collectiveID, partnerID string) error {
	if _, err := tx.Exec(ctx, auth.PlatformModelAdminLockSQL); err != nil {
		return err
	}
	last, err := auth.IsLastActivePlatformModelAdmin(ctx, tx.QueryRow, collectiveID, partnerID)
	if err != nil {
		return err
	}
	if last {
		return errLastPlatformAdmin
	}
	return nil
}

// sentinel errors for the offboarding paths (ADR-0142).
var (
	errAlreadyDeactivated  = offboardErr("already_deactivated")
	errNotDeactivated      = offboardErr("not_deactivated")
	errPurgeBlockedHistory = offboardErr("history_exists")
	errLastPlatformAdmin   = offboardErr("last_platform_admin")
)

type offboardErr string

func (e offboardErr) Error() string { return string(e) }

func (s pgxPartnerDB) SetPublicProfile(ctx context.Context, id string, enabled bool, tagline string) error {
	var tl any
	if tagline != "" {
		tl = tagline
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE collectives SET public_profile_enabled=$1, public_tagline=$2 WHERE id=$3`,
		enabled, tl, id)
	return err
}

func (s pgxPartnerDB) GetLivePollSeconds(ctx context.Context, id string) (int, error) {
	var secs int
	err := s.pool.QueryRow(ctx, `SELECT live_poll_seconds FROM collectives WHERE id=$1`, id).Scan(&secs)
	return secs, err
}

func (s pgxPartnerDB) SetLivePollSeconds(ctx context.Context, id string, seconds int) error {
	_, err := s.pool.Exec(ctx, `UPDATE collectives SET live_poll_seconds=$1 WHERE id=$2`, seconds, id)
	return err
}

func (s pgxPartnerDB) GetPartnerInviteTTLHours(ctx context.Context, id string) (int, error) {
	var hours int
	err := s.pool.QueryRow(ctx, `SELECT partner_invite_ttl_hours FROM collectives WHERE id=$1`, id).Scan(&hours)
	return hours, err
}

func (s pgxPartnerDB) SetPartnerInviteTTLHours(ctx context.Context, id string, hours int) error {
	_, err := s.pool.Exec(ctx, `UPDATE collectives SET partner_invite_ttl_hours=$1 WHERE id=$2`, hours, id)
	return err
}
