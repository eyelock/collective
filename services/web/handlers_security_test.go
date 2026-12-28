package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLoadSecurityIntoPage(t *testing.T) {
	t.Run("terminal scan fills ShieldStatus", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK,
			`[{"scan_id":"scan-1","status":"flagged","severity":"high","created_at":"2026-06-30T08:55:30Z"}]`)
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "sk-1"})
		var page SkillEditorPage
		s.loadSecurityIntoPage(r, sessionFrom(r.Context()), "sk-1", &page)
		if page.ShieldStatus != "flagged" || page.ShieldSeverity != "high" || page.ActiveSecurityScanID != "" {
			t.Fatalf("page not filled: %+v", page)
		}
	})

	t.Run("in-flight scan sets ActiveSecurityScanID, not ShieldStatus", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK,
			`[{"scan_id":"scan-2","status":"running","severity":"","created_at":"2026-06-30T08:55:30Z"}]`)
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "sk-1"})
		var page SkillEditorPage
		s.loadSecurityIntoPage(r, sessionFrom(r.Context()), "sk-1", &page)
		if page.ActiveSecurityScanID != "scan-2" || page.ShieldStatus != "" {
			t.Fatalf("page not filled: %+v", page)
		}
	})

	t.Run("no scans yet leaves page zero", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK, `[]`)
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "sk-1"})
		var page SkillEditorPage
		s.loadSecurityIntoPage(r, sessionFrom(r.Context()), "sk-1", &page)
		if page.ShieldStatus != "" || page.ActiveSecurityScanID != "" {
			t.Fatalf("expected zero page, got: %+v", page)
		}
	})

	t.Run("gateway error leaves page zero, does not block the editor", func(t *testing.T) {
		gw := newFake().onErr(http.MethodGet, "/v1/skills/sk-1/security/runs", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "sk-1"})
		var page SkillEditorPage
		s.loadSecurityIntoPage(r, sessionFrom(r.Context()), "sk-1", &page)
		if page.ShieldStatus != "" || page.ActiveSecurityScanID != "" {
			t.Fatalf("expected zero page on error, got: %+v", page)
		}
	})
}

func TestHandleSecurityScanRunWeb(t *testing.T) {
	t.Run("accepted → polling fragment", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/skills/sk-1/security/runs", http.StatusAccepted,
			`{"scan_id":"scan-1","status":"queued"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/security", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSecurityScanRunWeb(rec, r)
		if !strings.Contains(rec.Body.String(), "Scanning") {
			t.Errorf("expected polling fragment, got: %s", rec.Body.String())
		}
		if rec.Header().Get("HX-Trigger") == "" {
			t.Error("expected HX-Trigger to refresh history")
		}
	})

	t.Run("gateway 400 → error fragment with the gateway's message", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/skills/sk-1/security/runs", http.StatusBadRequest,
			`{"error":"no security scanners are configured"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/security", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSecurityScanRunWeb(rec, r)
		if !strings.Contains(rec.Body.String(), "no security scanners are configured") {
			t.Errorf("expected the gateway's error message, got: %s", rec.Body.String())
		}
	})
}

func TestHandleSkillGradeChipPoll(t *testing.T) {
	t.Run("scan still in flight → chip re-polls itself", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
			`{"id":"sk-1","name":"x","grade":"","lifecycle":{}}`)
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK,
			`[{"scan_id":"scan-1","status":"running","severity":"","created_at":"2026-06-30T08:55:30Z"}]`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/grade-chip", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSkillGradeChipPoll(rec, r)
		body := rec.Body.String()
		if !strings.Contains(body, "grade-chip") || !strings.Contains(body, "hx-trigger") {
			t.Errorf("want the chip to keep polling while non-terminal, got: %s", body)
		}
		if !strings.Contains(body, "Scanning") {
			t.Errorf("want the Scanning badge while a scan is in flight, got: %s", body)
		}
	})

	t.Run("scan resolved clean → chip stops polling", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
			`{"id":"sk-1","name":"x","grade":"","lifecycle":{}}`)
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK,
			`[{"scan_id":"scan-1","status":"clean","severity":"","created_at":"2026-06-30T08:55:30Z"}]`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/grade-chip", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSkillGradeChipPoll(rec, r)
		body := rec.Body.String()
		if strings.Contains(body, "hx-trigger") {
			t.Errorf("want polling to stop once the shield scan is terminal, got: %s", body)
		}
		if !strings.Contains(body, "Clean") {
			t.Errorf("want the Clean badge, got: %s", body)
		}
	})

	t.Run("a draft's clean scan does not shield live", func(t *testing.T) {
		// ADR-0186 §5: the newest scan examined a draft; live was never scanned.
		reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
			`{"id":"sk-1","name":"x","grade":"","lifecycle":{"shield":""}}`)
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK,
			`[{"scan_id":"scan-1","status":"clean","severity":"","created_at":"2026-06-30T08:55:30Z"}]`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/grade-chip", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSkillGradeChipPoll(rec, r)
		body := rec.Body.String()
		if strings.Contains(body, "Clean") || !strings.Contains(body, "Not yet scanned") {
			t.Errorf("want live shown as not yet scanned, got: %s", body)
		}
	})

	t.Run("registry error renders the chip without crashing", func(t *testing.T) {
		reg := newFake().onErr(http.MethodGet, "/v1/skills/sk-1", errMeterDown)
		s := newTestServer(t, reg, newFake(), nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/grade-chip", "", map[string]string{"slug": "kai", "id": "sk-1"})
		s.handleSkillGradeChipPoll(rec, r)
		if rec.Code != http.StatusOK {
			t.Errorf("want 200 even on a lost-track error (nothing left to retry against), got %d", rec.Code)
		}
	})
}

func TestHandleSecurityPoll(t *testing.T) {
	t.Run("terminal → scorecard fragment", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs/scan-1", http.StatusOK,
			`{"scan_id":"scan-1","status":"clean","severity":"","created_at":"2026-06-30T08:55:30Z","results":[{"adapter":"skillspector","status":"passed","risk_score":2,"severity":"","findings":[]}]}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/security-runs/scan-1", "",
			map[string]string{"slug": "kai", "id": "sk-1", "scan_id": "scan-1"})
		s.handleSecurityPoll(rec, r)
		if !strings.Contains(rec.Body.String(), "Clean") {
			t.Errorf("expected clean scorecard, got: %s", rec.Body.String())
		}
	})

	t.Run("still running → polling fragment", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs/scan-1", http.StatusOK,
			`{"scan_id":"scan-1","status":"running"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/security-runs/scan-1", "",
			map[string]string{"slug": "kai", "id": "sk-1", "scan_id": "scan-1"})
		s.handleSecurityPoll(rec, r)
		if !strings.Contains(rec.Body.String(), "Scanning") {
			t.Errorf("expected polling fragment, got: %s", rec.Body.String())
		}
	})
}

// TestHandleSkillEditorEdit_LoadsSecurity covers the plugin-scoped skill-edit
// route's loadSecurityIntoPage call site (mirrors the existing
// TestHandleWorkspaceSkillEdit_Success coverage for the bare workspace route).
func TestHandleSkillEditorEdit_LoadsSecurity(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1",
		http.StatusOK, `{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi"}`)
	gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK,
		`[{"scan_id":"scan-1","status":"clean","severity":"","created_at":"2026-06-30T08:55:30Z"}]`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	s.handleSkillEditorEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/plugins/p1/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "plugin_id": "p1", "skill_id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Clean") {
		t.Errorf("expected the live shield chip to render Clean, got body without it")
	}
}

func TestHandleSecurityHistory(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/security/runs", http.StatusOK,
		`[{"scan_id":"scan-1","status":"clean","severity":"","created_at":"2026-06-30T08:55:30Z"}]`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/security-history", "", map[string]string{"slug": "kai", "id": "sk-1"})
	s.handleSecurityHistory(rec, r)
	if !strings.Contains(rec.Body.String(), "clean") {
		t.Errorf("expected history table, got: %s", rec.Body.String())
	}
}
