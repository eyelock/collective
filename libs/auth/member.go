package auth

import (
	"context"
	"net/http"

	"github.com/google/uuid"
)

// MemberLookup reports whether partnerID is an active member of the collective:
// the partner row exists in it and is not deactivated. A verified token is not
// enough on its own, because it outlives a deactivation until it expires.
type MemberLookup func(ctx context.Context, partnerID, collectiveSlug string) (bool, error)

// SQLMemberLookup reads the partner row on every call, with no cache, so a
// deactivation takes effect on the next request. queryRow is a pgx pool's
// QueryRow; the type parameter keeps pgx out of this module.
func SQLMemberLookup[R interface{ Scan(...any) error }](queryRow func(context.Context, string, ...any) R) MemberLookup {
	return func(ctx context.Context, partnerID, collectiveSlug string) (bool, error) {
		// Not a UUID: no row can match, so refuse rather than fail the query.
		id, err := uuid.Parse(partnerID)
		if err != nil {
			return false, nil
		}
		var active bool
		err = queryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM partners p JOIN collectives c ON c.id = p.collective_id
			WHERE p.id = $1 AND c.slug = $2 AND p.deactivated_at IS NULL)`,
			id.String(), collectiveSlug).Scan(&active)
		if err != nil {
			return false, err
		}
		return active, nil
	}
}

// Admit applies the lookup to a verified token's identity. status 0 admits the
// request; otherwise it is the status to refuse with. A failed (or missing)
// lookup is a 503, not a 401: it must neither let the caller through nor sign
// them out. err is the lookup failure, for the caller to log.
func (l MemberLookup) Admit(ctx context.Context, partnerID, collectiveSlug string) (status int, reason string, err error) {
	if l == nil {
		return http.StatusServiceUnavailable, "account check unavailable", nil
	}
	active, err := l(ctx, partnerID, collectiveSlug)
	if err != nil {
		return http.StatusServiceUnavailable, "account check unavailable", err
	}
	if !active {
		return http.StatusUnauthorized, "account not active", nil
	}
	return 0, "", nil
}
