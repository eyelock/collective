package main

import (
	"context"
	"testing"
)

// A member's partner_id is written by an administrator only. realm-init must
// leave the realm on ADMIN_EDIT whatever it finds, including a realm an earlier
// version set to ENABLED, and its own check must not accept anything else.
func TestRealmInit_MembersCannotEditIdentityAttributes(t *testing.T) {
	const want = "ADMIN_EDIT"
	for _, start := range []string{"", "ENABLED", "ADMIN_VIEW", want} {
		t.Run("from "+start, func(t *testing.T) {
			srv, policy := profileServer(t, start)
			kc := newTestClient(srv.URL)
			changed, err := kc.EnableUnmanagedAttributes(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if *policy != want {
				t.Errorf("policy = %q, want %q", *policy, want)
			}
			if wantChanged := start != want; changed != wantChanged {
				t.Errorf("changed = %v, want %v", changed, wantChanged)
			}
		})
	}
	t.Run("the check refuses ENABLED", func(t *testing.T) {
		srv, _ := profileServer(t, "ENABLED")
		if err := newTestClient(srv.URL).VerifyUnmanagedAttributes(context.Background()); err == nil {
			t.Error("a realm whose members can edit their own attributes passed the check")
		}
	})
}
