// Who sees which usage and analytics rows (ADR-0037, ADR-0040). An admin
// (collective:admin) sees every agent in the collective. A member sees the
// agents they own and the collective-owned agents; in /v1/usage a member also
// sees their own calls to other members' agents.
package main

import (
	"context"
	"net/url"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

// viewer is the caller as the usage and analytics queries see them. The zero
// value is not an admin, so a missing field never widens what is returned.
type viewer struct {
	partnerID string
	admin     bool
}

// usageVisibility and analyticsVisibility are the member conditions; "$?" is
// the viewer's partner id. Both need the agents table joined as "a". Ownership
// is the agent's current owner (a.owner_partner), not the copy on the usage row.
const (
	analyticsVisibility = "(a.owner_partner = $?::uuid OR a.owner_scope = 'collective')"
	usageVisibility     = "(ua.caller_partner = $?::uuid OR a.owner_partner = $?::uuid OR a.owner_scope = 'collective')"
)

// restrict appends cond and the viewer's id, unless the viewer is an admin.
func (v viewer) restrict(cond string, conds []string, args []any) ([]string, []any) {
	if v.admin {
		return conds, args
	}
	args = append(args, v.partnerID)
	return append(conds, strings.ReplaceAll(cond, "$?", "$"+itoa(len(args)))), args
}

// checkPermission asks the registry whether partnerID holds a collective-scoped
// permission, forwarding the caller's own token (ADR-0037).
func checkPermission(ctx context.Context, registry svcclient.Caller, bearer, partnerID, collectiveID, permission string) (bool, error) {
	m, err := registry.GetJSON(ctx, "/v1/permissions/check", svcclient.Identity{
		Bearer: bearer,
		Query: url.Values{
			"partner_id": {partnerID},
			"permission": {permission},
			"scope_type": {"collective"},
			"scope_id":   {collectiveID},
		},
	})
	if err != nil {
		return false, err
	}
	allowed, _ := m["allowed"].(bool)
	return allowed, nil
}
