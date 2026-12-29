package forums

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// Tests for handler paths not reached by store_test.go: HandleMyDiscussions,
// HandleMuteDiscussion/HandleUnmuteDiscussion, HandleGetDiscussion, and error
// paths in HandleListForums/HandleGetForum/HandleStartDiscussion.

func TestHandleListForums_StoreError(t *testing.T) {
	rec := httptest.NewRecorder()
	depsFor(&fakeStore{forumsErr: errors.New("db down")}).
		HandleListForums(rec, ctxReq(http.MethodGet, "/v1/forums", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestHandleMyDiscussions(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{participating: []DiscussionSummary{{ID: vUUID}}}).
			HandleMyDiscussions(rec, ctxReq(http.MethodGet, "/v1/me/discussions", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{participateErr: errors.New("boom")}).
			HandleMyDiscussions(rec, ctxReq(http.MethodGet, "/v1/me/discussions", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestHandleToggleDiscussionMute(t *testing.T) {
	discPath := map[string]string{"id": vUUID}

	t.Run("mute invalid id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{}).
			HandleMuteDiscussion(rec, ctxReq(http.MethodPost, "/", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("mute ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{}).
			HandleMuteDiscussion(rec, ctxReq(http.MethodPost, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("unmute ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{}).
			HandleUnmuteDiscussion(rec, ctxReq(http.MethodPost, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("mute store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{muteErr: errors.New("fail")}).
			HandleMuteDiscussion(rec, ctxReq(http.MethodPost, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestHandleGetForum_Errors(t *testing.T) {
	forumPath := map[string]string{"id": vUUID}

	t.Run("forum lookup error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{forumErr: errors.New("timeout")}).
			HandleGetForum(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, forumPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("discussions query error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{discErr: errors.New("boom")}).
			HandleGetForum(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, forumPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("authz hint failure degrades to owns=false/canManage=false, still 200", func(t *testing.T) {
		d := depsFor(&fakeStore{})
		d.Bindings = &fakeBindings{authzErr: errors.New("perms unavailable")}
		rec := httptest.NewRecorder()
		d.HandleGetForum(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, forumPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (authz hint failure is non-fatal)", rec.Code)
		}
		var got forumDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("response not JSON: %v", err)
		}
		if got.Owns || got.CanManage {
			t.Errorf("got owns=%v canManage=%v, want both false on authz error", got.Owns, got.CanManage)
		}
	})
}

func TestHandleGetDiscussion(t *testing.T) {
	discPath := map[string]string{"id": vUUID}

	t.Run("invalid discussion id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{}).
			HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, map[string]string{"id": "bad"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{getDiscErr: pgx.ErrNoRows}).
			HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("lookup error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{getDiscErr: errors.New("fail")}).
			HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("messages error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{messagesErr: errors.New("boom")}).
			HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		depsFor(&fakeStore{getDisc: DiscussionSummary{ID: vUUID}}).
			HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("since cursor passes to the store and next_cursor is the newest msg time (ADR-0141)", func(t *testing.T) {
		newest := time.Date(2026, 6, 30, 12, 0, 0, 123456789, time.UTC)
		fs := &fakeStore{
			getDisc: DiscussionSummary{ID: vUUID},
			messages: []MessageView{
				{ID: "m1", Body: "a", postedAt: newest.Add(-time.Minute)},
				{ID: "m2", Body: "b", postedAt: newest},
			},
		}
		cursor := "2026-06-30T11:59:00Z"
		rec := httptest.NewRecorder()
		depsFor(fs).HandleGetDiscussion(rec, ctxReq(http.MethodGet,
			"/?since="+url.QueryEscape(cursor), "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if fs.lastSince != cursor {
			t.Errorf("since passed to store = %q, want %q", fs.lastSince, cursor)
		}
		var got discussionDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("response not JSON: %v", err)
		}
		if want := newest.Format(time.RFC3339Nano); got.NextCursor != want {
			t.Errorf("next_cursor = %q, want %q (newest message's full-precision time)", got.NextCursor, want)
		}
	})
	t.Run("no messages → next_cursor echoes the request cursor (never rewinds)", func(t *testing.T) {
		fs := &fakeStore{getDisc: DiscussionSummary{ID: vUUID}} // messages nil
		cursor := "2026-06-30T12:00:00Z"
		rec := httptest.NewRecorder()
		depsFor(fs).HandleGetDiscussion(rec, ctxReq(http.MethodGet,
			"/?since="+url.QueryEscape(cursor), "", vCaller, vSlug, discPath))
		var got discussionDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("response not JSON: %v", err)
		}
		if got.NextCursor != cursor {
			t.Errorf("next_cursor = %q, want echoed %q", got.NextCursor, cursor)
		}
	})

	// #601 — the initial load (no since, no before) is capped to
	// discussionPageSize, never the whole thread, and surfaces has_older /
	// prev_cursor so the web layer can offer "Load older messages".
	t.Run("initial load (no since, no before) requests discussionPageSize and surfaces has_older/prev_cursor", func(t *testing.T) {
		oldest := time.Date(2026, 6, 30, 11, 0, 0, 0, time.UTC)
		fs := &fakeStore{
			getDisc: DiscussionSummary{ID: vUUID},
			messages: []MessageView{
				{ID: "m1", Body: "a", postedAt: oldest},
				{ID: "m2", Body: "b", postedAt: oldest.Add(time.Minute)},
			},
			messagesHasOlder: true,
		}
		rec := httptest.NewRecorder()
		depsFor(fs).HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if fs.lastSince != "" || fs.lastBefore != "" {
			t.Errorf("initial load should pass empty since/before, got since=%q before=%q", fs.lastSince, fs.lastBefore)
		}
		if fs.lastLimit != discussionPageSize {
			t.Errorf("limit passed to store = %d, want discussionPageSize=%d", fs.lastLimit, discussionPageSize)
		}
		var got discussionDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("response not JSON: %v", err)
		}
		if !got.HasOlder {
			t.Error("has_older = false, want true (store reported more)")
		}
		if want := oldest.Format(time.RFC3339Nano); got.PrevCursor != want {
			t.Errorf("prev_cursor = %q, want %q (oldest message in this batch)", got.PrevCursor, want)
		}
	})

	t.Run("?before= drives a backward Load-older page, forwarded to the store", func(t *testing.T) {
		fs := &fakeStore{getDisc: DiscussionSummary{ID: vUUID}}
		before := "2026-06-30T11:00:00Z"
		rec := httptest.NewRecorder()
		depsFor(fs).HandleGetDiscussion(rec, ctxReq(http.MethodGet,
			"/?before="+url.QueryEscape(before), "", vCaller, vSlug, discPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if fs.lastBefore != before {
			t.Errorf("before passed to store = %q, want %q", fs.lastBefore, before)
		}
	})

	t.Run("last page (has_older false) → the web layer knows to stop offering Load older", func(t *testing.T) {
		fs := &fakeStore{getDisc: DiscussionSummary{ID: vUUID}, messagesHasOlder: false}
		rec := httptest.NewRecorder()
		depsFor(fs).HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, discPath))
		var got discussionDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("response not JSON: %v", err)
		}
		if got.HasOlder {
			t.Error("has_older = true, want false")
		}
	})
}

func TestHandleStartDiscussion_InvalidJSON(t *testing.T) {
	forumPath := map[string]string{"id": vUUID}
	rec := httptest.NewRecorder()
	depsFor(&fakeStore{}).
		HandleStartDiscussion(rec, ctxReq(http.MethodPost, "/", "{bad", vCaller, vSlug, forumPath))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleStartDiscussion_DiscussionsRestricted(t *testing.T) {
	forumPath := map[string]string{"id": vUUID}
	body := `{"topic":"Release","text":"v1.0 shipped"}`
	restricted := ForumSummary{ID: vUUID, DiscussionsRestricted: true}

	doWithAuthz := func(owns, manage bool) *httptest.ResponseRecorder {
		fs := &fakeStore{forum: restricted}
		d := depsFor(fs)
		d.Bindings = &fakeBindings{owns: owns, manage: manage}
		rec := httptest.NewRecorder()
		d.HandleStartDiscussion(rec, ctxReq(http.MethodPost, "/", body, vCaller, vSlug, forumPath))
		return rec
	}

	t.Run("non-owner → 403", func(t *testing.T) {
		if rec := doWithAuthz(false, false); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("owner/admin → 200", func(t *testing.T) {
		if rec := doWithAuthz(true, true); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("authz check errors → 500", func(t *testing.T) {
		fs := &fakeStore{forum: restricted}
		d := depsFor(fs)
		d.Bindings = &fakeBindings{authzErr: errors.New("perms unavailable")}
		rec := httptest.NewRecorder()
		d.HandleStartDiscussion(rec, ctxReq(http.MethodPost, "/", body, vCaller, vSlug, forumPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestHandleStartDiscussion_OpenThreadFails(t *testing.T) {
	forumPath := map[string]string{"id": vUUID}
	fs := &fakeStore{forum: ForumSummary{ID: vUUID}, startErr: errors.New("insert failed")}
	rec := httptest.NewRecorder()
	depsFor(fs).HandleStartDiscussion(rec, ctxReq(http.MethodPost, "/", `{"topic":"t","text":"hi"}`, vCaller, vSlug, forumPath))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// TestHandleGetDiscussion_ExternalAuthorResolution exercises the
// binding-scoped external-author resolution branch: a discussion with a
// binding present builds the adapter list (mirrored/ScopeAdapters), and a
// message whose external author doesn't resolve falls back to the
// humanized-adapter badge.
func TestHandleGetDiscussion_ExternalAuthorResolution(t *testing.T) {
	discPath := map[string]string{"id": vUUID}
	fs := &fakeStore{
		getDisc: DiscussionSummary{ID: vUUID},
		messages: []MessageView{
			{ID: "m1", Body: "hi", AuthorExternal: "someone@example.com"},
		},
	}
	d := depsFor(fs)
	d.Bindings = &fakeBindings{listResult: []BindingRef{{AdapterType: "github"}}}
	// default fakeExternalAuthors.ResolveRowAuthors answers nothing → the
	// AuthorExternal message stays unresolved and falls to the badge branch.
	rec := httptest.NewRecorder()
	d.HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, discPath))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGetDiscussion_PersonalOriginMapsOnlyItsOwner(t *testing.T) {
	fs := &fakeStore{
		getDisc: DiscussionSummary{ID: vUUID},
		messages: []MessageView{{ID: "m1", Body: "hi", AuthorExternal: "UKAI",
			ExternalOrigin: inbound.Origin{Personal: true, OwnerPartnerID: "p-sam"}}},
	}
	d := depsFor(fs)
	d.Bindings = &fakeBindings{listResult: []BindingRef{{AdapterType: "slack"}}}
	d.ExternalAuthors = fakeExternalAuthors{hits: map[string]inbound.ResolvedAuthor{"UKAI": {PartnerID: "p-kai", Username: "kai"}}}
	rec := httptest.NewRecorder()
	d.HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, map[string]string{"id": vUUID}))
	body := rec.Body.String()
	if strings.Contains(body, `"author_username":"kai"`) || !strings.Contains(body, `"author_external":"UKAI"`) {
		t.Errorf("want the handle still external, got %s", body)
	}
}

// Each unmapped message is asked about by its own integration and time.
func TestHandleGetDiscussion_ResolvesEachRowByItsOrigin(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
	fs := &fakeStore{
		getDisc: DiscussionSummary{ID: vUUID},
		messages: []MessageView{
			{ID: "m1", Body: "hi", AuthorExternal: "UKAI", ExternalOrigin: inbound.Origin{IntegrationID: "i1", At: at}},
			{ID: "m2", Body: "yo", AuthorExternal: "UKAI", ExternalOrigin: inbound.Origin{IntegrationID: "i2", At: at}},
		},
	}
	d := depsFor(fs)
	d.Bindings = &fakeBindings{}
	var asked []inbound.ExternalAuthorRef
	d.ExternalAuthors = fakeExternalAuthors{asked: &asked}
	rec := httptest.NewRecorder()
	d.HandleGetDiscussion(rec, ctxReq(http.MethodGet, "/", "", vCaller, vSlug, map[string]string{"id": vUUID}))
	want := []inbound.ExternalAuthorRef{
		{IntegrationID: "i1", Address: "UKAI", At: at},
		{IntegrationID: "i2", Address: "UKAI", At: at},
	}
	if !slices.Equal(asked, want) {
		t.Errorf("asked = %+v, want %+v", asked, want)
	}
}
