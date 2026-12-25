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

func (f *fakeInboundResolver) ResolvePartnerByChannel(ctx context.Context, collectiveID, channelType, address string) (string, error) {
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

	if got := d.ResolveScopeAuthors(context.Background(), "c1", []string{"slack"}, []string{"U1"}); len(got) != 0 {
		t.Errorf("ResolveScopeAuthors on error = %v, want empty (degraded)", got)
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
	if got := d.ResolveScopeAuthors(context.Background(), "c1", nil, nil); len(got) != 0 {
		t.Errorf("empty = %v, want empty", got)
	}
	if ds := d.ResolveExternalStarters(context.Background(), "c1", []DiscussionSummary{{StartedBy: "p1"}}); ds[0].StartedBy != "p1" {
		t.Errorf("member-started summary must pass through untouched")
	}
}

// ResolveExternalStarters is the read-time fix for ADR-0135's "started_by
// lies": a thread opened by an unmapped external author resolves to the
// member when they link their identity later (retroactively), and otherwise
// carries a sourced badge instead of an empty/owner name.
func TestResolveExternalStarters_RetroactiveAndBadge(t *testing.T) {
	res := &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{
		{Adapter: "slack", Address: "U1"}: {PartnerID: "p1", Username: "alice"},
	}}
	d := &Deps{Logger: discardLogger(), InboundResolver: res}

	ds := []DiscussionSummary{
		{StartedByExternal: "U1", StartedByExternalAdapter: "slack"}, // linked later → resolves
		{StartedByExternal: "U9", StartedByExternalAdapter: "slack"}, // still unmapped → badge
		{StartedBy: "p2", StartedByUsername: "bob"},                  // a member → untouched
	}
	out := d.ResolveExternalStarters(context.Background(), "c1", ds)

	if out[0].StartedByUsername != "alice" || out[0].StartedBy != "p1" || out[0].StartedByExternal != "" {
		t.Errorf("d1 = %+v, want resolved to alice/p1 with external cleared", out[0])
	}
	if out[1].StartedBySource != "Slack" || out[1].StartedByExternal != "U9" {
		t.Errorf("d2 = %+v, want unmapped with a Slack source badge", out[1])
	}
	if out[2].StartedByUsername != "bob" || out[2].StartedBySource != "" {
		t.Errorf("d3 = %+v, want member bob untouched, no badge", out[2])
	}
}

// ResolveScopeAuthors keys on (adapter, address): a member's Slack handle
// must not resolve a same-string handle the scope didn't come through, and
// unmapped handles simply fall through.
func TestResolveScopeAuthors_NamespacedAndMisses(t *testing.T) {
	res := &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{
		{Adapter: "slack", Address: "U1"}: {PartnerID: "p1", Username: "alice"},
	}}
	d := &Deps{Logger: discardLogger(), InboundResolver: res}

	got := d.ResolveScopeAuthors(context.Background(), "c1", []string{"slack"}, []string{"U1", "U2"})
	if ra, ok := got["U1"]; !ok || ra.Username != "alice" {
		t.Errorf(`got["U1"] = %+v (ok=%v), want alice`, ra, ok)
	}
	if _, ok := got["U2"]; ok {
		t.Errorf("U2 has no mapping; it must stay unresolved")
	}

	// Wrong adapter for the same address resolves nothing.
	if none := d.ResolveScopeAuthors(context.Background(), "c1", []string{"github"}, []string{"U1"}); len(none) != 0 {
		t.Errorf("github/U1 = %+v, want no resolution (slack handle is adapter-namespaced)", none)
	}
}

// An empty address in the scope's address list is skipped rather than
// turned into a spurious (adapter, "") lookup ref.
func TestResolveScopeAuthors_SkipsEmptyAddress(t *testing.T) {
	res := &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{
		{Adapter: "slack", Address: "U1"}: {PartnerID: "p1", Username: "alice"},
	}}
	d := &Deps{Logger: discardLogger(), InboundResolver: res}

	got := d.ResolveScopeAuthors(context.Background(), "c1", []string{"slack"}, []string{"", "U1"})
	if len(got) != 1 {
		t.Fatalf("got = %v, want exactly the one non-empty address resolved", got)
	}
	if ra, ok := got["U1"]; !ok || ra.Username != "alice" {
		t.Errorf(`got["U1"] = %+v (ok=%v), want alice`, ra, ok)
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
	ref := inbound.ExternalAuthorRef{Adapter: "slack", Address: "UKAI"}
	d := &Deps{
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		InboundResolver: &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{ref: {PartnerID: "p-kai", Username: "kai"}}},
	}
	row := DiscussionSummary{StartedByExternal: "UKAI", StartedByExternalAdapter: "slack",
		ExternalOrigin: inbound.Origin{Personal: true, OwnerPartnerID: "p-sam"}}
	got := d.ResolveExternalStarters(context.Background(), "c0", []DiscussionSummary{row})[0]
	if got.StartedByUsername != "" || got.StartedByExternal != "UKAI" || got.StartedBySource != "Slack" {
		t.Errorf("personal origin: %+v, want still external", got)
	}
	row.ExternalOrigin = inbound.Origin{}
	got = d.ResolveExternalStarters(context.Background(), "c0", []DiscussionSummary{row})[0]
	if got.StartedByUsername != "kai" {
		t.Errorf("no personal origin: %+v, want resolved to kai", got)
	}
}

// A handle is linked under the integration's kind ("github"), while bindings and
// stored starters name the adapter that carried the message.
func TestResolveAuthors_GitHubAdaptersMatchAGitHubLink(t *testing.T) {
	member := inbound.ResolvedAuthor{PartnerID: "p1", Username: "alice"}
	res := &fakeInboundResolver{externalAuthors: map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{
		{Adapter: "github", Address: "octo"}: member,
	}}
	d := &Deps{Logger: discardLogger(), InboundResolver: res}
	for _, adapter := range []string{"github-issues", "github-discussions"} {
		if got := d.ResolveScopeAuthors(context.Background(), "c1", []string{adapter}, []string{"octo"}); got["octo"] != member {
			t.Errorf("%s: ResolveScopeAuthors = %v, want alice", adapter, got)
		}
		rows := d.ResolveExternalStarters(context.Background(), "c1", []DiscussionSummary{
			{StartedByExternal: "octo", StartedByExternalAdapter: adapter},
		})
		if rows[0].StartedByUsername != "alice" || rows[0].StartedByExternal != "" {
			t.Errorf("%s: starter = %+v, want alice", adapter, rows[0])
		}
	}
}
