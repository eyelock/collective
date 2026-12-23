package schedule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const schedAgent = "99999999-9999-9999-9999-999999999999"

// --- settings dial: the "agent" notch is fail-closed on the grant --------------

func TestScheduleSettingsUpdate_AgentRequiresGrant(t *testing.T) {
	fs := &fakeStore{grantedAgentOK: false}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings",
		`{"slot_duration_minutes":30,"confirmation_mode":"agent"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestScheduleSettingsUpdate_AgentAllowedWithGrant(t *testing.T) {
	fs := &fakeStore{grantedAgentID: schedAgent, grantedAgentOK: true}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings",
		`{"slot_duration_minutes":30,"confirmation_mode":"agent"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// The resolved agent_id is stamped server-side, never trusted from the client.
	if fs.upserted == nil || fs.upserted.ConfirmationMode != "agent" || fs.upserted.AgentID != schedAgent {
		t.Errorf("upserted = %+v", fs.upserted)
	}
}

func TestScheduleSettingsUpdate_AgentResolveErrorIs500(t *testing.T) {
	fs := &fakeStore{resolveGrantedAgentErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleUpdateScheduleSettings(rec, ctxReq(http.MethodPut, "/v1/schedule/settings",
		`{"slot_duration_minutes":30,"confirmation_mode":"agent"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- schedule grant designation -------------------------------------------------

func TestSetAgentScheduleGrant_OwnershipEnforcedAtomically(t *testing.T) {
	fs := &fakeStore{grantSetN: 0} // simulates "not mine" / not found
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleSetAgentScheduleGrant(rec, ctxReq(http.MethodPut, "/v1/agents/"+schedAgent+"/schedule-grant",
		`{"granted":true}`, vCaller, vSlug, map[string]string{"id": schedAgent}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestSetAgentScheduleGrant_OK(t *testing.T) {
	fs := &fakeStore{grantSetN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleSetAgentScheduleGrant(rec, ctxReq(http.MethodPut, "/v1/agents/"+schedAgent+"/schedule-grant",
		`{"granted":true}`, vCaller, vSlug, map[string]string{"id": schedAgent}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fs.grantedAgentID != schedAgent || !fs.grantSetTo {
		t.Errorf("grant set = %q/%v, want %q/true", fs.grantedAgentID, fs.grantSetTo, schedAgent)
	}
}

func TestSetAgentScheduleGrant_InvalidAgentID(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleSetAgentScheduleGrant(rec, ctxReq(http.MethodPut, "/v1/agents/not-a-uuid/schedule-grant",
		`{"granted":true}`, vCaller, vSlug, map[string]string{"id": "not-a-uuid"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestSetAgentScheduleGrant_InvalidJSON(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleSetAgentScheduleGrant(rec, ctxReq(http.MethodPut, "/v1/agents/"+schedAgent+"/schedule-grant",
		`not json`, vCaller, vSlug, map[string]string{"id": schedAgent}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestSetAgentScheduleGrant_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{setGrantErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleSetAgentScheduleGrant(rec, ctxReq(http.MethodPut, "/v1/agents/"+schedAgent+"/schedule-grant",
		`{"granted":true}`, vCaller, vSlug, map[string]string{"id": schedAgent}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- reading back the caller's current grant (found missing during the S6 -----
// --- walkthrough: the Designate button gave no feedback) -----------------------

func TestGetAgentScheduleGrant_Granted(t *testing.T) {
	fs := &fakeStore{grantedAgentID: schedAgent, grantedAgentOK: true}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetAgentScheduleGrant(rec, ctxReq(http.MethodGet, "/v1/schedule/agent-grant", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), schedAgent) {
		t.Errorf("expected the granted agent id in the response, got %s", rec.Body.String())
	}
}

func TestGetAgentScheduleGrant_NoneGranted(t *testing.T) {
	fs := &fakeStore{grantedAgentOK: false}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetAgentScheduleGrant(rec, ctxReq(http.MethodGet, "/v1/schedule/agent-grant", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"agent_id":""`) {
		t.Errorf("expected an empty agent_id, got %s", rec.Body.String())
	}
}

func TestGetAgentScheduleGrant_LookupErrorIs500(t *testing.T) {
	fs := &fakeStore{resolveGrantedAgentErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleGetAgentScheduleGrant(rec, ctxReq(http.MethodGet, "/v1/schedule/agent-grant", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- per-relationship policy CRUD (OQ7's settled grain) ------------------------

func TestUpsertAgentPolicy_RejectsUnknownLevel(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleUpsertAgentPolicy(rec, ctxReq(http.MethodPut, "/v1/schedule/agent-policies",
		`{"booker_partner_id":"`+schedBooker+`","level":"confirm_anything"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestUpsertAgentPolicy_OK(t *testing.T) {
	fs := &fakeStore{}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleUpsertAgentPolicy(rec, ctxReq(http.MethodPut, "/v1/schedule/agent-policies",
		`{"booker_partner_id":"`+schedBooker+`","level":"confirm_within_policy"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fs.upsertedPolicy == nil || fs.upsertedPolicy.Level != "confirm_within_policy" {
		t.Errorf("upserted policy = %+v", fs.upsertedPolicy)
	}
}

func TestDeleteAgentPolicy_NoOverrideIs404(t *testing.T) {
	fs := &fakeStore{deletedPolicyN: 0}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleDeleteAgentPolicy(rec, ctxReq(http.MethodDelete, "/v1/schedule/agent-policies/"+schedBooker,
		"", vCaller, vSlug, map[string]string{"booker_partner_id": schedBooker}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestDeleteAgentPolicy_OK(t *testing.T) {
	fs := &fakeStore{deletedPolicyN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleDeleteAgentPolicy(rec, ctxReq(http.MethodDelete, "/v1/schedule/agent-policies/"+schedBooker,
		"", vCaller, vSlug, map[string]string{"booker_partner_id": schedBooker}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestDeleteAgentPolicy_InvalidBookerID(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleDeleteAgentPolicy(rec, ctxReq(http.MethodDelete, "/v1/schedule/agent-policies/not-a-uuid",
		"", vCaller, vSlug, map[string]string{"booker_partner_id": "not-a-uuid"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestDeleteAgentPolicy_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{deletePolicyErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleDeleteAgentPolicy(rec, ctxReq(http.MethodDelete, "/v1/schedule/agent-policies/"+schedBooker,
		"", vCaller, vSlug, map[string]string{"booker_partner_id": schedBooker}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestUpsertAgentPolicy_InvalidJSON(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleUpsertAgentPolicy(rec, ctxReq(http.MethodPut, "/v1/schedule/agent-policies", `not json`, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestUpsertAgentPolicy_InvalidBookerID(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleUpsertAgentPolicy(rec, ctxReq(http.MethodPut, "/v1/schedule/agent-policies",
		`{"booker_partner_id":"not-a-uuid","level":"answer_only"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestUpsertAgentPolicy_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{upsertPolicyErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleUpsertAgentPolicy(rec, ctxReq(http.MethodPut, "/v1/schedule/agent-policies",
		`{"booker_partner_id":"`+schedBooker+`","level":"answer_only"}`, vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestListAgentPolicies_OK(t *testing.T) {
	fs := &fakeStore{agentPolicies: []RelationshipAgentPolicy{{BookerPartnerID: schedBooker, Level: "confirm_within_policy"}}}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleListAgentPolicies(rec, ctxReq(http.MethodGet, "/v1/schedule/agent-policies", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), schedBooker) {
		t.Errorf("body = %s, want the booker id", rec.Body.String())
	}
}

func TestListAgentPolicies_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{listPoliciesErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleListAgentPolicies(rec, ctxReq(http.MethodGet, "/v1/schedule/agent-policies", "", vCaller, vSlug, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- escalation: the always-available "ask for a human" (§2 fail-open) --------

func TestEscalateBooking_OneWayAndNotifiesBookee(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), escalateN: 1}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	// The booker (requester) demands a human — reachable by either party via
	// requireBookingWrite, but this is specifically the requester's invariant.
	d.HandleEscalateBooking(rec, decisionReqAs("escalate", schedBooker))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fs.escalatedID != vUUID {
		t.Errorf("escalated id = %q, want %q", fs.escalatedID, vUUID)
	}
	if fs.recordedEvent == nil || fs.recordedEvent.EventType != "escalated" || fs.recordedEvent.RecipientPartnerID != schedBookee {
		t.Errorf("escalate event = %+v, want type=escalated recipient=bookee", fs.recordedEvent)
	}
}

func TestEscalateBooking_NotAHoldIsConflict(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("confirmed")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleEscalateBooking(rec, decisionReqAs("escalate", schedBooker))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestEscalateBooking_InvalidUUID(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	d.HandleEscalateBooking(rec, ctxReq(http.MethodPost, "/v1/bookings/not-a-uuid/escalate", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestEscalateBooking_AlreadyResolvedIsConflict(t *testing.T) {
	// n=0 from EscalateToHuman means another decision won the race between the
	// visibility check and the update.
	fs := &fakeStore{booking: holdBooking("hold"), escalateN: 0}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleEscalateBooking(rec, decisionReqAs("escalate", schedBooker))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestEscalateBooking_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), escalateErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleEscalateBooking(rec, decisionReqAs("escalate", schedBooker))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// A failed notification is logged, not fatal — the escalation itself already
// committed and the requester's one-way invariant must not be undone by a
// notifier hiccup.
func TestEscalateBooking_NotificationErrorStillOK(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), escalateN: 1, recordEventErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	d.HandleEscalateBooking(rec, decisionReqAs("escalate", schedBooker))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// --- booking Q&A thread ----------------------------------------------------------

func TestCreateBookingMessage_AttributedToCaller(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), createMessageID: "m1"}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/bookings/"+vUUID+"/messages", `{"body":"what should I prep?"}`, schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateBookingMessage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fs.createdMessage == nil || fs.createdMessage.SenderKind != "requester" || fs.createdMessage.SenderPartnerID != schedBooker {
		t.Errorf("created message = %+v", fs.createdMessage)
	}
}

func TestCreateBookingMessage_RejectsEmptyBody(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/bookings/"+vUUID+"/messages", `{"body":"   "}`, schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateBookingMessage(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestCreateBookingMessage_AttributedToBookee(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), createMessageID: "m1"}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/bookings/"+vUUID+"/messages", `{"body":"sure, what's the agenda"}`, schedBookee, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateBookingMessage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fs.createdMessage == nil || fs.createdMessage.SenderKind != "bookee" {
		t.Errorf("created message = %+v, want sender_kind=bookee", fs.createdMessage)
	}
}

func TestCreateBookingMessage_InvalidUUID(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/bookings/not-a-uuid/messages", `{"body":"hi"}`, schedBooker, vSlug, map[string]string{"id": "not-a-uuid"})
	d.HandleCreateBookingMessage(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestCreateBookingMessage_InvalidJSON(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/bookings/"+vUUID+"/messages", `not json`, schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateBookingMessage(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestCreateBookingMessage_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), createMessageErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodPost, "/v1/bookings/"+vUUID+"/messages", `{"body":"hi"}`, schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateBookingMessage(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestListBookingMessages_OK(t *testing.T) {
	fs := &fakeStore{
		booking:  holdBooking("hold"),
		messages: []BookingMessage{{BookingID: vUUID, SenderKind: "requester", SenderPartnerID: schedBooker, Body: "what should I prep?"}},
	}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/messages", "", schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleListBookingMessages(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "what should I prep") {
		t.Errorf("body = %s, want the message", rec.Body.String())
	}
}

func TestListBookingMessages_InvalidUUID(t *testing.T) {
	d, _ := depsFor(&fakeStore{})
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/not-a-uuid/messages", "", schedBooker, vSlug, map[string]string{"id": "not-a-uuid"})
	d.HandleListBookingMessages(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestListBookingMessages_NotVisibleIs404(t *testing.T) {
	// A stranger to the booking gets the anchor-decides silent denial.
	fs := &fakeStore{booking: holdBooking("hold")}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/messages", "", "99999999-0000-0000-0000-000000000000", vSlug, map[string]string{"id": vUUID})
	d.HandleListBookingMessages(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestListBookingMessages_StoreErrorIs500(t *testing.T) {
	fs := &fakeStore{booking: holdBooking("hold"), listMessagesErr: errTest}
	d, _ := depsFor(fs)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/v1/bookings/"+vUUID+"/messages", "", schedBooker, vSlug, map[string]string{"id": vUUID})
	d.HandleListBookingMessages(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// --- the agent-mode sweep: confirm-within-policy, fail-closed default ----------

func agentModeHold() AgentModeHold {
	return AgentModeHold{
		CollectiveID: "coll-1",
		AgentID:      schedAgent,
		Booking: BookingSummary{
			ID: vUUID, BookerPartnerID: schedBooker, BookeePartnerID: schedBookee,
			StartsAt: "2026-07-07T09:00:00Z", EndsAt: "2026-07-07T10:00:00Z",
			Status: "hold", Purpose: "Kick-off chat",
		},
	}
}

// TestAgentSweep_ConfirmsWithinPolicy proves the middle notch's teeth: an
// explicit confirm_within_policy override plus a clear re-check gets the
// agent's confirm, attributed to the agent.
func TestAgentSweep_ConfirmsWithinPolicy(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds:   []AgentModeHold{agentModeHold()},
		agentGrantOK:     true,
		agentPolicyLevel: "confirm_within_policy",
		conflict:         false,
		transitionN:      1,
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "confirmed" {
		t.Fatalf("transitionTo = %q, want confirmed", fs.transitionTo)
	}
	if fs.transitionAgentID != schedAgent {
		t.Errorf("confirmedByAgentID = %q, want %q (audit attribution)", fs.transitionAgentID, schedAgent)
	}
}

// TestAgentSweep_DefaultAnswerOnlyNeverConfirms proves OQ7's fail-closed
// default: a relationship with no explicit override never gets an
// agent-issued confirm, even in agent mode with a clear slot.
func TestAgentSweep_DefaultAnswerOnlyNeverConfirms(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds: []AgentModeHold{agentModeHold()},
		agentGrantOK:   true,
		// agentPolicyLevel left unset — fakeStore defaults to answer_only.
		conflict:    false,
		transitionN: 1,
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" {
		t.Fatalf("transitionTo = %q, want untouched (answer_only never auto-confirms)", fs.transitionTo)
	}
}

// TestAgentSweep_ConflictLeavesHoldAlone proves confirm_within_policy still
// runs the SAME slot re-check as every other confirm path — a collision
// means the agent leaves it for the human, exactly like an unclear auto-confirm.
func TestAgentSweep_ConflictLeavesHoldAlone(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds:   []AgentModeHold{agentModeHold()},
		agentGrantOK:     true,
		agentPolicyLevel: "confirm_within_policy",
		conflict:         true,
		transitionN:      1,
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" {
		t.Fatalf("transitionTo = %q, want untouched on conflict", fs.transitionTo)
	}
}

// TestAgentSweep_RevokedGrantRevertsToHuman proves the fail-closed revert:
// once the designated agent no longer carries the grant, the sweep reverts
// confirmation_mode to human instead of silently mediating anyway.
func TestAgentSweep_RevokedGrantRevertsToHuman(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds: []AgentModeHold{agentModeHold()},
		agentGrantOK:   false, // grant revoked since the hold was listed
		settings:       ScheduleSettings{ConfirmationMode: "agent", SlotDurationMinutes: 60, AgentID: schedAgent},
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.upserted == nil || fs.upserted.ConfirmationMode != "human" {
		t.Fatalf("upserted settings = %+v, want confirmation_mode reverted to human", fs.upserted)
	}
	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want no confirm decision on a revoked grant", fs.transitionTo)
	}
}

// TestAgentSweep_ListHoldsErrorAborts proves a failed list simply skips this
// pass (logged, not fatal) — the next poll tick tries again.
func TestAgentSweep_ListHoldsErrorAborts(t *testing.T) {
	fs := &fakeStore{agentModeHoldsErr: errTest}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a list error", fs.transitionTo)
	}
}

// TestAgentSweep_GrantCheckErrorSkipsHold proves a failed re-check of the
// grant leaves the hold alone this pass rather than guessing either way.
func TestAgentSweep_GrantCheckErrorSkipsHold(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds:     []AgentModeHold{agentModeHold()},
		agentGrantCheckErr: errTest,
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" || fs.upserted != nil {
		t.Errorf("expected no action on a grant-check error: transitionTo=%q upserted=%+v", fs.transitionTo, fs.upserted)
	}
}

// TestAgentSweep_PolicyLevelErrorSkips proves a failed policy read leaves the
// hold for the next pass instead of confirming or reverting on bad information.
func TestAgentSweep_PolicyLevelErrorSkips(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds:      []AgentModeHold{agentModeHold()},
		agentGrantOK:        true,
		agentPolicyLevelErr: errTest,
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a policy-level error", fs.transitionTo)
	}
}

// TestAgentSweep_InvalidTimestampsSkip proves a corrupt booking timestamp
// never crashes the sweep — it's logged and left alone.
func TestAgentSweep_InvalidTimestampsSkip(t *testing.T) {
	hold := agentModeHold()
	hold.Booking.StartsAt = "not-a-time"
	fs := &fakeStore{
		agentModeHolds:   []AgentModeHold{hold},
		agentGrantOK:     true,
		agentPolicyLevel: "confirm_within_policy",
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on invalid timestamps", fs.transitionTo)
	}
}

// TestAgentSweep_ConflictCheckErrorSkips proves a failed conflict re-check
// leaves the decision to the next pass rather than confirming blind.
func TestAgentSweep_ConflictCheckErrorSkips(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds:     []AgentModeHold{agentModeHold()},
		agentGrantOK:       true,
		agentPolicyLevel:   "confirm_within_policy",
		bookingConflictErr: errTest,
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a conflict-check error", fs.transitionTo)
	}
}

// TestAgentSweep_TransitionErrorSkips proves a failed transition write is
// logged, not fatal.
func TestAgentSweep_TransitionErrorSkips(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds:   []AgentModeHold{agentModeHold()},
		agentGrantOK:     true,
		agentPolicyLevel: "confirm_within_policy",
		transitionErr:    errTest,
	}
	d, _ := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if fs.transitionTo != "" {
		t.Errorf("transitionTo = %q, want untouched on a transition error", fs.transitionTo)
	}
}

// TestAgentSweep_TransitionRaceLostIsNoop proves n=0 (lost the race to a
// human decision, or the requester's own escalate+human-confirm, between the
// list and the transition) is treated as a quiet no-op, not an error — the
// inbox item is never resolved on a transition that didn't actually commit.
func TestAgentSweep_TransitionRaceLostIsNoop(t *testing.T) {
	fs := &fakeStore{
		agentModeHolds:   []AgentModeHold{agentModeHold()},
		agentGrantOK:     true,
		agentPolicyLevel: "confirm_within_policy",
		transitionN:      0,
	}
	d, ns := depsFor(fs)
	d.sweepAgentModeHolds(context.Background())
	if len(ns.seenSubjects) != 0 {
		t.Errorf("inbox item resolved = %v, want none on a lost transition race", ns.seenSubjects)
	}
}
