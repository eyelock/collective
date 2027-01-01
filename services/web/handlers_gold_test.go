package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLoadGoldIntoPage(t *testing.T) {
	t.Run("locked when grade is not silver or gold", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{}`)
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "sk-1"})
		page := SkillEditorPage{Skill: map[string]any{"grade": "bronze"}}
		s.loadGoldIntoPage(r, sessionFrom(r.Context()), "sk-1", &page)
		if !page.GoldLocked || page.GoldEnrolled {
			t.Fatalf("expected locked/unenrolled, got: %+v", page)
		}
	})

	t.Run("unlocked + enrolled fills targets", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{
			"enrollment": {"cadence_days": 7, "spend_cap_cents": 500, "paused": false},
			"targets": [{"id":"t1","vendor":"anthropic","model":"claude-sonnet-5","next_check_at":"2026-07-08T00:00:00Z","last_status":"passed","last_pass_rate":0.9,"regressed":false}]
		}`)
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "kai", "id": "sk-1"})
		page := SkillEditorPage{Skill: map[string]any{"grade": "gold"}}
		s.loadGoldIntoPage(r, sessionFrom(r.Context()), "sk-1", &page)
		if page.GoldLocked {
			t.Fatal("expected unlocked for gold grade")
		}
		if !page.GoldEnrolled || page.GoldCadenceDays != 7 || page.GoldSpendCapCents != 500 {
			t.Fatalf("enrollment fields not filled: %+v", page)
		}
		if len(page.GoldTargets) != 1 {
			t.Fatalf("expected 1 target, got %d", len(page.GoldTargets))
		}
	})
}

func TestHandleGoldEnrollWeb_RendersPanel(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"silver"}`)
	gw := newFake().
		on(http.MethodPost, "/v1/skills/sk-1/gold/enroll", http.StatusCreated, `{}`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{
			"enrollment": {"cadence_days": 7, "spend_cap_cents": 500, "paused": false},
			"targets": [{"id":"t1","vendor":"anthropic","model":"claude-sonnet-5"}]
		}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/enroll",
		"model_pick=anthropic%7Cclaude-sonnet-5&cadence_days=7&spend_cap_cents=500",
		map[string]string{"slug": "kai", "id": "sk-1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleGoldEnrollWeb(rec, r)
	body := rec.Body.String()
	if !strings.Contains(body, "anthropic/claude-sonnet-5") {
		t.Errorf("expected the enrolled target rendered, got: %s", body)
	}
	// The composite model_pick value must actually reach the gateway as
	// separate typed vendor/model fields — a free-text field could send
	// anything, which is exactly what this picker exists to prevent.
	enrollReq := gw.lastTo(http.MethodPost, "/v1/skills/sk-1/gold/enroll")
	if enrollReq == nil {
		t.Fatal("expected an enroll call to reach the gateway")
	}
	var sent struct {
		Targets []struct{ Vendor, Model string } `json:"targets"`
	}
	if err := json.Unmarshal(enrollReq.body, &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Targets) != 1 || sent.Targets[0].Vendor != "anthropic" || sent.Targets[0].Model != "claude-sonnet-5" {
		t.Errorf("expected one target {anthropic, claude-sonnet-5}, got %+v", sent.Targets)
	}
}

func TestHandleGoldEnrollWeb_RejectsMissingModelPick(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"silver"}`)
	gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/enroll",
		"cadence_days=7&spend_cap_cents=500",
		map[string]string{"slug": "kai", "id": "sk-1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleGoldEnrollWeb(rec, r)
	if enrollReq := gw.lastTo(http.MethodPost, "/v1/skills/sk-1/gold/enroll"); enrollReq != nil {
		t.Fatal("must not call the gateway without a chosen model")
	}
	if !strings.Contains(rec.Body.String(), "Choose a model") {
		t.Errorf("expected the missing-model error copy, got: %s", rec.Body.String())
	}
}

func TestHandleGoldRunTargetWeb_Success(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"gold"}`)
	gw := newFake().
		on(http.MethodPost, "/v1/skills/sk-1/gold/targets/t1/run", http.StatusAccepted, `{"run_id":"r1","status":"queued"}`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{
			"enrollment": {"cadence_days": 7, "spend_cap_cents": 500, "paused": false},
			"targets": [{"id":"t1","vendor":"anthropic","model":"claude-sonnet-4-6"}]
		}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/targets/t1/run", "",
		map[string]string{"slug": "kai", "id": "sk-1", "target_id": "t1"})
	s.handleGoldRunTargetWeb(rec, r)
	if !strings.Contains(rec.Body.String(), "queued") {
		t.Errorf("expected the queued notice, got: %s", rec.Body.String())
	}
	if rec.Header().Get("HX-Trigger") == "" {
		t.Error("expected HX-Trigger to refresh history")
	}
}

func TestHandleGoldRunTargetWeb_OverCapShowsError(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"gold"}`)
	gw := newFake().
		on(http.MethodPost, "/v1/skills/sk-1/gold/targets/t1/run", http.StatusConflict, `{"error":"this month's Gold spend cap is already reached for this skill"}`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{"enrollment":{"cadence_days":7,"spend_cap_cents":0,"paused":false},"targets":[]}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/targets/t1/run", "",
		map[string]string{"slug": "kai", "id": "sk-1", "target_id": "t1"})
	s.handleGoldRunTargetWeb(rec, r)
	if !strings.Contains(rec.Body.String(), "spend cap") {
		t.Errorf("expected the cap error surfaced, got: %s", rec.Body.String())
	}
}

func TestHandleGoldStatusWeb_LockedState(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"bronze"}`)
	gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/unenroll", "",
		map[string]string{"slug": "kai", "id": "sk-1"})
	s.handleGoldUnenrollWeb(rec, r)
	if !strings.Contains(rec.Body.String(), "Earn") {
		t.Errorf("expected the locked-state copy, got: %s", rec.Body.String())
	}
}

func TestHandleGoldPatchWeb(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"gold"}`)
	gw := newFake().
		on(http.MethodPatch, "/v1/skills/sk-1/gold/enroll", http.StatusOK, `{}`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{
			"enrollment": {"cadence_days": 14, "spend_cap_cents": 1000, "paused": true},
			"targets": []
		}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/patch",
		"cadence_days=14&spend_cap_cents=1000&paused=true",
		map[string]string{"slug": "kai", "id": "sk-1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleGoldPatchWeb(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	patchReq := gw.lastTo(http.MethodPatch, "/v1/skills/sk-1/gold/enroll")
	if patchReq == nil {
		t.Fatal("expected a patch call to reach the gateway")
	}
	var sent map[string]any
	if err := json.Unmarshal(patchReq.body, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["cadence_days"] != float64(14) || sent["spend_cap_cents"] != float64(1000) || sent["paused"] != true {
		t.Errorf("expected cadence/cap/paused passed through, got %+v", sent)
	}
}

func TestHandleGoldAddTargetWeb_Success(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"gold"}`)
	gw := newFake().
		on(http.MethodPost, "/v1/skills/sk-1/gold/targets", http.StatusCreated, `{"id":"t2"}`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{
			"enrollment": {"cadence_days": 7, "spend_cap_cents": 500, "paused": false},
			"targets": [{"id":"t2","vendor":"openai","model":"gpt-5.4"}]
		}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/targets",
		"model_pick=openai%7Cgpt-5.4",
		map[string]string{"slug": "kai", "id": "sk-1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleGoldAddTargetWeb(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "openai/gpt-5.4") {
		t.Errorf("expected the new target rendered, got: %s", rec.Body.String())
	}
}

func TestHandleGoldAddTargetWeb_RejectsMissingModelPick(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"gold"}`)
	gw := newFake().on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/targets", "",
		map[string]string{"slug": "kai", "id": "sk-1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleGoldAddTargetWeb(rec, r)
	if addReq := gw.lastTo(http.MethodPost, "/v1/skills/sk-1/gold/targets"); addReq != nil {
		t.Fatal("must not call the gateway without a chosen model")
	}
	if !strings.Contains(rec.Body.String(), "Choose a model") {
		t.Errorf("expected the missing-model error copy, got: %s", rec.Body.String())
	}
}

func TestHandleGoldRemoveTargetWeb(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"gold"}`)
	gw := newFake().
		on(http.MethodDelete, "/v1/skills/sk-1/gold/targets/t1", http.StatusOK, `{"status":"removed"}`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{"enrollment":{"cadence_days":7,"spend_cap_cents":500,"paused":false},"targets":[]}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/targets/t1/remove", "",
		map[string]string{"slug": "kai", "id": "sk-1", "target_id": "t1"})
	s.handleGoldRemoveTargetWeb(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if gw.lastTo(http.MethodDelete, "/v1/skills/sk-1/gold/targets/t1") == nil {
		t.Fatal("expected a remove call to reach the gateway")
	}
}

// A refused change shows the gateway's reason, and a member who may not raise
// the spend is offered no control that does.
func TestGoldWeb_RefusalShownAndControlsHidden(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"grade":"gold"}`)
	gw := newFake().
		on(http.MethodPatch, "/v1/skills/sk-1/gold/enroll", http.StatusForbidden, `{"error":"only the enroller"}`).
		on(http.MethodGet, "/v1/skills/sk-1/gold", http.StatusOK, `{
			"enrollment": {"cadence_days": 7, "spend_cap_cents": 500, "paused": true},
			"targets": [], "can_raise": false
		}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/gold/patch", "spend_cap_cents=900&paused=false",
		map[string]string{"slug": "kai", "id": "sk-1"})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.handleGoldPatchWeb(rec, r)
	got := rec.Body.String()
	if !strings.Contains(got, "only the enroller") {
		t.Errorf("expected the refusal, got: %s", got)
	}
	for _, control := range []string{"Add model", "Resume</button>"} {
		if strings.Contains(got, control) {
			t.Errorf("offered %q to a member who may not use it", control)
		}
	}
	// On paused checks they can still save a reduction, which keeps the pause.
	for _, want := range []string{`name="paused" value="true"`, "Save</button>"} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q on a paused enrollment, got: %s", want, got)
		}
	}
	if !strings.Contains(got, "Un-enroll") {
		t.Error("expected the member to keep the means to stop the spend")
	}
}
