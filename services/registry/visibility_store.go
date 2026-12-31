// visibility_store.go — relationship-scoped member visibility (ADR-0099).
//
// One rule, applied symmetrically: member A sees Associate B iff A introduced B
// (live network_membership edge) or A and B share an ACTIVE project. Partners
// see each other collective-wide. Standing distinguishes a live Associate from
// a graduated Partner: nomination-approve also flips the edge to 'removed'
// (nominations_store.go), so 'former' = removed edge with NO approved
// nomination — those members are hidden from every non-admin read.
package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// memberNameRow is a names-only member entry for rendering history (ADR-0099
// §3: lapse freezes, it does not erase — names keep resolving).
type memberNameRow struct {
	PartnerID   string `json:"partner_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

// visibilityDB answers the ADR-0099 standing/visibility questions. A seam so
// handlers can be unit-tested with a fake; the SQL itself is E2E-owned.
type visibilityDB interface {
	// Standing reports 'partner', 'associate' (live edge) or 'former' (removed
	// edge, never graduated) for a member.
	Standing(ctx context.Context, collectiveID, partnerID string) (string, error)
	// Deactivated reports whether a member has been deactivated (ADR-0142). A
	// member with no row in the collective counts as deactivated.
	Deactivated(ctx context.Context, collectiveID, partnerID string) (bool, error)
	// VisibleTo reports whether target is openable to viewer — the pairwise
	// form of the /v1/members filter, used by the gateway initiation guard.
	// Associate↔associate is openable only within one Partner Bubble (same
	// introducer); cross-bubble pairs are walled even on a shared project
	// (rosters render them; contact stays partner-mediated).
	VisibleTo(ctx context.Context, collectiveID, viewerID, targetID string) (bool, error)
	// IsIntroducer reports whether introducer holds the live associate edge for
	// member — bringing an Associate into a project is the introducer's act.
	IsIntroducer(ctx context.Context, collectiveID, introducerID, memberID string) (bool, error)
	// MemberNames lists the names the caller has legitimately encountered:
	// current visibility plus any-status edges and any-status shared projects.
	MemberNames(ctx context.Context, collectiveID, callerID string, isAdmin bool) ([]memberNameRow, error)
}

type pgxVisibilityDB struct {
	pool *pgxpool.Pool
}

func (s pgxVisibilityDB) Standing(ctx context.Context, collectiveID, partnerID string) (string, error) {
	var standing string
	err := s.pool.QueryRow(ctx, `
		SELECT CASE
		  WHEN EXISTS (SELECT 1 FROM network_membership nm
		               WHERE nm.collective_id = $1 AND nm.member_partner_id = $2::uuid
		                 AND nm.tier = 'associate' AND nm.status = 'active') THEN 'associate'
		  WHEN EXISTS (SELECT 1 FROM network_membership nm
		               WHERE nm.collective_id = $1 AND nm.member_partner_id = $2::uuid
		                 AND nm.tier = 'associate')
		       AND NOT EXISTS (SELECT 1 FROM nominations n
		               WHERE n.collective_id = $1 AND n.associate_partner_id = $2::uuid
		                 AND n.status = 'approved') THEN 'former'
		  ELSE 'partner' END
	`, collectiveID, partnerID).Scan(&standing)
	return standing, err
}

func (s pgxVisibilityDB) Deactivated(ctx context.Context, collectiveID, partnerID string) (bool, error) {
	var deactivated bool
	err := s.pool.QueryRow(ctx, `
		SELECT NOT EXISTS (SELECT 1 FROM partners
		                   WHERE collective_id = $1 AND id = $2::uuid AND deactivated_at IS NULL)
	`, collectiveID, partnerID).Scan(&deactivated)
	return deactivated, err
}

func (s pgxVisibilityDB) VisibleTo(ctx context.Context, collectiveID, viewerID, targetID string) (bool, error) {
	if viewerID == targetID {
		return true, nil
	}
	var visible bool
	// Standing pair first; then the relationship clauses. The shared-project
	// clause is tier-asymmetric on purpose: associate↔associate co-members are
	// roster-visible but not openable (ADR-0099 §5), and the standing CASE
	// already excludes that pair before the EXISTS runs.
	err := s.pool.QueryRow(ctx, `
		WITH pair AS (
		  SELECT
		    (SELECT CASE
		       WHEN EXISTS (SELECT 1 FROM network_membership nm
		                    WHERE nm.collective_id = $1 AND nm.member_partner_id = $2::uuid
		                      AND nm.tier = 'associate' AND nm.status = 'active') THEN 'associate'
		       WHEN EXISTS (SELECT 1 FROM network_membership nm
		                    WHERE nm.collective_id = $1 AND nm.member_partner_id = $2::uuid AND nm.tier = 'associate')
		            AND NOT EXISTS (SELECT 1 FROM nominations n
		                    WHERE n.collective_id = $1 AND n.associate_partner_id = $2::uuid AND n.status = 'approved') THEN 'former'
		       ELSE 'partner' END) AS viewer,
		    (SELECT CASE
		       WHEN EXISTS (SELECT 1 FROM network_membership nm
		                    WHERE nm.collective_id = $1 AND nm.member_partner_id = $3::uuid
		                      AND nm.tier = 'associate' AND nm.status = 'active') THEN 'associate'
		       WHEN EXISTS (SELECT 1 FROM network_membership nm
		                    WHERE nm.collective_id = $1 AND nm.member_partner_id = $3::uuid AND nm.tier = 'associate')
		            AND NOT EXISTS (SELECT 1 FROM nominations n
		                    WHERE n.collective_id = $1 AND n.associate_partner_id = $3::uuid AND n.status = 'approved') THEN 'former'
		       ELSE 'partner' END) AS target
		)
		SELECT CASE
		  WHEN pair.viewer = 'former' OR pair.target = 'former' THEN false
		  WHEN pair.viewer = 'partner' AND pair.target = 'partner' THEN true
		  WHEN pair.viewer = 'associate' AND pair.target = 'associate' THEN
		    -- one Partner Bubble: both live edges hang off the same introducer
		    EXISTS (SELECT 1 FROM network_membership nm1
		            JOIN network_membership nm2 ON nm2.introducer_partner_id = nm1.introducer_partner_id
		                                       AND nm2.collective_id = nm1.collective_id
		            WHERE nm1.collective_id = $1
		              AND nm1.member_partner_id = $2::uuid AND nm2.member_partner_id = $3::uuid
		              AND nm1.tier = 'associate' AND nm2.tier = 'associate'
		              AND nm1.status = 'active' AND nm2.status = 'active')
		  ELSE (
		    EXISTS (SELECT 1 FROM network_membership nm
		            WHERE nm.collective_id = $1 AND nm.tier = 'associate' AND nm.status = 'active'
		              AND ((nm.introducer_partner_id = $2::uuid AND nm.member_partner_id = $3::uuid)
		                OR (nm.introducer_partner_id = $3::uuid AND nm.member_partner_id = $2::uuid)))
		    OR EXISTS (SELECT 1 FROM role_assignments ra1
		               JOIN role_assignments ra2 ON ra2.scope_type = 'project' AND ra2.scope_id = ra1.scope_id
		               JOIN projects pr ON pr.id = ra1.scope_id AND pr.collective_id = $1 AND pr.status = 'active'
		               WHERE ra1.scope_type = 'project'
		                 AND ra1.partner_id = $2::uuid AND ra2.partner_id = $3::uuid)
		  )
		END FROM pair
	`, collectiveID, viewerID, targetID).Scan(&visible)
	return visible, err
}

func (s pgxVisibilityDB) IsIntroducer(ctx context.Context, collectiveID, introducerID, memberID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM network_membership nm
		               WHERE nm.collective_id = $1
		                 AND nm.introducer_partner_id = $2::uuid
		                 AND nm.member_partner_id = $3::uuid
		                 AND nm.tier = 'associate' AND nm.status = 'active')
	`, collectiveID, introducerID, memberID).Scan(&ok)
	return ok, err
}

func (s pgxVisibilityDB) MemberNames(ctx context.Context, collectiveID, callerID string, isAdmin bool) ([]memberNameRow, error) {
	// Historical counterparty set: names render for everyone the caller could
	// ever have interacted with — partner↔partner pairs, any-status edges, and
	// any-status shared projects — but never the rest of the collective. This
	// is an id→name read for ids the caller already holds, not an enumeration
	// of structure (no tier, no visibility, no profile fields).
	rows, err := s.pool.Query(ctx, `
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
		)
		SELECT p.id::text, p.username, p.display_name
		FROM partners p
		JOIN standing st ON st.id = p.id
		WHERE p.collective_id = $1
		  AND (
		    $3
		    OR p.id = $2::uuid
		    OR (st.tier = 'partner' AND (SELECT tier FROM standing WHERE id = $2::uuid) = 'partner')
		    OR EXISTS (SELECT 1 FROM network_membership nm
		               WHERE nm.collective_id = $1 AND nm.tier = 'associate'
		                 AND ((nm.introducer_partner_id = $2::uuid AND nm.member_partner_id = p.id)
		                   OR (nm.introducer_partner_id = p.id AND nm.member_partner_id = $2::uuid)))
		    OR EXISTS (SELECT 1 FROM role_assignments ra1
		               JOIN role_assignments ra2 ON ra2.scope_type = 'project' AND ra2.scope_id = ra1.scope_id
		               JOIN projects pr ON pr.id = ra1.scope_id AND pr.collective_id = $1
		               WHERE ra1.scope_type = 'project'
		                 AND ra1.partner_id = $2::uuid AND ra2.partner_id = p.id)
		    OR EXISTS (SELECT 1 FROM network_membership nm1
		               JOIN network_membership nm2 ON nm2.introducer_partner_id = nm1.introducer_partner_id
		                                          AND nm2.collective_id = nm1.collective_id
		               WHERE nm1.collective_id = $1
		                 AND nm1.member_partner_id = $2::uuid AND nm2.member_partner_id = p.id
		                 AND nm1.tier = 'associate' AND nm2.tier = 'associate')
		  )
		ORDER BY p.username
	`, collectiveID, callerID, isAdmin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memberNameRow
	for rows.Next() {
		var row memberNameRow
		if err := rows.Scan(&row.PartnerID, &row.Username, &row.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
