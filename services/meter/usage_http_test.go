package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testMember = "00000000-0000-0000-0000-000000000003"

// fakeUsageStore records the viewer each read was asked for.
type fakeUsageStore struct {
	asked []viewer
	rows  []usageRow
	err   error
}

func (f *fakeUsageStore) Usage(_ context.Context, _ string, v viewer, _ map[string][]string) ([]usageRow, error) {
	f.asked = append(f.asked, v)
	return f.rows, f.err
}
func (f *fakeUsageStore) GroupedUsage(_ context.Context, _ string, v viewer, q map[string][]string) ([]groupedRow, string, error) {
	f.asked = append(f.asked, v)
	_, _, groupBy := buildGroupedQuery("cid", v, q)
	return []groupedRow{{AgentID: "a1", InteractionCount: 2}}, groupBy, f.err
}
func (f *fakeUsageStore) AgentAnalytics(_ context.Context, _ string, v viewer, _ map[string][]string) ([]agentAnalytics, error) {
	f.asked = append(f.asked, v)
	return []agentAnalytics{}, f.err
}

func usageReq(target string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Header.Set("Authorization", "Bearer tok")
	ctx := context.WithValue(r.Context(), ctxKeyCollectiveSlug, "c0")
	return r.WithContext(context.WithValue(ctx, ctxKeyPartnerID, testMember))
}

var usageTargets = []string{
	"/v1/usage",
	"/v1/usage?format=csv",
	"/v1/usage?group_by=agent",
	"/v1/usage?group_by=day&format=csv",
	"/v1/analytics/agents",
}

func serveUsage(a usageAPI, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	if strings.HasPrefix(target, "/v1/analytics") {
		a.agents(rec, usageReq(target))
	} else {
		a.usage(rec, usageReq(target))
	}
	return rec
}

// Every form of both reads is asked for as the caller, with admin only when the
// registry allows collective:admin.
func TestUsageReadsAreAskedForAsTheCaller(t *testing.T) {
	for _, admin := range []bool{false, true} {
		for _, target := range usageTargets {
			store := &fakeUsageStore{}
			a := usageAPI{store: store, registry: fakeCaller{allowed: admin}, collectives: fakeResolver{id: "cid"}, logger: discardLogger()}
			rec := serveUsage(a, target)
			want := viewer{partnerID: testMember, admin: admin}
			if rec.Code != http.StatusOK || len(store.asked) != 1 || store.asked[0] != want {
				t.Errorf("%s admin=%v: code=%d asked=%+v, want one read as %+v", target, admin, rec.Code, store.asked, want)
			}
		}
	}
}

func TestUsageReadsRefuseWhenTheyCannotScope(t *testing.T) {
	cases := []struct {
		name     string
		registry fakeCaller
		resolver fakeResolver
		status   int
	}{
		{"admin check failed", fakeCaller{err: errors.New("registry down")}, fakeResolver{id: "cid"}, http.StatusBadGateway},
		{"unknown collective", fakeCaller{}, fakeResolver{err: errors.New("unknown collective")}, http.StatusBadRequest},
	}
	for _, c := range cases {
		for _, target := range usageTargets {
			store := &fakeUsageStore{}
			rec := serveUsage(usageAPI{store: store, registry: c.registry, collectives: c.resolver, logger: discardLogger()}, target)
			if rec.Code != c.status || len(store.asked) != 0 {
				t.Errorf("%s %s: code=%d reads=%d, want %d and no read", c.name, target, rec.Code, len(store.asked), c.status)
			}
		}
	}
}

func TestUsageReadErrorsAndPaging(t *testing.T) {
	api := func(store *fakeUsageStore) usageAPI {
		return usageAPI{store: store, registry: fakeCaller{}, collectives: fakeResolver{id: "cid"}, logger: discardLogger()}
	}
	for _, target := range usageTargets {
		if rec := serveUsage(api(&fakeUsageStore{err: errors.New("db down")}), target); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: code=%d, want 500", target, rec.Code)
		}
	}
	if rec := serveUsage(api(&fakeUsageStore{}), "/v1/usage?group_by=banana"); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown group_by: code=%d, want 400", rec.Code)
	}
	rec := serveUsage(api(&fakeUsageStore{rows: []usageRow{{}, {}}}), "/v1/usage?limit=1&offset=3")
	for _, want := range []string{`"limit":1`, `"offset":3`, `"has_more":true`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("paged body lacks %s: %s", want, rec.Body.String())
		}
	}
}

// A member's queries carry the visibility condition and their id; an admin's
// carry neither.
func TestQueriesRestrictMembersOnly(t *testing.T) {
	q := map[string][]string{"group_by": {"agent"}}
	build := map[string]func(viewer) (string, []any){
		"granular":  func(v viewer) (string, []any) { return buildUsageQuery("cid", v, nil) },
		"grouped":   func(v viewer) (string, []any) { s, a, _ := buildGroupedQuery("cid", v, q); return s, a },
		"analytics": func(v viewer) (string, []any) { return buildAgentAnalyticsQuery("cid", v, nil) },
	}
	for name, fn := range build {
		sql, args := fn(viewer{partnerID: testMember})
		if !strings.Contains(sql, "a.owner_partner = $2::uuid OR a.owner_scope = 'collective'") || args[1] != testMember {
			t.Errorf("%s: member query is not restricted: %v\n%s", name, args, sql)
		}
		if got := strings.Contains(sql, "ua.caller_partner = $2::uuid"); got != (name != "analytics") {
			t.Errorf("%s: own-calls condition present=%v", name, got)
		}
		sql, args = fn(viewer{partnerID: testMember, admin: true})
		if strings.Contains(sql, "owner_scope") || len(args) > 0 && args[len(args)-1] == testMember {
			t.Errorf("%s: admin query is restricted: %v\n%s", name, args, sql)
		}
	}
}
