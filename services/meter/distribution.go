// Phase 3 C6 — cost distribution (FR46), flipped to true cost by ADR-0118.
//
// distribute() turns the collective's cost-distribution *policy* into a
// per-Partner split of REAL money: the basis is `Σ computed_cost` over the
// ADR-0117 llm_usage ledger, not the retired `interaction_count × unit_cost`
// proxy (ADR-0033 §1, superseded). It still carries each Partner's interaction
// count alongside the cost (from usage_aggregates) — the side-by-side volume
// signal a collective sanity-checks the flip against (ADR-0118 §6).
//
// A record the collective pays for (ADR-0156 §4, llm_usage.payer) is shared
// evenly, whatever the method and the concierge allocation.
//
// Every key_source (ADR-0119) is a billable bucket with its own markup, not a
// hard exclusion: a row's bill = its computed_cost × the multiplier for its
// key_source (platform=markup_multiplier, collective=collective_key_markup,
// partner=partner_key_markup). collective/partner default to 0 — the caller or
// collective already paid the vendor out-of-band — so they bill 0 today, but the
// true cost is always surfaced as an estimate (ADR-0118 §4). A "tax" later is a
// value change on the policy, not a model change.
//
// The policy is configured via the registry (billing:configure); the meter only
// reads it. Authorization is billing:read, enforced by asking the registry
// (ADR-0037) — RBAC authority stays in one place (ADR-0015).
//
// The handler depends on seams (distributionStore, collectiveResolver,
// svcclient.Caller) per ADR-0030 so its authz/dispatch/error branches are
// unit-tested with fakes; only the raw SQL in pgxDistributionStore is left to
// the E2E.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

// distributionPolicy is the cost-distribution policy (ADR-0118), read from the
// registry-owned cost_distribution_policy row. Each key_source has its own
// markup so a tax on collective/partner usage is a value change, not a rewrite.
type distributionPolicy struct {
	Method              string  // even | usage_proportional | agent_owner
	MarkupMultiplier    float64 // platform-key bucket (default 1.0 = pass-through)
	CollectiveKeyMarkup float64 // collective shared-key bucket (default 0.0)
	PartnerKeyMarkup    float64 // partner BYOK bucket (default 0.0)
	ConciergeAllocation string  // even | per_caller (concierge-borne pool, §3)
	Currency            string
}

// partnerCost is one Partner's share. Interactions is the volume signal (still
// from usage_aggregates, the §6 side-by-side); Cost is the BILLED amount
// (Σ computed_cost × per-key-source markup); TrueCost is the raw vendor cost
// (Σ computed_cost) surfaced always — so BYOK/collective usage that bills 0 still
// shows what it really cost (ADR-0118 §4).
type partnerCost struct {
	PartnerID    string  `json:"partner_id"`
	Username     string  `json:"username,omitempty"`
	Interactions int64   `json:"interactions"`
	Cost         float64 `json:"cost"`
	TrueCost     float64 `json:"true_cost"`
	// UnpricedCalls counts the Partner's ledger rows with no price, so a zero
	// cost reads "no price set", not free.
	UnpricedCalls int64 `json:"unpriced_calls"`
}

// partnerCostRow is the per-partner bucketed true cost (Σ computed_cost) from the
// llm_usage ledger, split by call site (agent-attributable owner_partner NOT
// NULL vs concierge owner_partner NULL, ADR-0117 §5) and key_source (ADR-0119).
// computeDistribution turns these into billed + true figures per the policy.
// An empty PartnerID collects the rows that name nobody to attribute to.
type partnerCostRow struct {
	PartnerID string
	Username  string
	// agent-attributable rows (owner_partner NOT NULL), split per `method`.
	AgentPlatform   float64
	AgentCollective float64
	AgentPartner    float64
	// concierge rows (owner_partner NULL), split per `concierge_cost_allocation`.
	ConciergePlatform   float64
	ConciergeCollective float64
	ConciergePartner    float64
	// rows the collective pays for (payer = 'collective'), always split evenly.
	// They are in neither of the two groups above.
	SharedPlatform   float64
	SharedCollective float64
	SharedPartner    float64
	// UnpricedCalls counts this partner's rows with priced_at IS NULL.
	UnpricedCalls int64
}

// distributionResult is the GET /v1/usage/distribution response.
type distributionResult struct {
	Method              string  `json:"method"`
	MarkupMultiplier    float64 `json:"markup_multiplier"`
	CollectiveKeyMarkup float64 `json:"collective_key_markup"`
	PartnerKeyMarkup    float64 `json:"partner_key_markup"`
	ConciergeAllocation string  `json:"concierge_cost_allocation"`
	Currency            string  `json:"currency"`
	TotalInteractions   int64   `json:"total_interactions"`
	TotalCost           float64 `json:"total_cost"`      // billed (Σ cost × markup)
	TotalTrueCost       float64 `json:"total_true_cost"` // raw vendor cost (Σ computed_cost)
	// UnpricedCalls counts ledger rows with no price-book match (priced_at IS
	// NULL) over the window. A $0 true cost with UnpricedCalls > 0 means
	// "unknown rate", NOT "free" — without this the split would show a clean $0
	// for usage we simply couldn't price (mirrors costResult.UnpricedCalls).
	UnpricedCalls int64         `json:"unpriced_calls"`
	Partners      []partnerCost `json:"partners"`
	// UnattributedCost / UnattributedTrueCost are the part of TotalCost /
	// TotalTrueCost that no Partner row carries: ledger rows naming nobody to
	// bill (partnerCostRow.PartnerID empty) that no even split shared out.
	UnattributedCost     float64 `json:"unattributed_cost"`
	UnattributedTrueCost float64 `json:"unattributed_true_cost"`
}

// conciergeAllocationOrDefault normalises the dial; anything but the explicit
// per_caller opt-in is the even co-op default.
func conciergeAllocationOrDefault(s string) string {
	if s == "per_caller" {
		return "per_caller"
	}
	return "even"
}

// computeDistribution is the pure split (ADR-0118). It merges the per-partner
// true-cost buckets (from llm_usage) with the per-partner interaction counts
// (from usage_aggregates, the §6 volume signal) and applies the policy:
//
//   - method splits the agent-attributable pool: usage_proportional / agent_owner
//     give each Partner their own rows; even spreads the pool across participants.
//   - concierge_cost_allocation splits the concierge pool: per_caller attributes
//     to the triggering caller; even (default) spreads it across participants.
//   - the pool the collective pays for is spread across participants under every
//     method and allocation.
//   - each key_source bucket bills at its markup; TrueCost is the raw
//     Σ computed_cost surfaced regardless of markup (BYOK/collective transparency).
//
// Participating Partners (the even-split divisor) are those with any ledger
// attribution this period — the partners returned in costRows. A row with an
// empty PartnerID is cost nobody can be billed for: it is not a participant, an
// even split shares its pool among those who are, and otherwise it is reported
// as unattributed, so it is never dropped from the totals.
func computeDistribution(p distributionPolicy, costRows []partnerCostRow, interactions []partnerCost) distributionResult {
	n := 0

	// Pools (Σ over all rows), per call-site bucket — what an even split shares.
	var agentPlat, agentColl, agentPart float64
	var concPlat, concColl, concPart float64
	var sharedPlat, sharedColl, sharedPart float64
	for _, r := range costRows {
		if r.PartnerID != "" {
			n++
		}
		agentPlat += r.AgentPlatform
		agentColl += r.AgentCollective
		agentPart += r.AgentPartner
		concPlat += r.ConciergePlatform
		concColl += r.ConciergeCollective
		concPart += r.ConciergePartner
		sharedPlat += r.SharedPlatform
		sharedColl += r.SharedCollective
		sharedPart += r.SharedPartner
	}

	type acc struct {
		username     string
		interactions int64
		billed       float64
		trueCost     float64
		unpriced     int64
	}
	order := []string{}
	m := map[string]*acc{}
	get := func(id, username string) *acc {
		a, ok := m[id]
		if !ok {
			a = &acc{username: username}
			m[id] = a
			order = append(order, id)
		} else if a.username == "" && username != "" {
			a.username = username
		}
		return a
	}

	even := p.Method == "even"
	conciergeEven := conciergeAllocationOrDefault(p.ConciergeAllocation) == "even"

	var unattributedBilled, unattributedTrue float64
	bill := func(plat, coll, part float64) float64 {
		return plat*p.MarkupMultiplier + coll*p.CollectiveKeyMarkup + part*p.PartnerKeyMarkup
	}

	for _, r := range costRows {
		if r.PartnerID == "" {
			// A pool that is split evenly has already reached the participants.
			var plat, coll, part float64
			if !even || n == 0 {
				plat, coll, part = r.AgentPlatform, r.AgentCollective, r.AgentPartner
			}
			if !conciergeEven || n == 0 {
				plat, coll, part = plat+r.ConciergePlatform, coll+r.ConciergeCollective, part+r.ConciergePartner
			}
			if n == 0 {
				plat, coll, part = plat+r.SharedPlatform, coll+r.SharedCollective, part+r.SharedPartner
			}
			unattributedTrue += plat + coll + part
			unattributedBilled += bill(plat, coll, part)
			continue
		}
		a := get(r.PartnerID, r.Username)
		// A call's count stays with whoever it is attributed to; the even
		// split shares money, and an unpriced call carries none.
		a.unpriced += r.UnpricedCalls

		// Agent-attributable true cost for this partner.
		aPlat, aColl, aPart := r.AgentPlatform, r.AgentCollective, r.AgentPartner
		if even && n > 0 {
			aPlat, aColl, aPart = agentPlat/float64(n), agentColl/float64(n), agentPart/float64(n)
		}
		// Concierge-borne true cost for this partner.
		cPlat, cColl, cPart := r.ConciergePlatform, r.ConciergeCollective, r.ConciergePartner
		if conciergeEven && n > 0 {
			cPlat, cColl, cPart = concPlat/float64(n), concColl/float64(n), concPart/float64(n)
		}

		plat, coll, part := aPlat+cPlat, aColl+cColl, aPart+cPart
		if n > 0 {
			plat += sharedPlat / float64(n)
			coll += sharedColl / float64(n)
			part += sharedPart / float64(n)
		}
		a.trueCost += plat + coll + part
		a.billed += bill(plat, coll, part)
	}

	for _, ir := range interactions {
		get(ir.PartnerID, ir.Username).interactions += ir.Interactions
	}

	out := distributionResult{
		Method:              p.Method,
		MarkupMultiplier:    p.MarkupMultiplier,
		CollectiveKeyMarkup: p.CollectiveKeyMarkup,
		PartnerKeyMarkup:    p.PartnerKeyMarkup,
		ConciergeAllocation: conciergeAllocationOrDefault(p.ConciergeAllocation),
		Currency:            p.Currency,
		Partners:            make([]partnerCost, 0, len(order)),

		TotalCost:            unattributedBilled,
		TotalTrueCost:        unattributedTrue,
		UnattributedCost:     unattributedBilled,
		UnattributedTrueCost: unattributedTrue,
	}
	for _, id := range order {
		a := m[id]
		out.TotalInteractions += a.interactions
		out.TotalCost += a.billed
		out.TotalTrueCost += a.trueCost
		out.Partners = append(out.Partners, partnerCost{
			PartnerID:    id,
			Username:     a.username,
			Interactions: a.interactions,
			Cost:         a.billed,
			TrueCost:     a.trueCost,

			UnpricedCalls: a.unpriced,
		})
	}
	return out
}

// --- seams (ADR-0030) -------------------------------------------------------

// collectiveResolver maps a verified slug to the collective UUID.
// *collectiveCache satisfies it; tests use a fake.
type collectiveResolver interface {
	resolve(ctx context.Context, slug string) (string, error)
}

// distributionStore is the data-access seam for the policy + usage/cost reads.
type distributionStore interface {
	// GetPolicy returns the collective's cost-distribution policy. An
	// unconfigured collective gets the cost-sharing defaults (usage_proportional,
	// markup 1.0, collective/partner markups 0, concierge even, USD).
	GetPolicy(ctx context.Context, collectiveID string) (distributionPolicy, error)
	// PartnerUsage returns per-Partner interaction totals (the §6 volume signal,
	// from usage_aggregates); for agent_owner the totals attribute to each agent's
	// owner, otherwise to the caller (associate usage folds to the introducer).
	PartnerUsage(ctx context.Context, collectiveID, method string) ([]partnerCost, error)
	// PartnerCost returns per-Partner bucketed true cost (Σ computed_cost from the
	// llm_usage ledger), split by call site and key_source, attributed per method.
	PartnerCost(ctx context.Context, collectiveID, method string, since time.Time) ([]partnerCostRow, error)
	// UnpricedCalls counts llm_usage rows over the window with no price-book match
	// (priced_at IS NULL), so a $0 split reads as "unknown rate", not "free".
	UnpricedCalls(ctx context.Context, collectiveID string, since time.Time) (int64, error)
}

// partnerUsageSQL picks the interaction-aggregation query for a method (the §6
// volume signal). agent_owner attributes usage to each agent's owner; everything
// else to the caller — except an Associate's interactions, which fold into their
// introducing Partner (ADR-0046: a scoped guest's capability cost is borne by the
// Partner who introduced them, resolved at query time over the network_membership
// edge, so the per-actor usage_aggregates rows stay truthful). agent_owner is
// unaffected: an Associate calling a Partner's shared agent already bills that
// owner. A collective-owned agent has no owner (ADR-0094), so its usage takes the
// owner stamped on the aggregate, which is the caller, as its cost does in the
// ledger. Pure (no DB) so the branch is unit-tested; the execution is E2E-covered.
func partnerUsageSQL(method string) string {
	if method == "agent_owner" {
		return `
			SELECT COALESCE(a.owner_partner, ua.owner_partner)::text,
			       COALESCE(p.username, ''), SUM(ua.interaction_count)::bigint
			FROM usage_aggregates ua
			JOIN agents a       ON a.id = ua.agent_id
			LEFT JOIN partners p ON p.id = COALESCE(a.owner_partner, ua.owner_partner)
			WHERE ua.collective_id = $1::uuid
			GROUP BY COALESCE(a.owner_partner, ua.owner_partner), p.username
			ORDER BY SUM(ua.interaction_count) DESC`
	}
	return `
			SELECT COALESCE(nm.introducer_partner_id, ua.caller_partner)::text,
			       COALESCE(p.username, ''), SUM(ua.interaction_count)::bigint
			FROM usage_aggregates ua
			LEFT JOIN network_membership nm
			  ON nm.member_partner_id = ua.caller_partner
			 AND nm.tier = 'associate' AND nm.status = 'active'
			LEFT JOIN partners p ON p.id = COALESCE(nm.introducer_partner_id, ua.caller_partner)
			WHERE ua.collective_id = $1::uuid
			GROUP BY COALESCE(nm.introducer_partner_id, ua.caller_partner), p.username
			ORDER BY SUM(ua.interaction_count) DESC`
}

// partnerCostSQL picks the true-cost aggregation query for a method (the
// distribution basis, ADR-0118 §1). It sums computed_cost from the llm_usage
// ledger into nine buckets per partner: {agent-attributable, concierge, paid by
// the collective} × {platform, collective, partner} key_source. computed_cost is NUMERIC → cast
// ::float8 for the wire (the pgx numeric trap). The bucket projection is the same
// for every method; only the partner a row attributes to changes:
//   - agent_owner: agent rows (owner_partner NOT NULL) attribute to the owner;
//     concierge rows still attribute to the caller.
//   - usage_proportional / even: every row attributes to the caller (the even
//     split is applied in Go over the per-caller rows).
//
// A row can name nobody (the ledger's owner and caller columns are nullable); its
// partner_id comes back empty, never NULL, so the row is still summed.
//
// In both, an Associate's caller-attributed usage folds into their introducing
// Partner (ADR-0046/0049). Pure (no DB) so the shape is unit-tested; the
// execution in pgxDistributionStore is E2E-covered.
// distributionKeySources is the canonical set of key_source values the
// true-cost buckets below split on. It MUST stay in lockstep with the DB CHECK
// constraint on llm_usage.key_source — if a new key_source is added to the
// migration without a matching bucket here (and a markup in computeDistribution),
// rows with that source silently vanish from distribution while /v1/usage/cost
// still counts them. TestDistributionKeySourcesMatchMigration fails the build if
// the two diverge, turning that silent money-loss into a loud failure.
var distributionKeySources = []string{"platform", "collective", "partner"}

func partnerCostSQL(method string) string {
	const buckets = `
			COALESCE(SUM(CASE WHEN u.payer IS DISTINCT FROM 'collective' AND u.owner_partner IS NOT NULL AND u.key_source = 'platform'   THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer IS DISTINCT FROM 'collective' AND u.owner_partner IS NOT NULL AND u.key_source = 'collective' THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer IS DISTINCT FROM 'collective' AND u.owner_partner IS NOT NULL AND u.key_source = 'partner'    THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer IS DISTINCT FROM 'collective' AND u.owner_partner IS NULL     AND u.key_source = 'platform'   THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer IS DISTINCT FROM 'collective' AND u.owner_partner IS NULL     AND u.key_source = 'collective' THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer IS DISTINCT FROM 'collective' AND u.owner_partner IS NULL     AND u.key_source = 'partner'    THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer = 'collective'                                                AND u.key_source = 'platform'   THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer = 'collective'                                                AND u.key_source = 'collective' THEN u.computed_cost ELSE 0 END), 0)::float8,
			COALESCE(SUM(CASE WHEN u.payer = 'collective'                                                AND u.key_source = 'partner'    THEN u.computed_cost ELSE 0 END), 0)::float8,
			COUNT(*) FILTER (WHERE u.priced_at IS NULL)::bigint`

	if method == "agent_owner" {
		return `
			SELECT
				COALESCE((CASE WHEN u.owner_partner IS NULL
				      THEN COALESCE(nm.introducer_partner_id, u.caller_partner)
				      ELSE u.owner_partner END)::text, '') AS partner_id,
				COALESCE(p.username, ''),` + buckets + `
			FROM llm_usage u
			LEFT JOIN network_membership nm
			  ON nm.member_partner_id = u.caller_partner
			 AND nm.tier = 'associate' AND nm.status = 'active'
			LEFT JOIN partners p ON p.id = (CASE WHEN u.owner_partner IS NULL
			      THEN COALESCE(nm.introducer_partner_id, u.caller_partner)
			      ELSE u.owner_partner END)
			WHERE u.collective_id = $1::uuid
			  AND ($2::timestamptz IS NULL OR u.occurred_at >= $2)
			GROUP BY 1, p.username
			ORDER BY 1`
	}
	return `
			SELECT
				COALESCE(COALESCE(nm.introducer_partner_id, u.caller_partner)::text, '') AS partner_id,
				COALESCE(p.username, ''),` + buckets + `
			FROM llm_usage u
			LEFT JOIN network_membership nm
			  ON nm.member_partner_id = u.caller_partner
			 AND nm.tier = 'associate' AND nm.status = 'active'
			LEFT JOIN partners p ON p.id = COALESCE(nm.introducer_partner_id, u.caller_partner)
			WHERE u.collective_id = $1::uuid
			  AND ($2::timestamptz IS NULL OR u.occurred_at >= $2)
			GROUP BY 1, p.username
			ORDER BY 1`
}

// --- handler ----------------------------------------------------------------

// distributionAPI wires the GET /v1/usage/distribution handler to its seams.
type distributionAPI struct {
	store       distributionStore
	registry    svcclient.Caller
	collectives collectiveResolver
	logger      *slog.Logger
}

// newDistributionAPI assembles the handler from its dependencies. Kept as a
// constructor so main() stays declarative and the wiring is exercised in tests.
func newDistributionAPI(store distributionStore, registry svcclient.Caller, collectives collectiveResolver, logger *slog.Logger) distributionAPI {
	return distributionAPI{store: store, registry: registry, collectives: collectives, logger: logger}
}

// handle serves GET /v1/usage/distribution[?since=YYYY-MM-DD]: resolve collective →
// check billing:read via the registry → read policy + true cost + interactions →
// compute the split.
func (a distributionAPI) handle(w http.ResponseWriter, r *http.Request) {
	slug := collectiveSlugFromContext(r.Context())
	cid, err := a.collectives.resolve(r.Context(), slug)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id: " + err.Error()})
		return
	}
	caller := callerFromContext(r.Context())
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")

	allowed, err := checkBillingRead(r.Context(), a.registry, bearer, caller, cid)
	if err != nil {
		a.logger.Error("billing authz check failed", "err", err)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "authorization check failed"})
		return
	}
	if !allowed {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "missing permission: billing:read"})
		return
	}

	policy, err := a.store.GetPolicy(r.Context(), cid)
	if err != nil {
		a.logger.Error("policy read failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "policy read failed"})
		return
	}
	since := parseSince(r.URL.Query().Get("since"))
	costRows, err := a.store.PartnerCost(r.Context(), cid, policy.Method, since)
	if err != nil {
		a.logger.Error("distribution cost query failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "cost query failed"})
		return
	}
	interactionRows, err := a.store.PartnerUsage(r.Context(), cid, policy.Method)
	if err != nil {
		a.logger.Error("distribution usage query failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "usage query failed"})
		return
	}
	result := computeDistribution(policy, costRows, interactionRows)
	// Surface unpriced usage so a $0 split reads as "unknown rate", not "free".
	// Best-effort: a miss here must not fail the whole distribution read.
	if unpriced, uerr := a.store.UnpricedCalls(r.Context(), cid, since); uerr != nil {
		a.logger.Error("distribution unpriced count failed", "err", uerr)
	} else {
		result.UnpricedCalls = unpriced
	}
	respondJSON(w, http.StatusOK, result)
}

// checkBillingRead asks the registry whether the caller holds billing:read at
// collective scope, forwarding the caller's own bearer token (ADR-0037).
func checkBillingRead(ctx context.Context, registry svcclient.Caller, bearer, partnerID, collectiveID string) (bool, error) {
	m, err := registry.GetJSON(ctx, "/v1/permissions/check", svcclient.Identity{
		Bearer: bearer,
		Query: url.Values{
			"partner_id": {partnerID},
			"permission": {"billing:read"},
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
