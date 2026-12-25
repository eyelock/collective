package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	pausedMark = "Paused: its owner is deactivated"
	pausedHint = "Connect a collective-owned credential to replace it"
)

func TestPausedBindingMark(t *testing.T) {
	pages := map[string]func(t *testing.T, bindings string, admin bool) string{
		"forum": func(t *testing.T, bindings string, admin bool) string {
			gw := newFake().
				on(http.MethodGet, "/v1/forums/f1", 200, `{"forum_id":"f1","name":"General","can_manage":true,"discussions":[]}`).
				on(http.MethodGet, "/v1/forums/f1/bindings", 200, bindings)
			srv := newTestServer(t, nil, gw, nil)
			req := ctxReq(http.MethodGet, "/forums/f1", "", map[string]string{"id": "f1"})
			sessionFrom(req.Context()).IsCollectiveAdmin = admin
			rec := httptest.NewRecorder()
			srv.handleForumDetail(rec, req)
			return rec.Body.String()
		},
		"ticket": func(t *testing.T, bindings string, admin bool) string {
			gw := newFake().
				on(http.MethodGet, "/v1/tickets/t1", 200, `{"ticket":{"title":"Task one","status":"open"}}`).
				on(http.MethodGet, "/v1/tickets/t1/bindings", 200, bindings)
			srv := newTestServer(t, nil, gw, nil)
			req := ctxReq(http.MethodGet, "/collab/task/t1", "", map[string]string{"kind": "task", "id": "t1"})
			sessionFrom(req.Context()).IsCollectiveAdmin = admin
			rec := httptest.NewRecorder()
			srv.handleCollabDetail(rec, req)
			return rec.Body.String()
		},
	}
	for name, render := range pages {
		for _, tc := range []struct {
			name          string
			paused, admin bool
		}{
			{"paused, can replace", true, true},
			{"paused, cannot replace", true, false},
			{"not paused", false, true},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				paused := "false"
				if tc.paused {
					paused = "true"
				}
				body := render(t, `{"bindings":[{"id":"b1","adapter_type":"slack","external_ref":"C123","paused":`+paused+`}]}`, tc.admin)
				if !strings.Contains(body, "C123") {
					t.Fatalf("binding not rendered: %s", body)
				}
				if got := strings.Contains(body, pausedMark); got != tc.paused {
					t.Errorf("mark shown = %v, want %v", got, tc.paused)
				}
				if got := strings.Contains(body, pausedHint); got != (tc.paused && tc.admin) {
					t.Errorf("hint shown = %v, want %v", got, tc.paused && tc.admin)
				}
			})
		}
	}
}
