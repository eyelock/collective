// Pure ACL resolution. Extracted from resolveAccess so it can be unit-tested
// without a database — see access_test.go for the table of cases.
package main

import "strings"

// ACLRow is the projection of one row from agent_acls that the resolver cares
// about. Decoupled from the DB driver to keep decideAccess a pure function.
type ACLRow struct {
	Subject string // "open" | "collective" | "partner:<uuid>"
	Level   string // "full" | "bounded" | "denied"
}

// aclRowsForStanding narrows an agent's ACL rows to what the caller's
// ADR-0099 standing may honor. A full Partner sees every rung; an Associate's
// reach is exactly the partner-specific grants minted for them (project
// shares) — 'open' rows and the owner rung never admit them. 'former' keeps
// nothing.
func aclRowsForStanding(rows []ACLRow, standing, caller string) []ACLRow {
	if standing == "partner" {
		return rows
	}
	partnerSubject := "partner:" + caller
	var out []ACLRow
	for _, r := range rows {
		if standing == "associate" && r.Subject == partnerSubject {
			out = append(out, r)
		}
	}
	return out
}

// What memberAccess answers.
const (
	accessEveryone     = "everyone"
	accessNamedMembers = "named_members"
	accessNobody       = "nobody"
)

// memberAccess says whether members other than the owner can ask an agent today
// (ADR-0177 §4): every member, with no grant of their own; only members named in
// a grant; or nobody. It asks decideAccess, so a rule that stops resolving shows
// here too. A bounded grant lets a member probe the agent, not ask it.
func memberAccess(rows []ACLRow, owner string) string {
	asks := func(caller string) bool {
		d := decideAccess(rows, caller, owner)
		return d.Allowed && d.Level != "bounded"
	}
	if asks("a-member-with-no-grant") {
		return accessEveryone
	}
	for _, r := range rows {
		if id, ok := strings.CutPrefix(r.Subject, "partner:"); ok && id != owner && asks(id) {
			return accessNamedMembers
		}
	}
	return accessNobody
}

// decideAccess applies the canonical resolution order to an agent's full set
// of ACL rows. Most specific wins:
//
//  1. Explicit partner ACL (subject = "partner:<caller_uuid>")
//  2. Owner override (caller == owner)
//  3. Collective ACL (subject = "collective" — every member)
//  4. Open ACL (subject = "open")
//  5. Default deny
//
// Returning a non-allowed decision is always safe — the caller (the gateway)
// will short-circuit before invoking the agent.
func decideAccess(rows []ACLRow, caller, owner string) AccessDecision {
	partnerSubject := "partner:" + caller

	// 1. Explicit partner ACL
	for _, r := range rows {
		if r.Subject != partnerSubject {
			continue
		}
		if r.Level == "denied" {
			return AccessDecision{Allowed: false, Level: "denied", Reason: "partner-specific deny"}
		}
		return AccessDecision{Allowed: true, Level: r.Level, Reason: "partner-specific " + r.Level}
	}

	// 2. Owner override (only fires when no partner-specific row exists)
	if owner == caller {
		return AccessDecision{Allowed: true, Level: "owner", Reason: "owner"}
	}

	// 3. Collective ACL — "every member of the collective". A caller that reaches
	//    decideAccess at partner standing IS a member (Associates are narrowed to
	//    their own minted grants upstream, so this never widens to them). Without
	//    this branch a "collective · every member" grant — the default for
	//    collective-owned agents like the concierge's music agents — matched
	//    nothing and denied everyone with "no policy match", making those agents
	//    unreachable despite a full grant.
	for _, r := range rows {
		if r.Subject != "collective" {
			continue
		}
		if r.Level == "denied" {
			return AccessDecision{Allowed: false, Level: "denied", Reason: "collective deny"}
		}
		return AccessDecision{Allowed: true, Level: r.Level, Reason: "collective " + r.Level}
	}

	// 4. Open ACL
	for _, r := range rows {
		if r.Subject != "open" {
			continue
		}
		if r.Level == "denied" {
			return AccessDecision{Allowed: false, Level: "denied", Reason: "open deny"}
		}
		return AccessDecision{Allowed: true, Level: r.Level, Reason: "open " + r.Level}
	}

	// 5. Default deny
	return AccessDecision{Allowed: false, Level: "denied", Reason: "no policy match"}
}
