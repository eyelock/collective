package auth

import "context"

// The platform always keeps one active platform model admin (ADR-0150). The
// gateway (revoke) and the registry (deactivate, purge) each enforce it, in the
// transaction that makes the change.

// PlatformModelAdminLockSQL serialises those three changes for the rest of the
// transaction. Run it as its own statement, before the check, so the check sees
// what an earlier holder of the lock committed.
const PlatformModelAdminLockSQL = `SELECT pg_advisory_xact_lock(hashtext('platform_model_admins'))`

// IsLastActivePlatformModelAdmin reports whether the account is the only holder
// of the role who is not deactivated. queryRow is a pgx transaction's QueryRow.
// Both ids must be UUIDs.
func IsLastActivePlatformModelAdmin[R interface{ Scan(...any) error }](ctx context.Context, queryRow func(context.Context, string, ...any) R, collectiveID, partnerID string) (bool, error) {
	var last bool
	err := queryRow(ctx, `
		SELECT COALESCE(bool_and(a.collective_id = $1::uuid AND a.partner_id = $2::uuid), false)
		FROM platform_model_admins a
		JOIN partners p ON p.collective_id = a.collective_id AND p.id = a.partner_id
		WHERE p.deactivated_at IS NULL`,
		collectiveID, partnerID).Scan(&last)
	return last, err
}
