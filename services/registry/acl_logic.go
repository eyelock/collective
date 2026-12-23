// Pure ACL projection + explanation logic, extracted from the C2 handlers so
// it can be unit-tested without a database. All three functions build on the
// already-tested decideAccess (access.go); explainAccess additionally mirrors
// decideAccess's resolution order step-by-step, so the explanation it renders
// can never disagree with the decision.
package main

// buildACLDiff projects, for every partner, the access decision under the
// current vs a proposed ACL set — the data behind POST /acls/preview.
func buildACLDiff(current, proposed []ACLRow, partners []partnerRef, owner string) []aclDiffRow {
	diff := []aclDiffRow{}
	for _, p := range partners {
		bef := decideAccess(current, p.ID, owner)
		aft := decideAccess(proposed, p.ID, owner)
		diff = append(diff, aclDiffRow{
			PartnerID:    p.ID,
			Username:     p.Username,
			BeforeLevel:  bef.Level,
			AfterLevel:   aft.Level,
			BeforeReason: bef.Reason,
			AfterReason:  aft.Reason,
			Changed:      bef.Level != aft.Level,
		})
	}
	return diff
}

// buildEffective projects the current ACL decision for every partner — the
// data behind GET /acls/effective.
func buildEffective(rows []ACLRow, partners []partnerRef, owner string) []effectiveRow {
	out := []effectiveRow{}
	for _, p := range partners {
		d := decideAccess(rows, p.ID, owner)
		out = append(out, effectiveRow{
			PartnerID: p.ID,
			Username:  p.Username,
			Level:     d.Level,
			Reason:    d.Reason,
			Allowed:   d.Allowed,
		})
	}
	return out
}

// explainAccess builds the step-by-step resolution path for a single caller,
// in lock-step with decideAccess's order (partner-specific → owner override →
// open → default deny). The explanation behind POST /access/test.
func explainAccess(rows []ACLRow, caller, owner string) []decisionPathStep {
	path := []decisionPathStep{}
	partnerSubject := "partner:" + caller
	matchedPartner := false
	for _, row := range rows {
		if row.Subject == partnerSubject {
			path = append(path, decisionPathStep{
				Step: "partner-specific ACL", Matched: true,
				Detail: "subject=" + row.Subject + " level=" + row.Level,
			})
			matchedPartner = true
			break
		}
	}
	if !matchedPartner {
		path = append(path, decisionPathStep{
			Step: "partner-specific ACL", Matched: false,
			Detail: "no partner:<caller> row in this agent's ACL set",
		})
	}
	if !matchedPartner {
		if owner == caller {
			path = append(path, decisionPathStep{
				Step: "owner override", Matched: true,
				Detail: "caller is the agent's owner",
			})
		} else {
			path = append(path, decisionPathStep{
				Step: "owner override", Matched: false,
				Detail: "caller is not the agent's owner",
			})
			matchedOpen := false
			for _, row := range rows {
				if row.Subject == "open" {
					path = append(path, decisionPathStep{
						Step: "open ACL", Matched: true,
						Detail: "subject=open level=" + row.Level,
					})
					matchedOpen = true
					break
				}
			}
			if !matchedOpen {
				path = append(path, decisionPathStep{
					Step: "open ACL", Matched: false,
					Detail: "no open row in this agent's ACL set",
				})
				path = append(path, decisionPathStep{
					Step: "default deny", Matched: true,
					Detail: "no policy matched — caller is denied",
				})
			}
		}
	}
	return path
}
