package main

import "testing"

// Tests cover every documented resolution path in the canonical order.
// When a Phase 1 seed change shifts an agent's ACL rows, the relevant
// case here should fail loudly before the E2E suite even runs.
func TestDecideAccess(t *testing.T) {
	const (
		kai   = "00000000-0000-0000-0000-000000000001"
		noor  = "00000000-0000-0000-0000-000000000002"
		sam   = "00000000-0000-0000-0000-000000000003"
		other = "99999999-9999-9999-9999-999999999999"
	)

	cases := []struct {
		name   string
		rows   []ACLRow
		caller string
		owner  string
		want   AccessDecision
	}{
		// 1. Explicit partner ACL wins, regardless of owner
		{
			name:   "partner-specific full beats owner override",
			rows:   []ACLRow{{Subject: "partner:" + kai, Level: "full"}, {Subject: "open", Level: "denied"}},
			caller: kai, owner: kai,
			want: AccessDecision{Allowed: true, Level: "full", Reason: "partner-specific full"},
		},
		// Collective ACL ("every member") — the bug: this matched nothing and
		// denied everyone, so collective-owned agents (the concierge's music
		// agents) were unreachable despite a full grant.
		{
			name:   "collective full grants any member",
			rows:   []ACLRow{{Subject: "collective", Level: "full"}},
			caller: noor, owner: kai,
			want: AccessDecision{Allowed: true, Level: "full", Reason: "collective full"},
		},
		{
			name:   "collective deny blocks",
			rows:   []ACLRow{{Subject: "collective", Level: "denied"}},
			caller: noor, owner: kai,
			want: AccessDecision{Allowed: false, Level: "denied", Reason: "collective deny"},
		},
		{
			name:   "partner-specific beats a collective grant",
			rows:   []ACLRow{{Subject: "partner:" + sam, Level: "denied"}, {Subject: "collective", Level: "full"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: false, Level: "denied", Reason: "partner-specific deny"},
		},
		{
			name:   "partner-specific denied",
			rows:   []ACLRow{{Subject: "partner:" + sam, Level: "denied"}, {Subject: "open", Level: "full"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: false, Level: "denied", Reason: "partner-specific deny"},
		},
		{
			name:   "partner-specific bounded",
			rows:   []ACLRow{{Subject: "partner:" + sam, Level: "bounded"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: true, Level: "bounded", Reason: "partner-specific bounded"},
		},

		// 2. Owner override — only fires when no partner-specific row exists
		{
			name:   "owner override when only open=denied",
			rows:   []ACLRow{{Subject: "open", Level: "denied"}},
			caller: kai, owner: kai,
			want: AccessDecision{Allowed: true, Level: "owner", Reason: "owner"},
		},
		{
			name:   "owner override with no ACL rows at all",
			rows:   nil,
			caller: kai, owner: kai,
			want: AccessDecision{Allowed: true, Level: "owner", Reason: "owner"},
		},

		// 3. Open ACL — applies to anyone not covered by (1) or (2)
		{
			name:   "open full for non-owner",
			rows:   []ACLRow{{Subject: "open", Level: "full"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: true, Level: "full", Reason: "open full"},
		},
		{
			name:   "open denied for non-owner",
			rows:   []ACLRow{{Subject: "open", Level: "denied"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: false, Level: "denied", Reason: "open deny"},
		},
		{
			name:   "open bounded for non-owner",
			rows:   []ACLRow{{Subject: "open", Level: "bounded"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: true, Level: "bounded", Reason: "open bounded"},
		},

		// 4. Default deny
		{
			name:   "no rules and caller is not owner",
			rows:   nil,
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: false, Level: "denied", Reason: "no policy match"},
		},
		{
			name:   "rules exist but none match this caller and caller is not owner",
			rows:   []ACLRow{{Subject: "partner:" + noor, Level: "full"}},
			caller: other, owner: kai,
			want: AccessDecision{Allowed: false, Level: "denied", Reason: "no policy match"},
		},

		// 5. Seed-data fidelity — these mirror the current postgres-init.sql.
		//    Failing here means the seed and the test seed diverged.
		{
			name:   "seed: tell-me-a-joke (open=full) — anyone authenticated",
			rows:   []ACLRow{{Subject: "open", Level: "full"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: true, Level: "full", Reason: "open full"},
		},
		{
			name:   "seed: tell-me-a-secret + non-owner → denied",
			rows:   []ACLRow{{Subject: "open", Level: "denied"}},
			caller: sam, owner: kai,
			want: AccessDecision{Allowed: false, Level: "denied", Reason: "open deny"},
		},
		{
			name:   "seed: tell-me-a-secret + Kai (owner) → owner",
			rows:   []ACLRow{{Subject: "open", Level: "denied"}},
			caller: kai, owner: kai,
			want: AccessDecision{Allowed: true, Level: "owner", Reason: "owner"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideAccess(tc.rows, tc.caller, tc.owner)
			if got != tc.want {
				t.Errorf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}
