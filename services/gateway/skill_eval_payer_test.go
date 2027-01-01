package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// Who pays for an eval run a member starts (ADR-0156 §4): the collective's
// setting, the key each payer uses, and what the usage records say.

const (
	runnersKey     = "sk-runners-own"
	collectivesKey = "sk-collective"
	platformsKey   = "sk-platform"
)

// fakeEvalSettings is the collective's setting.
type fakeEvalSettings struct {
	payer    string
	getErr   error
	setErr   error
	setBy    string
	setCalls int
}

func (f *fakeEvalSettings) EvalPayer(context.Context, string) (string, error) {
	if f.payer == "" {
		return payerMember, f.getErr
	}
	return f.payer, f.getErr
}

func (f *fakeEvalSettings) SetEvalPayer(_ context.Context, _, payer, by string) error {
	f.payer, f.setBy = payer, by
	f.setCalls++
	return f.setErr
}

// scopedKeys holds keys by owner, as ResolveLLMKey finds them: the caller's own
// first, then the collective's.
type scopedKeys struct {
	fakeLLMDispatchStore
	own        map[string]string // partner id → key
	collective string
}

func (k scopedKeys) ResolveLLMKey(_ context.Context, _, callerID, _ string) (string, string, bool, error) {
	if key, ok := k.own[callerID]; ok && callerID != "" {
		return key, keySourcePartner, true, nil
	}
	if k.collective != "" {
		return k.collective, keySourceCollective, true, nil
	}
	return "", "", false, nil
}

// keyedModel answers every call and records the key each one was made with.
func keyedModel(t *testing.T, platformKey string) (*LLMClient, *[]string) {
	t.Helper()
	used := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*used = append(*used, r.Header.Get("x-api-key"))
		raw, _ := io.ReadAll(r.Body)
		text := "hello there"
		if strings.Contains(string(raw), "near-miss") {
			text = `{"decoys":["a decoy skill"]}`
		}
		reply, _ := json.Marshal(map[string]any{
			"type": "message", "model": failTestModel,
			"content": []map[string]string{{"type": "text", "text": text}},
			"usage":   map[string]int{"input_tokens": 1, "output_tokens": 1},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	return &LLMClient{APIKey: platformKey, Model: failTestModel, Endpoint: srv.URL, HTTP: srv.Client()}, used
}

type billed struct{ Caller, Owner, Payer, KeySource string }

func billedRecords(t *testing.T, ob any) []billed {
	t.Helper()
	var out []billed
	for _, ev := range ob.(*fakeOutboxStore).events {
		if ev.eventType != "llm.usage" {
			continue
		}
		var p struct {
			Caller    string `json:"caller_partner"`
			Owner     string `json:"owner_partner"`
			Payer     string `json:"payer"`
			KeySource string `json:"key_source"`
		}
		if err := json.Unmarshal(ev.payload, &p); err != nil {
			t.Fatalf("decode llm.usage: %v", err)
		}
		out = append(out, billed{p.Caller, p.Owner, p.Payer, p.KeySource})
	}
	return out
}

// assertRun checks every model call used wantKey, and every record says want.
func assertRun(t *testing.T, used []string, wantKey string, records []billed, want billed) {
	t.Helper()
	if len(used) == 0 || len(records) != len(used) {
		t.Fatalf("%d model calls and %d usage records, want the same number and at least one", len(used), len(records))
	}
	for i := range used {
		if used[i] != wantKey {
			t.Errorf("call %d used key %q, want %q", i, used[i], wantKey)
		}
		if records[i] != want {
			t.Errorf("record %d = %+v, want %+v", i, records[i], want)
		}
	}
}

// payerCases is every combination of the setting and the keys that exist.
var payerCases = []struct {
	name, setting            string
	own, collective, platKey string
	wantKey                  string // "" = the run must not start
	wantRecord               billed
}{
	{"setting off uses the runner's own key and bills them", payerMember,
		runnersKey, collectivesKey, platformsKey, runnersKey, billed{vCaller, vCaller, payerMember, keySourcePartner}},
	{"setting off without an own key falls to the collective's, and bills the runner", payerMember,
		"", collectivesKey, platformsKey, collectivesKey, billed{vCaller, vCaller, payerMember, keySourceCollective}},
	{"setting off falls to the platform's", payerMember,
		"", "", platformsKey, platformsKey, billed{vCaller, vCaller, payerMember, keySourcePlatform}},
	{"setting on uses the collective's key, never the runner's", payerCollective,
		runnersKey, collectivesKey, platformsKey, collectivesKey, billed{vCaller, "", payerCollective, keySourceCollective}},
	{"setting on falls to the platform's key, never the runner's", payerCollective,
		runnersKey, "", platformsKey, platformsKey, billed{vCaller, "", payerCollective, keySourcePlatform}},
	{"setting on with only the runner's key does not start", payerCollective,
		runnersKey, "", "", "", billed{}},
	{"setting off with no key at all does not start", payerMember,
		"", "", "", "", billed{}},
}

func payerKeys(own, collective string) scopedKeys {
	k := scopedKeys{collective: collective}
	if own != "" {
		k.own = map[string]string{vCaller: own}
	}
	return k
}

func assertRefused(t *testing.T, rec *httptest.ResponseRecorder, setting string) {
	t.Helper()
	if rec.Code != http.StatusConflict {
		t.Fatalf("HTTP %d, want 409: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "no working anthropic API key") {
		t.Errorf("the answer must say why: %s", body)
	}
	if got := strings.Contains(body, "Your own key is not used"); got != (setting == payerCollective) {
		t.Errorf("answer names the runner's key = %v under %q: %s", got, setting, body)
	}
}

func TestEvalPayer_Bronze(t *testing.T) {
	for _, c := range payerCases {
		t.Run(c.name, func(t *testing.T) {
			llm, used := keyedModel(t, c.platKey)
			evals := &fakeSkillEvalStore{id: "e1"}
			s := bronzeServer(ownerTestSkill(), evals, llm, fakeCap{allowed: true})
			s.llmDispatch = payerKeys(c.own, c.collective)
			s.evalSettings = &fakeEvalSettings{payer: c.setting}
			rec := httptest.NewRecorder()
			s.handleSkillBronze(rec, withCode(s, bronzeReq(vUUID), "tier=bronze"))

			if c.wantKey == "" {
				assertRefused(t, rec, c.setting)
				if len(*used) != 0 || len(billedRecords(t, s.outbox)) != 0 || evals.row.SkillID != "" {
					t.Errorf("a refused run made calls %v or stored a run %+v", *used, evals.row)
				}
				return
			}
			assertBronzeStatus(t, rec, http.StatusOK, "passed")
			assertRun(t, *used, c.wantKey, billedRecords(t, s.outbox), c.wantRecord)
			if evals.row.Payer != c.setting {
				t.Errorf("stored payer = %q, want %q", evals.row.Payer, c.setting)
			}
		})
	}
}

// silverPayerServer is a Silver run's server with a real model round trip.
func silverPayerServer(llm *LLMClient, keys scopedKeys, settings *fakeEvalSettings) (*server, *fakeSilverStore, *fakeEvalJobs) {
	st := &fakeSilverStore{evals: json.RawMessage(failSuite), evalsOK: true, insertID: "run-1"}
	jobs := &fakeEvalJobs{}
	s := silverServer(st, jobs)
	s.llm, s.llmDispatch, s.evalSettings = llm, keys, settings
	s.evalLoader = ownerTestSkill()
	s.gold = &fakeGoldStore{}
	s.routingCandidates = &fakeRoutingCandidateStore{sweepTotal: 1, stateFound: true}
	return s, st, jobs
}

func submitSilver(s *server) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.handleSilverRun(rec, withCode(s, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs?bypass=1", "", vUUID), "tier=silver"))
	return rec
}

// runQueued runs the submitted job as the worker would get it from the queue.
func runQueued(t *testing.T, s *server, jobs *fakeEvalJobs) {
	t.Helper()
	if len(jobs.enqueued) != 1 {
		t.Fatalf("enqueued %d jobs, want 1", len(jobs.enqueued))
	}
	raw, err := json.Marshal(jobs.enqueued[0])
	if err != nil {
		t.Fatalf("encode job: %v", err)
	}
	var args SilverEvalArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	if err := s.runSilver(context.Background(), args); err != nil {
		t.Fatalf("runSilver: %v", err)
	}
}

// Every call of a Silver run, the trigger calls included, follows the payer.
func TestEvalPayer_Silver(t *testing.T) {
	for _, c := range payerCases {
		t.Run(c.name, func(t *testing.T) {
			llm, used := keyedModel(t, c.platKey)
			s, st, jobs := silverPayerServer(llm, payerKeys(c.own, c.collective), &fakeEvalSettings{payer: c.setting})
			rec := submitSilver(s)

			if c.wantKey == "" {
				assertRefused(t, rec, c.setting)
				if len(jobs.enqueued) != 0 || st.insertRow.SkillID != "" {
					t.Errorf("a refused run was stored or queued: %+v %+v", st.insertRow, jobs.enqueued)
				}
				return
			}
			if rec.Code != http.StatusAccepted {
				t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
			}
			if st.insertRow.Payer != c.setting {
				t.Errorf("stored payer = %q, want %q", st.insertRow.Payer, c.setting)
			}
			runQueued(t, s, jobs)
			assertRun(t, *used, c.wantKey, billedRecords(t, s.outbox), c.wantRecord)
		})
	}
}

// The payer is the one in force when the run started: a change while the run is
// queued does not reach it.
func TestEvalPayer_LaterChangeLeavesTheRun(t *testing.T) {
	for _, c := range []struct {
		from, to, wantKey string
		want              billed
	}{
		{payerCollective, payerMember, collectivesKey, billed{vCaller, "", payerCollective, keySourceCollective}},
		{payerMember, payerCollective, runnersKey, billed{vCaller, vCaller, payerMember, keySourcePartner}},
	} {
		t.Run(c.from+" then "+c.to, func(t *testing.T) {
			llm, used := keyedModel(t, platformsKey)
			settings := &fakeEvalSettings{payer: c.from}
			s, _, jobs := silverPayerServer(llm, payerKeys(runnersKey, collectivesKey), settings)
			if rec := submitSilver(s); rec.Code != http.StatusAccepted {
				t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
			}
			settings.payer = c.to
			runQueued(t, s, jobs)
			assertRun(t, *used, c.wantKey, billedRecords(t, s.outbox), c.want)
		})
	}
}

// Scheduled Gold runs and routing sweeps keep their own rules when the
// collective pays: neither carries a payer. A scheduled Gold run names the
// enrolling member it is made as; a sweep names nobody.
func TestEvalPayer_GoldAndRoutingDoNotFollowTheSetting(t *testing.T) {
	for kind, owner := range map[string]string{"gold": vCaller, "routing": ""} {
		t.Run(kind, func(t *testing.T) {
			llm, used := keyedModel(t, platformsKey)
			s, _, _ := silverPayerServer(llm, payerKeys(runnersKey, collectivesKey), &fakeEvalSettings{payer: payerCollective})
			if err := s.runSilver(context.Background(), SilverEvalArgs{
				RunID: "run-1", SkillID: vUUID, CollectiveID: "c-uuid", CollectiveSlug: vSlug,
				CallerID: vCaller, AppliedThreshold: 0.4, RunKind: kind,
			}); err != nil {
				t.Fatalf("runSilver: %v", err)
			}
			assertRun(t, *used, runnersKey, billedRecords(t, s.outbox), billed{vCaller, owner, "", keySourcePartner})
		})
	}

	t.Run("the scheduled sweep stores no payer", func(t *testing.T) {
		s, st, jobs := silverPayerServer(nopLLM, scopedKeys{}, &fakeEvalSettings{payer: payerCollective})
		s.gold = &fakeGoldStore{
			due:       []dueTarget{{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: vCaller, SpendCapCents: 500}},
			hashes:    map[string]string{vUUID: "changed"},
			hashFound: map[string]bool{vUUID: true},
		}
		if err := s.runGoldSweep(context.Background()); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if st.insertRow.Payer != "" || len(jobs.enqueued) != 1 || jobs.enqueued[0].Payer != "" {
			t.Errorf("gold run carries a payer: %+v %+v", st.insertRow, jobs.enqueued)
		}
	})
}

// A job queued before the setting existed carries no payer: it is the member's.
func TestEvalPayer_JobFromBeforeTheSetting(t *testing.T) {
	a := SilverEvalArgs{RunID: "run-1", CallerID: vCaller}
	if a.usagePayer() != payerMember || evalKeyHolder(a.Payer, a.CallerID) != vCaller {
		t.Errorf("payer = %q, key holder = %q", a.usagePayer(), evalKeyHolder(a.Payer, a.CallerID))
	}
}

// A run can't start on a guess about who pays.
func TestEvalPayer_UnreadableSettingStartsNothing(t *testing.T) {
	llm, used := keyedModel(t, platformsKey)
	broken := &fakeEvalSettings{getErr: errors.New("db down")}

	s := bronzeServer(ownerTestSkill(), &fakeSkillEvalStore{}, llm, fakeCap{allowed: true})
	s.evalSettings = broken
	rec := httptest.NewRecorder()
	s.handleSkillBronze(rec, withCode(s, bronzeReq(vUUID), "tier=bronze"))
	assertBronzeStatus(t, rec, http.StatusInternalServerError, "error")

	silver, _, jobs := silverPayerServer(llm, scopedKeys{}, broken)
	if rec := submitSilver(silver); rec.Code != http.StatusInternalServerError {
		t.Errorf("silver: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if len(*used) != 0 || len(jobs.enqueued) != 0 {
		t.Errorf("calls %v, jobs %+v", *used, jobs.enqueued)
	}
}

func evalSettingsServer(grants []string, settings *fakeEvalSettings) *server {
	return &server{
		logger: quietLogger(), collectives: happyResolver(),
		perms: grantPerms{grants: grants}, evalSettings: settings,
	}
}

func callEvalSettings(s *server, method, body string) (int, string) {
	rec := httptest.NewRecorder()
	req := ctxReq(method, "/v1/evals/settings", body, vCaller, vSlug, nil)
	if method == http.MethodPut {
		s.handlePutEvalSettings(rec, req)
	} else {
		s.handleGetEvalSettings(rec, req)
	}
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

const mayConfigureBilling = "billing:configure|collective|c-uuid"

// Any member reads the setting; changing it takes billing:configure.
func TestEvalSettings(t *testing.T) {
	t.Run("a member without billing:configure reads it and cannot change it", func(t *testing.T) {
		settings := &fakeEvalSettings{}
		// Other collective-admin permissions are not enough.
		s := evalSettingsServer([]string{mayAdmin, "billing:read|collective|c-uuid"}, settings)
		if code, body := callEvalSettings(s, http.MethodGet, ""); code != http.StatusOK || body != `{"eval_payer":"member"}` {
			t.Errorf("GET = %d %s", code, body)
		}
		code, body := callEvalSettings(s, http.MethodPut, `{"eval_payer":"collective"}`)
		if code != http.StatusForbidden || !strings.Contains(body, "billing:configure") {
			t.Errorf("PUT = %d %s", code, body)
		}
		if settings.setCalls != 0 {
			t.Error("the setting was written")
		}
	})

	t.Run("billing:configure changes it", func(t *testing.T) {
		settings := &fakeEvalSettings{}
		s := evalSettingsServer([]string{mayConfigureBilling}, settings)
		for _, payer := range []string{payerCollective, payerMember} {
			want := `{"eval_payer":"` + payer + `"}`
			if code, body := callEvalSettings(s, http.MethodPut, want); code != http.StatusOK || body != want {
				t.Errorf("PUT = %d %s", code, body)
			}
			if _, body := callEvalSettings(s, http.MethodGet, ""); body != want || settings.setBy != vCaller {
				t.Errorf("GET = %s, set by %q", body, settings.setBy)
			}
		}
	})

	t.Run("only the two payers are accepted", func(t *testing.T) {
		settings := &fakeEvalSettings{}
		s := evalSettingsServer([]string{mayConfigureBilling}, settings)
		for _, body := range []string{`{"eval_payer":"platform"}`, `{}`, `not json`} {
			if code, _ := callEvalSettings(s, http.MethodPut, body); code != http.StatusBadRequest {
				t.Errorf("PUT %s = %d, want 400", body, code)
			}
		}
		if settings.setCalls != 0 {
			t.Error("the setting was written")
		}
	})

	t.Run("failures are 500", func(t *testing.T) {
		s := evalSettingsServer(nil, &fakeEvalSettings{getErr: errors.New("db down")})
		if code, _ := callEvalSettings(s, http.MethodGet, ""); code != http.StatusInternalServerError {
			t.Errorf("GET = %d", code)
		}
		s = evalSettingsServer([]string{mayConfigureBilling}, &fakeEvalSettings{setErr: errors.New("db down")})
		if code, _ := callEvalSettings(s, http.MethodPut, `{"eval_payer":"member"}`); code != http.StatusInternalServerError {
			t.Errorf("PUT = %d", code)
		}
		s.perms = grantPerms{grants: []string{mayConfigureBilling}, err: errors.New("registry down")}
		if code, _ := callEvalSettings(s, http.MethodPut, `{"eval_payer":"member"}`); code != http.StatusInternalServerError {
			t.Errorf("PUT with a failing check = %d", code)
		}
	})
}

// The drafting calls and the external judge are not runs: they carry no payer,
// so the setting does not cover them, and the member who asks is billed.
func TestEvalPayer_DraftingCallsDoNotChange(t *testing.T) {
	llm, used := keyedModel(t, platformsKey)
	s, _, _ := silverPayerServer(llm, payerKeys(runnersKey, collectivesKey), &fakeEvalSettings{payer: payerCollective})
	rec := httptest.NewRecorder()
	s.handleSuggestEvals(rec, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/suggest", "", vUUID))
	assertRun(t, *used, runnersKey, billedRecords(t, s.outbox), billed{vCaller, vCaller, "", keySourcePartner})
	if slices.Contains(*used, collectivesKey) {
		t.Error("a drafting call used the collective's key")
	}
}

// A Gold check a member starts by hand is billed as a run they start: the
// starter's key and record, not the enrolling member's. The threshold and the
// regression alert stay with the enrolling member.
func TestEvalPayer_GoldRunNow(t *testing.T) {
	const enroller = "33333333-3333-3333-3333-333333333333"
	const enrollersKey = "sk-enroller"
	runNow := func(t *testing.T, setting, platKey string, keys scopedKeys) (*server, *fakeSilverStore, *fakeEvalJobs, *fakeGoldStore, *[]string, *httptest.ResponseRecorder) {
		t.Helper()
		llm, used := keyedModel(t, platKey)
		s, st, jobs := silverPayerServer(llm, keys, &fakeEvalSettings{payer: setting})
		gold := &fakeGoldStore{
			getTarget: dueTarget{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: enroller,
				Vendor: "anthropic", Model: failTestModel, SpendCapCents: 500},
			getTargetOK: true,
			hashes:      map[string]string{vUUID: "h"},
			hashFound:   map[string]bool{vUUID: true},
			// The earlier run passed, so this failing suite is a regression.
			prevFound: true, prevRate: 1, prevStatus: "passed",
		}
		s.gold = gold
		req := goldReq(http.MethodPost, "/v1/skills/"+vUUID+"/gold/targets/t1/run", "", vUUID)
		req.SetPathValue("target_id", "t1")
		rec := httptest.NewRecorder()
		s.handleGoldRunTargetNow(rec, withCode(s, req, "tier=gold&target_id="+goldTargetID))
		return s, st, jobs, gold, used, rec
	}
	both := scopedKeys{own: map[string]string{vCaller: runnersKey, enroller: enrollersKey}, collective: collectivesKey}

	for _, c := range []struct {
		name, setting, wantKey string
		want                   billed
	}{
		{"collective pays", payerCollective, collectivesKey, billed{vCaller, "", payerCollective, keySourceCollective}},
		{"setting off bills the starter", payerMember, runnersKey, billed{vCaller, vCaller, payerMember, keySourcePartner}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, st, jobs, gold, used, rec := runNow(t, c.setting, platformsKey, both)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
			}
			if st.insertRow.RunBy != vCaller || st.insertRow.Payer != c.setting {
				t.Errorf("stored run_by %q payer %q, want the starter and %q", st.insertRow.RunBy, st.insertRow.Payer, c.setting)
			}
			if st.partAsked != enroller {
				t.Errorf("threshold read for %q, want the enrolling member", st.partAsked)
			}
			runQueued(t, s, jobs)
			assertRun(t, *used, c.wantKey, billedRecords(t, s.outbox), c.want)
			if len(gold.notifiedTo) != 1 || gold.notifiedTo[0] != enroller {
				t.Errorf("alert went to %v, want the enrolling member", gold.notifiedTo)
			}
		})
	}

	// The enrolling member's key never stands in for the starter's.
	for _, c := range []struct {
		name, setting string
		keys          scopedKeys
	}{
		{"setting off with only the enroller's key does not start", payerMember,
			scopedKeys{own: map[string]string{enroller: enrollersKey}}},
		{"collective pays with only members' keys does not start", payerCollective,
			scopedKeys{own: map[string]string{vCaller: runnersKey, enroller: enrollersKey}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, st, jobs, _, used, rec := runNow(t, c.setting, "", c.keys)
			assertRefused(t, rec, c.setting)
			if len(*used) != 0 || len(jobs.enqueued) != 0 || st.insertRow.SkillID != "" {
				t.Errorf("a refused run was stored or queued: %+v %+v", st.insertRow, jobs.enqueued)
			}
		})
	}
}

// A Gold job queued before it named the enrolling member was run as them.
func TestEvalPayer_GoldJobFromBeforeTheStarter(t *testing.T) {
	a := SilverEvalArgs{RunID: "run-1", RunKind: "gold", CallerID: vCaller}
	if a.alertPartner() != vCaller || a.usagePayer() != "" {
		t.Errorf("alert to %q, payer %q", a.alertPartner(), a.usagePayer())
	}
}
