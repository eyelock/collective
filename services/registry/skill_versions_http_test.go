package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/skillversions"
)

// fakeSkillVersionStore records MakeSkillLive calls and returns canned rows.
type fakeSkillVersionStore struct {
	state       skillVersionState
	draft       SkillLifecycle
	versions    []skillVersionRow
	history     []skillTransitionRow
	makeLiveErr error

	madeLive              bool
	gotVersion, gotActor  string
	gotReason             string
	gotLimit, gotOffset   int
	draftLifecycleRequest string
}

func (f *fakeSkillVersionStore) SkillVersionState(context.Context, string) (skillVersionState, error) {
	return f.state, nil
}
func (f *fakeSkillVersionStore) DraftLifecycle(_ context.Context, _, _, hash string) (SkillLifecycle, error) {
	f.draftLifecycleRequest = hash
	return f.draft, nil
}
func (f *fakeSkillVersionStore) ListSkillVersions(_ context.Context, _ string, limit, offset int) ([]skillVersionRow, error) {
	f.gotLimit, f.gotOffset = limit, offset
	return f.versions, nil
}
func (f *fakeSkillVersionStore) ListSkillLiveHistory(_ context.Context, _ string, limit, offset int) ([]skillTransitionRow, error) {
	f.gotLimit, f.gotOffset = limit, offset
	return f.history, nil
}
func (f *fakeSkillVersionStore) MakeSkillLive(_ context.Context, _, versionID, actorID, reason string) (makeLiveResult, error) {
	f.madeLive, f.gotVersion, f.gotActor, f.gotReason = true, versionID, actorID, reason
	if f.makeLiveErr != nil {
		return makeLiveResult{}, f.makeLiveErr
	}
	id := versionID
	if id == "" {
		id = "v-frozen"
	}
	return makeLiveResult{LiveVersionID: id, LiveSeq: 3, PreviousVersionID: "v-old", Changed: true}, nil
}

// versionServer is a plugin test server whose RBAC grants only the listed
// permissions, with the version store attached.
func versionServer(vs *fakeSkillVersionStore, wsScope string, granted ...string) *server {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: func(context.Context, string) (string, error) { return "ws-1", nil },
	}
	return pluginServerWith(ps, func(s *server) {
		s.skillVersions = vs
		s.workspaces = &fakeWorkspaceStore{resolveWsID: "ws-1", agentWsID: "ws-1", wsScope: wsScope}
		s.rbac = &fakeRBAC{hasFn: func(perm, _, _ string) (bool, error) {
			for _, g := range granted {
				if g == perm {
					return true, nil
				}
			}
			return false, nil
		}}
	})
}

func makeLiveRequest(body string) *http.Request {
	r := pluginRequest(http.MethodPost, "/v1/skills/sk-1/live", body)
	r.SetPathValue("id", "sk-1")
	return r
}

// The point of the slug: an editor who can write and test a skill cannot
// change what agents run (ADR-0186 §4).
func TestMakeSkillLive_RequiresPublishNotWrite(t *testing.T) {
	vs := &fakeSkillVersionStore{}
	w := httptest.NewRecorder()
	versionServer(vs, "partner", "skill:read", "skill:write").handleMakeSkillLive(w, makeLiveRequest(""))
	if w.Code != http.StatusForbidden {
		t.Fatalf("editor without skill:publish: want 403, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "skill:publish") {
		t.Errorf("denial should name skill:publish, got %s", w.Body.String())
	}
	if vs.madeLive {
		t.Error("live moved without skill:publish")
	}
}

func TestMakeSkillLive_CollectiveSkillNeedsCollectiveAdmin(t *testing.T) {
	vs := &fakeSkillVersionStore{}
	w := httptest.NewRecorder()
	versionServer(vs, "collective", "skill:publish").handleMakeSkillLive(w, makeLiveRequest(""))
	if w.Code != http.StatusForbidden || vs.madeLive {
		t.Fatalf("collective skill with only skill:publish: want 403 and no switch, got %d (switched=%v)", w.Code, vs.madeLive)
	}

	vs = &fakeSkillVersionStore{}
	w = httptest.NewRecorder()
	versionServer(vs, "collective", "agent:manage_collective").handleMakeSkillLive(w, makeLiveRequest(""))
	if w.Code != http.StatusOK || !vs.madeLive {
		t.Fatalf("collective admin: want 200 and a switch, got %d: %s", w.Code, w.Body.String())
	}
}

func TestMakeSkillLive_WorkingCopy(t *testing.T) {
	vs := &fakeSkillVersionStore{}
	w := httptest.NewRecorder()
	versionServer(vs, "partner", "skill:publish").handleMakeSkillLive(w, makeLiveRequest(""))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if vs.gotVersion != "" || vs.gotActor != pluginTestCallerID || vs.gotReason != "make live" {
		t.Errorf("MakeSkillLive(version %q, actor %q, reason %q), want the working copy, the caller, \"make live\"",
			vs.gotVersion, vs.gotActor, vs.gotReason)
	}
	var res makeLiveResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.LiveVersionID != "v-frozen" || !res.Changed || res.LiveSeq != 3 {
		t.Errorf("response = %+v", res)
	}
}

func TestMakeSkillLive_RollBack(t *testing.T) {
	const v = "4b0f8f0e-6a55-4a43-9b1d-5c3e1a2b3c4d"
	vs := &fakeSkillVersionStore{}
	w := httptest.NewRecorder()
	versionServer(vs, "partner", "skill:publish").handleMakeSkillLive(w, makeLiveRequest(`{"version_id":"`+v+`","reason":"v4 regressed"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if vs.gotVersion != v || vs.gotReason != "v4 regressed" {
		t.Errorf("MakeSkillLive(version %q, reason %q)", vs.gotVersion, vs.gotReason)
	}

	vs = &fakeSkillVersionStore{}
	w = httptest.NewRecorder()
	versionServer(vs, "partner", "skill:publish").handleMakeSkillLive(w, makeLiveRequest(`{"version_id":"`+v+`"}`))
	if vs.gotReason != "roll back" {
		t.Errorf("default rollback reason = %q, want \"roll back\"", vs.gotReason)
	}
}

func TestMakeSkillLive_BadInput(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		err  error
		want int
	}{
		"invalid json":     {body: `{`, want: http.StatusBadRequest},
		"non-uuid version": {body: `{"version_id":"v3"}`, want: http.StatusBadRequest},
		"long reason":      {body: `{"reason":"` + strings.Repeat("x", 501) + `"}`, want: http.StatusBadRequest},
		"foreign version":  {body: `{"version_id":"4b0f8f0e-6a55-4a43-9b1d-5c3e1a2b3c4d"}`, err: skillversions.ErrVersionNotFound, want: http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			vs := &fakeSkillVersionStore{makeLiveErr: tc.err}
			w := httptest.NewRecorder()
			versionServer(vs, "partner", "skill:publish").handleMakeSkillLive(w, makeLiveRequest(tc.body))
			if w.Code != tc.want {
				t.Fatalf("want %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
		})
	}
}

func TestListSkillVersions_PagesWithLink(t *testing.T) {
	vs := &fakeSkillVersionStore{versions: []skillVersionRow{{ID: "v3", Seq: 3}, {ID: "v2", Seq: 2}, {ID: "v1", Seq: 1}}}
	r := pluginRequest(http.MethodGet, "/v1/skills/sk-1/versions?limit=2", "")
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	versionServer(vs, "partner", "skill:read").handleListSkillVersions(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if vs.gotLimit != 3 {
		t.Errorf("store read limit %d, want limit+1 = 3", vs.gotLimit)
	}
	var rows []skillVersionRow
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !strings.Contains(w.Header().Get("Link"), `offset=2`) {
		t.Errorf("got %d rows, Link %q; want 2 rows and a next link at offset 2", len(rows), w.Header().Get("Link"))
	}
}

func TestListSkillLiveHistory_RequiresRead(t *testing.T) {
	vs := &fakeSkillVersionStore{}
	r := pluginRequest(http.MethodGet, "/v1/skills/sk-1/live-history", "")
	r.SetPathValue("id", "sk-1")
	w := httptest.NewRecorder()
	versionServer(vs, "partner").handleListSkillLiveHistory(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403 without skill:read, got %d", w.Code)
	}
}

func TestSkillVersionFields(t *testing.T) {
	vs := &fakeSkillVersionStore{
		state: skillVersionState{LiveVersionID: "v2", LiveSeq: 2, DraftVersionID: "v3", DraftSeq: 3, Unpublished: true, WorkingHash: "h3"},
		draft: SkillLifecycle{Grade: "bronze"},
	}
	s := versionServer(vs, "partner", "skill:write")
	got := s.skillVersionFields(context.Background(), "c1", "p1", "sk-1", "ws-1")
	if got["unpublished_changes"] != true || got["can_publish"] != false {
		t.Fatalf("fields = %v; want unpublished changes and can_publish=false for an editor", got)
	}
	draft, _ := got["draft"].(map[string]any)
	if draft["seq"] != 3 || draft["lifecycle"].(SkillLifecycle).Grade != "bronze" || vs.draftLifecycleRequest != "h3" {
		t.Errorf("draft = %v (lifecycle asked for %q)", draft, vs.draftLifecycleRequest)
	}

	vs.state = skillVersionState{LiveVersionID: "v2", LiveSeq: 2}
	got = versionServer(vs, "partner", "skill:publish").skillVersionFields(context.Background(), "c1", "p1", "sk-1", "ws-1")
	if got["draft"] != nil || got["can_publish"] != true {
		t.Errorf("no edits: fields = %v; want no draft and can_publish for the owner", got)
	}
}

// Overwriting a rejected import changes what agents run, so it needs
// skill:publish; taking upstream into a draft of an active skill is an edit.
func TestReimportSkill_PublishOnlyWhenItReplacesLive(t *testing.T) {
	for status, want := range map[string]bool{"rejected": true, "scanning": true, "active": false} {
		t.Run(status, func(t *testing.T) {
			ps := &fakePluginStore{
				getSkillImportStatusFn: func(context.Context, string) (string, error) { return status, nil },
				getExternalImportFn: func(context.Context, string) (externalImportRow, bool, error) {
					return externalImportRow{}, false, nil // stop right after the permission checks
				},
			}
			s := reimportServer(ps, func(s *server) {
				s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS}
				s.skillVersions = &fakeSkillVersionStore{}
				s.rbac = &fakeRBAC{hasFn: func(perm, _, _ string) (bool, error) { return perm == "skill:write", nil }}
			})
			w := httptest.NewRecorder()
			s.handleReimportSkill(w, reimportRequest(t, "sk-1", ""))
			if denied := w.Code == http.StatusForbidden; denied != want {
				t.Fatalf("%s import with only skill:write: got %d, want denied=%v: %s", status, w.Code, want, w.Body.String())
			}
		})
	}
}
