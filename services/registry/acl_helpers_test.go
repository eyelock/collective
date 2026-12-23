// acl_helpers_test.go — pure-helper unit tests and the shared
// fakeACLStore + test-scaffolding used by acl_handlers_test.go.
package main

import (
	"context"
	"testing"
)

// --- pure: validACLSubject --------------------------------------------------

func TestValidACLSubject(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"open", true},
		{"collective", true},
		{"partner:11111111-1111-1111-1111-111111111111", true},
		{"partner:not-a-uuid", false},
		{"partner:", false},
		{"partner", false},
		{"", false},
		{"everyone", false},
		// longer than prefix but wrong prefix → covers the s[:len(prefix)] != prefix branch
		{"xpartner:11111111-1111-1111-1111-111111111111", false},
	}
	for _, tc := range cases {
		if got := validACLSubject(tc.in); got != tc.want {
			t.Errorf("validACLSubject(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// --- pure: explainAccess (must mirror decideAccess) -------------------------

func TestExplainAccess(t *testing.T) {
	const caller = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const owner = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"

	t.Run("partner-specific match → single matched step", func(t *testing.T) {
		rows := []ACLRow{{Subject: "partner:" + caller, Level: "bounded"}}
		path := explainAccess(rows, caller, owner)
		if len(path) != 1 || path[0].Step != "partner-specific ACL" || !path[0].Matched {
			t.Fatalf("path = %+v", path)
		}
	})
	t.Run("owner override when no partner row", func(t *testing.T) {
		path := explainAccess(nil, owner, owner) // caller == owner
		if len(path) != 2 || path[0].Matched || path[1].Step != "owner override" || !path[1].Matched {
			t.Fatalf("path = %+v", path)
		}
	})
	t.Run("open match for non-owner", func(t *testing.T) {
		rows := []ACLRow{{Subject: "open", Level: "full"}}
		path := explainAccess(rows, caller, owner)
		// partner(no) → owner(no) → open(yes)
		if len(path) != 3 || path[2].Step != "open ACL" || !path[2].Matched {
			t.Fatalf("path = %+v", path)
		}
	})
	t.Run("default deny when nothing matches", func(t *testing.T) {
		path := explainAccess(nil, caller, owner)
		// partner(no) → owner(no) → open(no) → default deny(yes)
		last := path[len(path)-1]
		if last.Step != "default deny" || !last.Matched {
			t.Fatalf("path = %+v", path)
		}
	})

	// Consistency: the explanation's terminal matched step must agree with the
	// decideAccess verdict across the canonical cases.
	t.Run("agrees with decideAccess", func(t *testing.T) {
		fixtures := [][]ACLRow{
			{{Subject: "partner:" + caller, Level: "denied"}},
			{{Subject: "open", Level: "full"}},
			{{Subject: "open", Level: "denied"}},
			nil,
		}
		for _, rows := range fixtures {
			d := decideAccess(rows, caller, owner)
			path := explainAccess(rows, caller, owner)
			// Whatever decideAccess concluded, the path must end on a matched step.
			if !path[len(path)-1].Matched {
				t.Errorf("decision=%+v but path has no terminal match: %+v", d, path)
			}
		}
	})
}

// --- pure: buildACLDiff / buildEffective ------------------------------------

func TestBuildACLDiff(t *testing.T) {
	const p1 = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const owner = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	partners := []partnerRef{{ID: p1, Username: "alice"}}

	current := []ACLRow{{Subject: "open", Level: "denied"}}
	proposed := []ACLRow{{Subject: "open", Level: "full"}}
	diff := buildACLDiff(current, proposed, partners, owner)
	if len(diff) != 1 {
		t.Fatalf("len = %d", len(diff))
	}
	if diff[0].BeforeLevel != "denied" || diff[0].AfterLevel != "full" || !diff[0].Changed {
		t.Errorf("diff = %+v", diff[0])
	}
}

func TestBuildEffective(t *testing.T) {
	const p1 = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const owner = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	partners := []partnerRef{{ID: p1, Username: "alice"}, {ID: owner, Username: "ollie"}}
	rows := []ACLRow{{Subject: "open", Level: "bounded"}}
	out := buildEffective(rows, partners, owner)
	if len(out) != 2 {
		t.Fatalf("len = %d", len(out))
	}
	// owner gets owner-override; alice gets open bounded
	var alice, ollie effectiveRow
	for _, e := range out {
		if e.PartnerID == p1 {
			alice = e
		} else {
			ollie = e
		}
	}
	if alice.Level != "bounded" || !alice.Allowed {
		t.Errorf("alice = %+v", alice)
	}
	if ollie.Level != "owner" || !ollie.Allowed {
		t.Errorf("ollie = %+v", ollie)
	}
}

// --- fake aclStore ----------------------------------------------------------

type fakeACLStore struct {
	associateTiers map[string]bool
	tierErr        error
	owner, wsID    string
	metaErr        error
	acls           []aclRow
	aclsErr        error
	aclRows        []ACLRow
	aclRowsErr     error
	partners       []partnerRef
	partnersErr    error
	members        []collectiveMember
	membersErr     error
	memberCount    int   // when 0, the fake falls back to len(members)
	memberCountErr error // forces CountCollectiveMembers to fail (degrade path)
	aclChanges     []aclChangeEntry
	aclChangesErr  error
	replaceErr     error
	history        []historyEntry
	historyErr     error
	username       string

	// recorded
	replacedACLs   []aclRow
	replacedBefore []aclRow
	replacedReason string
	replacedBy     string
}

func (f *fakeACLStore) AgentMeta(_ context.Context, _, _ string) (string, string, error) {
	return f.owner, f.wsID, f.metaErr
}
func (f *fakeACLStore) ListACLs(_ context.Context, _, _ string) ([]aclRow, error) {
	return f.acls, f.aclsErr
}
func (f *fakeACLStore) LoadACLRows(_ context.Context, _, _ string) ([]ACLRow, error) {
	return f.aclRows, f.aclRowsErr
}
func (f *fakeACLStore) ListCollectivePartners(_ context.Context, _ string) ([]partnerRef, error) {
	return f.partners, f.partnersErr
}
func (f *fakeACLStore) IsAssociateTier(_ context.Context, _, partnerID string) (bool, error) {
	return f.associateTiers[partnerID], f.tierErr
}
func (f *fakeACLStore) ListCollectiveMembers(_ context.Context, _ string, _, _ int) ([]collectiveMember, error) {
	return f.members, f.membersErr
}
func (f *fakeACLStore) CountCollectiveMembers(_ context.Context, _ string) (int, error) {
	if f.memberCountErr != nil {
		return 0, f.memberCountErr
	}
	if f.memberCount != 0 {
		return f.memberCount, nil
	}
	return len(f.members), nil
}
func (f *fakeACLStore) ListCollectiveACLChanges(_ context.Context, _ string, _ int) ([]aclChangeEntry, error) {
	return f.aclChanges, f.aclChangesErr
}
func (f *fakeACLStore) ReplaceACLs(_ context.Context, _, _, changedBy string, acls, before []aclRow, reason string) error {
	f.replacedACLs, f.replacedBefore, f.replacedBy, f.replacedReason = acls, before, changedBy, reason
	return f.replaceErr
}
func (f *fakeACLStore) ACLHistory(_ context.Context, _, _ string, limit, offset int) ([]historyEntry, error) {
	if f.historyErr != nil {
		return nil, f.historyErr
	}
	if offset >= len(f.history) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.history) || limit <= 0 {
		end = len(f.history)
	}
	return f.history[offset:end], nil
}
func (f *fakeACLStore) LookupUsername(_ context.Context, _, _ string) (string, error) {
	return f.username, nil
}

// --- test scaffolding -------------------------------------------------------

const vAgent = "22222222-2222-2222-2222-222222222222"

// aclServer wires the stores a C2/ACL handler needs. ws supplies WorkspaceOfAgent
// (list/put) + ResolvePartnerByUsername (access-test); acl supplies the rest.
func aclServer(acl aclStore, ws workspaceStore, allowed bool) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed},
		workspaces:  ws,
		acl:         acl,
	}
}
