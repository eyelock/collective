package externalauthors

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeInboundResolver is a minimal spinewriters.InboundResolver stub — these
// tests only exercise ResolveExternalAuthors.
type fakeInboundResolver struct {
	externalAuthors    map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor
	externalAuthorsErr error
}

func (f *fakeInboundResolver) ResolveExternalAuthors(ctx context.Context, collectiveID string, refs []inbound.ExternalAuthorRef) (map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor, error) {
	if f.externalAuthorsErr != nil {
		return nil, f.externalAuthorsErr
	}
	hits := map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{}
	for _, ref := range refs {
		if ra, ok := f.externalAuthors[ref]; ok {
			hits[ref] = ra
		}
	}
	return hits, nil
}

func (f *fakeInboundResolver) ResolveDiscussionBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, _ inbound.Via) (string, error) {
	return "", nil
}

func (f *fakeInboundResolver) ResolvePartnerByChannel(ctx context.Context, collectiveID, channelType, address string, _ inbound.Via) (string, error) {
	return "", nil
}

func (f *fakeInboundResolver) ResolveForumBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, _ inbound.Via) (string, *string, error) {
	return "", nil, nil
}

func (f *fakeInboundResolver) ResolveTaskBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, _ inbound.Via) (string, error) {
	return "", nil
}

// scopeAdapters / taskScopeAdapters derive the distinct adapters bound to a
// scope (and the badge adapter) — the input to read-time resolution.
func TestScopeAdapters(t *testing.T) {
	got, badge := ScopeAdapters([]DiscussionBinding{
		{AdapterType: "slack"},
		{AdapterType: ""},      // skipped
		{AdapterType: "slack"}, // de-duped
		{AdapterType: "github"},
	})
	if len(got) != 2 || got[0] != "slack" || got[1] != "github" {
		t.Errorf("adapters = %v, want [slack github] distinct", got)
	}
	if badge != "slack" {
		t.Errorf("badge = %q, want the first binding's adapter 'slack'", badge)
	}
	if a, b := ScopeAdapters(nil); len(a) != 0 || b != "" {
		t.Errorf("no bindings → %v/%q, want empty", a, b)
	}
}

func TestTaskScopeAdapters(t *testing.T) {
	got, badge := TaskScopeAdapters([]TaskBinding{
		{AdapterType: "github"},
		{AdapterType: "github"}, // de-duped
		{AdapterType: ""},       // skipped
	})
	if len(got) != 1 || got[0] != "github" || badge != "github" {
		t.Errorf("adapters/badge = %v/%q, want [github]/github", got, badge)
	}
}

// A resolver error degrades to "all unmapped" rather than failing the read.
func TestResolveAuthors_ResolverErrorDegrades(t *testing.T) {
	res := &fakeInboundResolver{externalAuthorsErr: errors.New("db down")}
	d := &Deps{Logger: discardLogger(), InboundResolver: res}

	got := d.ResolveRowAuthors(context.Background(), "c1", []inbound.ExternalAuthorRef{{IntegrationID: "i1", Address: "U1"}})
	if len(got) != 0 {
		t.Errorf("ResolveRowAuthors on error = %v, want empty (degraded)", got)
	}
	ds := d.ResolveExternalStarters(context.Background(), "c1",
		[]DiscussionSummary{{StartedByExternal: "U1", StartedByExternalAdapter: "slack"}})
	if ds[0].StartedByUsername != "" || ds[0].StartedByExternal != "U1" {
		t.Errorf("ResolveExternalStarters on error = %+v, want handle preserved", ds[0])
	}
}

// Empty inputs short-circuit without touching the resolver.
func TestResolveAuthors_EmptyInputs(t *testing.T) {
	d := &Deps{Logger: discardLogger()} // nil resolver — must not be called
	if got := d.ResolveRowAuthors(context.Background(), "c1", nil); len(got) != 0 {
		t.Errorf("empty = %v, want empty", got)
	}
	if ds := d.ResolveExternalStarters(context.Background(), "c1", []DiscussionSummary{{StartedBy: "p1"}}); ds[0].StartedBy != "p1" {
		t.Errorf("member-started summary must pass through untouched")
	}
}

// ResolveExternalStarters is the read-time fix for ADR-0135's "started_by
// lies": a thread opened by an unmapped external author resolves to the member
// who proves the handle later, and otherwise carries a sourced badge instead of
// an empty/owner name.
func TestResolveExternalStarters_RetroactiveAndBadge(t *testing.T) {
	res := &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{
		{IntegrationID: "i1", Address: "U1"}: {PartnerID: "p1", Username: "alice"},
	}}
	d := &Deps{Logger: discardLogger(), InboundResolver: res}
	via := inbound.Origin{IntegrationID: "i1"}

	ds := []DiscussionSummary{
		{StartedByExternal: "U1", StartedByExternalAdapter: "slack", ExternalOrigin: via}, // proven later → resolves
		{StartedByExternal: "U9", StartedByExternalAdapter: "slack", ExternalOrigin: via}, // still unmapped → badge
		{StartedByExternal: "U1", StartedByExternalAdapter: "slack"},                      // no integration → badge
		{StartedBy: "p2", StartedByUsername: "bob"},                                       // a member → untouched
	}
	out := d.ResolveExternalStarters(context.Background(), "c1", ds)

	if out[0].StartedByUsername != "alice" || out[0].StartedBy != "p1" || out[0].StartedByExternal != "" {
		t.Errorf("d1 = %+v, want resolved to alice/p1 with external cleared", out[0])
	}
	for _, i := range []int{1, 2} {
		if out[i].StartedBySource != "Slack" || out[i].StartedByExternal == "" || out[i].StartedByUsername != "" {
			t.Errorf("d%d = %+v, want unmapped with a Slack source badge", i+1, out[i])
		}
	}
	if out[3].StartedByUsername != "bob" || out[3].StartedBySource != "" {
		t.Errorf("d4 = %+v, want member bob untouched, no badge", out[3])
	}
}

// With no row naming an external starter's integration, nothing is asked and the
// handle is still badged.
func TestResolveExternalStarters_BadgesWithNoIntegration(t *testing.T) {
	d := &Deps{Logger: discardLogger(), InboundResolver: &fakeInboundResolver{}}
	out := d.ResolveExternalStarters(context.Background(), "c1",
		[]DiscussionSummary{{StartedByExternal: "U1", StartedByExternalAdapter: "slack"}})
	if out[0].StartedBySource != "Slack" || out[0].StartedByExternal != "U1" {
		t.Errorf("got %+v, want the handle with a Slack badge", out[0])
	}
}

// A row is answered for the integration it arrived through, and no other.
func TestResolveRowAuthors_ByIntegration(t *testing.T) {
	proven := inbound.ExternalAuthorRef{IntegrationID: "i1", Address: "U1"}
	res := &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{
		proven: {PartnerID: "p1", Username: "alice"},
	}}
	d := &Deps{Logger: discardLogger(), InboundResolver: res}

	other := inbound.ExternalAuthorRef{IntegrationID: "i2", Address: "U1"}
	got := d.ResolveRowAuthors(context.Background(), "c1", []inbound.ExternalAuthorRef{proven, other})
	if got[proven].Username != "alice" {
		t.Errorf("got[proven] = %+v, want alice", got[proven])
	}
	if _, ok := got[other]; ok {
		t.Errorf("another integration's row was resolved: %+v", got[other])
	}
}

// A summary set with no unmapped external starters short-circuits before
// calling the resolver at all — no refs to look up.
func TestResolveExternalStarters_NoExternalStartersShortCircuits(t *testing.T) {
	d := &Deps{Logger: discardLogger(), InboundResolver: &fakeInboundResolver{
		externalAuthorsErr: errors.New("must not be called"),
	}}
	ds := []DiscussionSummary{{StartedBy: "p1", StartedByUsername: "alice"}}
	out := d.ResolveExternalStarters(context.Background(), "c1", ds)
	if out[0].StartedBy != "p1" || out[0].StartedByUsername != "alice" {
		t.Errorf("ResolveExternalStarters = %+v, want the member row untouched", out[0])
	}
}

func TestHumanizeAdapter(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"slack", "Slack"},
		{"github", "GitHub"},
		{"github-issues", "GitHub"},
		{"email", "Email"},
		{"", "external"},
		{"jira", "jira"},
	} {
		if got := HumanizeAdapter(tc.in); got != tc.want {
			t.Errorf("HumanizeAdapter(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveExternalStarters_PersonalOriginMapsOnlyItsOwner(t *testing.T) {
	ref := inbound.ExternalAuthorRef{IntegrationID: "i1", Address: "UKAI"}
	d := &Deps{
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		InboundResolver: &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{ref: {PartnerID: "p-kai", Username: "kai"}}},
	}
	row := DiscussionSummary{StartedByExternal: "UKAI", StartedByExternalAdapter: "slack",
		ExternalOrigin: inbound.Origin{IntegrationID: "i1", Personal: true, OwnerPartnerID: "p-sam"}}
	got := d.ResolveExternalStarters(context.Background(), "c0", []DiscussionSummary{row})[0]
	if got.StartedByUsername != "" || got.StartedByExternal != "UKAI" || got.StartedBySource != "Slack" {
		t.Errorf("personal origin: %+v, want still external", got)
	}
	row.ExternalOrigin = inbound.Origin{IntegrationID: "i1"}
	got = d.ResolveExternalStarters(context.Background(), "c0", []DiscussionSummary{row})[0]
	if got.StartedByUsername != "kai" {
		t.Errorf("no personal origin: %+v, want resolved to kai", got)
	}
}
