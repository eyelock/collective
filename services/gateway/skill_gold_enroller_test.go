package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

const goldOtherMember = "33333333-3333-3333-3333-333333333333"

// enrolledBy is a server with one enrollment held by the named member, on which
// the caller may write to the skill.
func enrolledBy(member string) (*server, *fakeGoldStore) {
	f := &fakeGoldStore{
		hasSilver: true, found: true, addTargetID: "t-1",
		enrollment: goldEnrollment{SkillID: vUUID, EnrolledBy: member, CadenceDays: 7, SpendCapCents: 500},
	}
	s := goldServer(f)
	s.routingCandidates = &fakeRoutingCandidateStore{stateFound: true, workspaceID: accessWorkspace}
	return s, f
}

func serveGold(h http.HandlerFunc, method, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, goldReq(method, "/v1/skills/s1/gold", body, vUUID))
	return w
}

func TestGoldAddTarget_OnlyTheEnroller(t *testing.T) {
	const body = `{"vendor":"openai","model":"gpt-5"}`
	s, f := enrolledBy(goldOtherMember)
	if w := serveGold(s.handleGoldAddTarget, http.MethodPost, body); w.Code != http.StatusForbidden || f.addedModel != "" {
		t.Fatalf("another member: status = %d, added %q; want 403 and nothing", w.Code, f.addedModel)
	}
	s, f = enrolledBy(vCaller)
	if w := serveGold(s.handleGoldAddTarget, http.MethodPost, body); w.Code != http.StatusCreated || f.enroller != vCaller {
		t.Fatalf("enroller: status = %d, enroller %q; want 201 and the caller", w.Code, f.enroller)
	}
}

func TestGoldEnroll_RefusedWhileAnotherMemberHoldsIt(t *testing.T) {
	s, f := enrolledBy(goldOtherMember)
	f.enrollErr = errGoldNotEnroller
	w := serveGold(s.handleGoldEnroll, http.MethodPost, `{"targets":[{"vendor":"openai","model":"gpt-5"}]}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Only the member who enrolled") {
		t.Fatalf("status = %d, body = %s; want 403 naming who may", w.Code, w.Body.String())
	}
}

func TestGoldPatch_WhoMayRaise(t *testing.T) {
	cases := []struct {
		name, enroller, raiser string
		lostWrite              bool
	}{
		{"another member only reduces", goldOtherMember, "", false},
		{"the enroller raises", vCaller, vCaller, false},
		{"an enroller without write access only reduces", vCaller, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, f := enrolledBy(c.enroller)
			f.lostWrite = map[string]bool{vCaller: c.lostWrite}
			f.raiser = "unset"
			if w := serveGold(s.handleGoldPatch, http.MethodPatch, `{"paused":true}`); w.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if f.raiser != c.raiser {
				t.Errorf("raiser = %q, want %q", f.raiser, c.raiser)
			}
		})
	}
}

func TestGoldPatch_RefusalAndErrors(t *testing.T) {
	s, f := enrolledBy(goldOtherMember)
	f.patchErr = errGoldNotEnroller
	if w := serveGold(s.handleGoldPatch, http.MethodPatch, `{"spend_cap_cents":900}`); w.Code != http.StatusForbidden {
		t.Errorf("refused patch: status = %d, want 403", w.Code)
	}
	f.patchErr = errors.New("down")
	if w := serveGold(s.handleGoldPatch, http.MethodPatch, `{"paused":true}`); w.Code != http.StatusInternalServerError {
		t.Errorf("store failure: status = %d, want 500", w.Code)
	}
	f.getErr = errors.New("down")
	if w := serveGold(s.handleGoldPatch, http.MethodPatch, `{"paused":true}`); w.Code != http.StatusInternalServerError {
		t.Errorf("read failure: status = %d, want 500", w.Code)
	}
	s, f = enrolledBy(vCaller)
	f.permErr = errors.New("down")
	if w := serveGold(s.handleGoldPatch, http.MethodPatch, `{"paused":true}`); w.Code != http.StatusInternalServerError {
		t.Errorf("permission failure: status = %d, want 500", w.Code)
	}
}

// The enrolling member keeps the means to stop their own spend, even after they
// lose access to the skill. Another member without access has none.
func TestGoldStop_EnrollerKeepsItWithoutAccess(t *testing.T) {
	stops := map[string]func(s *server) (http.HandlerFunc, string, string){
		"unenroll": func(s *server) (http.HandlerFunc, string, string) { return s.handleGoldUnenroll, http.MethodDelete, "" },
		"remove target": func(s *server) (http.HandlerFunc, string, string) {
			return s.handleGoldRemoveTarget, http.MethodDelete, ""
		},
		"pause": func(s *server) (http.HandlerFunc, string, string) {
			return s.handleGoldPatch, http.MethodPatch, `{"paused":true}`
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			for _, c := range []struct {
				enroller string
				want     int
			}{{vCaller, http.StatusOK}, {goldOtherMember, http.StatusNotFound}} {
				s, f := enrolledBy(c.enroller)
				s.perms = grantPerms{}
				f.lostWrite = map[string]bool{vCaller: true}
				h, method, body := stop(s)
				if w := serveGold(h, method, body); w.Code != c.want {
					t.Errorf("enrolled by %s: status = %d, want %d", c.enroller, w.Code, c.want)
				}
			}
		})
	}
}

// Keeping the means to reduce or stop is not a way to read the enrollment.
func TestGoldPatch_StatusOnlyForAReader(t *testing.T) {
	read := grantPerms{grants: []string{"skill:read|workspace|" + accessWorkspace}}
	for _, c := range []struct {
		name  string
		perms grantPerms
		reads bool
	}{{"without read access", grantPerms{}, false}, {"with read access", read, true}} {
		t.Run(c.name, func(t *testing.T) {
			s, f := enrolledBy(vCaller)
			s.perms = c.perms
			f.lostWrite = map[string]bool{vCaller: true}
			w := serveGold(s.handleGoldPatch, http.MethodPatch, `{}`)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if got := strings.Contains(w.Body.String(), `"enrollment"`); got != c.reads {
				t.Errorf("enrollment returned = %v, want %v: %s", got, c.reads, w.Body.String())
			}
		})
	}
	s, f := enrolledBy(vCaller)
	s.perms = grantPerms{err: errors.New("down")}
	f.raiser = "unset"
	if w := serveGold(s.handleGoldPatch, http.MethodPatch, `{"paused":true}`); w.Code != http.StatusInternalServerError || f.raiser != "unset" {
		t.Errorf("read check failure: status = %d, raiser %q; want 500 and no change", w.Code, f.raiser)
	}
}

func TestGoldStatus_CanRaise(t *testing.T) {
	cases := []struct {
		name, enroller string
		lostWrite      bool
		want           bool
	}{
		{"enroller", vCaller, false, true},
		{"enroller without write access", vCaller, true, false},
		{"another member", goldOtherMember, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, f := enrolledBy(c.enroller)
			f.lostWrite = map[string]bool{vCaller: c.lostWrite}
			w := serveGold(s.handleGoldStatus, http.MethodGet, "")
			var got goldStatus
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.CanRaise != c.want {
				t.Errorf("can_raise = %v, want %v", got.CanRaise, c.want)
			}
		})
	}
	s, f := enrolledBy(vCaller)
	f.permErr = errors.New("down")
	if w := serveGold(s.handleGoldStatus, http.MethodGet, ""); w.Code != http.StatusInternalServerError {
		t.Errorf("permission failure: status = %d, want 500", w.Code)
	}
}

func TestRunGoldSweep_EnrollerWithoutAccessStopsTheChecks(t *testing.T) {
	due := []dueTarget{
		{TargetID: "t1", SkillID: "s1", EnrolledBy: vCaller, SpendCapCents: 500},
		{TargetID: "t2", SkillID: "s1", EnrolledBy: vCaller, SpendCapCents: 500},
	}
	gold := &fakeGoldStore{
		due: due, lostWrite: map[string]bool{vCaller: true},
		hashes: map[string]string{"s1": "h"}, hashFound: map[string]bool{"s1": true},
	}
	silver := &fakeSilverStore{insertID: "run-1"}
	jobs := &fakeEvalJobs{}
	if err := sweepServer(gold, silver, jobs).runGoldSweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if silver.insertRow.SkillID != "" || len(gold.skipped) != 0 {
		t.Fatalf("a check still ran: %+v, skipped %v", silver.insertRow, gold.skipped)
	}
	if gold.patch.Paused == nil || !*gold.patch.Paused || gold.raiser != "" {
		t.Errorf("patch = %+v by %q, want a pause by nobody", gold.patch, gold.raiser)
	}
	if len(gold.notified) != 1 || gold.notified[0] != "skill.gold.access_lost" || gold.notifiedTo[0] != vCaller {
		t.Errorf("notified = %v to %v, want the enroller once", gold.notified, gold.notifiedTo)
	}

	// A check that can't be made spends nothing and changes nothing; a pause
	// that fails tells nobody, so the next sweep tries again.
	for name, f := range map[string]*fakeGoldStore{
		"check fails": {permErr: errors.New("down")},
		"pause fails": {lostWrite: map[string]bool{vCaller: true}, patchErr: errors.New("down")},
	} {
		f.due, f.hashes, f.hashFound = due, gold.hashes, gold.hashFound
		silver := &fakeSilverStore{insertID: "run-1"}
		if err := sweepServer(f, silver, &fakeEvalJobs{}).runGoldSweep(context.Background()); err != nil {
			t.Fatal(err)
		}
		if silver.insertRow.SkillID != "" || len(f.notified) != 0 {
			t.Errorf("%s: ran %+v, notified %v", name, silver.insertRow, f.notified)
		}
	}
}

func TestFinishGoldRun_AnotherMembersErrorRunBringsNoRetryForward(t *testing.T) {
	for _, c := range []struct {
		caller  string
		retries int
	}{{vCaller, 1}, {goldOtherMember, 0}} {
		gold := &fakeGoldStore{}
		s := sweepServer(gold, &fakeSilverStore{}, &fakeEvalJobs{})
		s.finishGoldRun(context.Background(), SilverEvalArgs{CallerID: c.caller, EnrolledBy: vCaller}, 0, evals.StatusError)
		if len(gold.retried) != c.retries {
			t.Errorf("run by %s: retries = %d, want %d", c.caller, len(gold.retried), c.retries)
		}
	}
}
