package authctx

import (
	"context"
	"testing"
)

func TestWithIdentity_RoundTrips(t *testing.T) {
	ctx := WithIdentity(context.Background(), "partner-1", "c0", "bearer-xyz", "dana")

	if got := PartnerID(ctx); got != "partner-1" {
		t.Errorf("PartnerID = %q, want partner-1", got)
	}
	if got := CollectiveSlug(ctx); got != "c0" {
		t.Errorf("CollectiveSlug = %q, want c0", got)
	}
	if got := Token(ctx); got != "bearer-xyz" {
		t.Errorf("Token = %q, want bearer-xyz", got)
	}
	if got := Username(ctx); got != "dana" {
		t.Errorf("Username = %q, want dana", got)
	}
}

func TestAccessors_EmptyContext(t *testing.T) {
	ctx := context.Background()
	if got := PartnerID(ctx); got != "" {
		t.Errorf("PartnerID(empty) = %q, want empty", got)
	}
	if got := CollectiveSlug(ctx); got != "" {
		t.Errorf("CollectiveSlug(empty) = %q, want empty", got)
	}
	if got := Token(ctx); got != "" {
		t.Errorf("Token(empty) = %q, want empty", got)
	}
	if got := Username(ctx); got != "" {
		t.Errorf("Username(empty) = %q, want empty", got)
	}
}

func TestWithToken_SetsOnlyToken(t *testing.T) {
	ctx := WithToken(context.Background(), "bearer-only")
	if got := Token(ctx); got != "bearer-only" {
		t.Errorf("Token = %q, want bearer-only", got)
	}
	if got := PartnerID(ctx); got != "" {
		t.Errorf("PartnerID = %q, want empty (WithToken must not set other fields)", got)
	}
}
