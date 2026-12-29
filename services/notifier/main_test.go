package main

import (
	"encoding/json"
	"testing"
	"time"
)

// deriveNotifications is the pure projection from one interaction row to zero
// or more notifications. Table-driven coverage of every status/engagement
// combination the projection cares about.
func TestDeriveNotifications(t *testing.T) {
	const (
		kai = "00000000-0000-0000-0000-000000000001"
		sam = "00000000-0000-0000-0000-000000000003"
	)

	const askID = "ask-outbox-1"

	cases := []struct {
		name     string
		level    string
		status   string
		caller   string
		owner    string
		outboxID string
		agent    string
		reqJSON  string
		respJSON string
		want     []derivedNotification
	}{
		{
			name:  "question submission → notify owner",
			level: "question", status: "ok",
			caller: sam, owner: kai,
			reqJSON:  `{"question":"got time?"}`,
			respJSON: `{"question_id":"q-1","message":"…"}`,
			want: []derivedNotification{
				{RecipientPartner: kai, Type: "question_received", SubjectID: "q-1", Preview: "got time?"},
			},
		},
		{
			name:  "question answer → notify asker",
			level: "question", status: "answered",
			caller: kai, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"question_id":"q-1","answered_for":"` + sam + `"}`,
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "question_answered", SubjectID: "q-1", Preview: "your question was answered"},
			},
		},
		// ADR-0074 C2 — an agent answering a front-door ask notifies its OWNER,
		// keyed on the interaction's outbox id (the thread id), titled by the
		// ask. The owner / caller / outbox-id / ask text all arrive as projected
		// interactions columns, so nothing has to ride in the response_payload.
		{
			name:  "assistant ask answered → notify owner",
			level: "assistant", status: "ok",
			caller: sam, owner: kai, outboxID: askID, agent: "tell-me-a-joke",
			reqJSON: `{"question":"Tell me a programming joke"}`,
			want: []derivedNotification{
				{RecipientPartner: kai, Type: "ask_answered", SubjectID: askID, Preview: "Tell me a programming joke"},
			},
		},
		// ADR-0078 — a STAMPED turn dedupes on the conversation_id (not the ask
		// outbox id) and gets the distinct type so the deep link routes to
		// /collab/conversation/{id}. One living notification per conversation;
		// a later turn re-marks the same subject unseen (the DO-UPDATE path).
		{
			name:  "stamped conversation turn → notify owner, keyed on conversation_id",
			level: "assistant", status: "ok",
			caller: sam, owner: kai, outboxID: askID, agent: "tell-me-a-joke",
			reqJSON: `{"question":"What about Go?","conversation_id":"11111111-1111-1111-1111-111111111111"}`,
			want: []derivedNotification{
				{RecipientPartner: kai, Type: "ask_conversation_answered", SubjectID: "11111111-1111-1111-1111-111111111111", Preview: "What about Go?"},
			},
		},
		{
			name:  "front-door concierge chat → nothing (platform mask, not a published agent)",
			level: "assistant", status: "ok",
			caller: sam, owner: kai, outboxID: askID, agent: "concierge",
			reqJSON: `{"query":"who can help with billing?"}`,
			want:    nil,
		},
		{
			name:  "onboarding-guide chat → nothing (platform mask)",
			level: "assistant", status: "ok",
			caller: sam, owner: kai, outboxID: askID, agent: "onboarding-guide",
			reqJSON: `{"query":"what's my next step?"}`,
			want:    nil,
		},
		{
			name:  "owner asking their own agent → nothing (not 'while you were away')",
			level: "assistant", status: "ok",
			caller: kai, owner: kai, outboxID: askID,
			reqJSON: `{"question":"self test"}`,
			want:    nil,
		},
		{
			name:  "failed assistant ask (status != ok) → nothing",
			level: "assistant", status: "error",
			caller: sam, owner: kai, outboxID: askID,
			reqJSON: `{"question":"boom"}`,
			want:    nil,
		},
		{
			name:  "assistant ask missing outbox id → nothing (no thread to link)",
			level: "assistant", status: "ok",
			caller: sam, owner: kai, outboxID: "",
			reqJSON: `{"question":"hi"}`,
			want:    nil,
		},
		{
			name:  "assistant ask with no recognisable ask text → notify owner, empty preview",
			level: "assistant", status: "ok",
			caller: sam, owner: kai, outboxID: askID, agent: "tell-me-a-joke",
			reqJSON: `{}`,
			want: []derivedNotification{
				{RecipientPartner: kai, Type: "ask_answered", SubjectID: askID, Preview: ""},
			},
		},
		{
			name:  "assistant ask titled from the composed relay prompt (strip envelope)",
			level: "assistant", status: "ok",
			caller: sam, owner: kai, outboxID: askID, agent: "priyas-agent",
			reqJSON: `{"query":"<context…> The Partner now asks: How do I deploy?"}`,
			want: []derivedNotification{
				{RecipientPartner: kai, Type: "ask_answered", SubjectID: askID, Preview: "How do I deploy?"},
			},
		},
		{
			name:  "denied question (gateway 403) → nothing emitted",
			level: "question", status: "denied:open deny",
			caller: sam, owner: kai,
			want: nil,
		},
		{
			name:  "question submission missing question_id → nothing",
			level: "question", status: "ok",
			caller: sam, owner: kai,
			reqJSON:  `{"question":"hello"}`,
			respJSON: `{"message":"no id here"}`,
			want:     nil,
		},
		{
			name:  "answer missing answered_for → nothing",
			level: "question", status: "answered",
			caller: kai, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"question_id":"q-1"}`,
			want:     nil,
		},
		{
			name:  "answer missing question_id → nothing",
			level: "question", status: "answered",
			caller: kai, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"answered_for":"` + sam + `"}`,
			want:     nil,
		},
		{
			name:  "missing preview is OK (preview is best-effort)",
			level: "question", status: "ok",
			caller: sam, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"question_id":"q-1"}`,
			want: []derivedNotification{
				{RecipientPartner: kai, Type: "question_received", SubjectID: "q-1", Preview: ""},
			},
		},
		// FR31 approval gate (ADR-0054) — routed status-first off pending_id.
		{
			name:  "gate pending_approval → notify owner",
			level: "assistant", status: "pending_approval",
			caller: sam, owner: kai,
			reqJSON:  `{"message":"hi"}`,
			respJSON: `{"pending_id":"p-1","message":"…"}`,
			want: []derivedNotification{
				{RecipientPartner: kai, Type: "interaction_pending_approval", SubjectID: "p-1", Preview: "an interaction is pending your approval"},
			},
		},
		{
			name:  "gate stopped → notify caller",
			level: "assistant", status: "stopped",
			caller: sam, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"pending_id":"p-1"}`,
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "interaction_stopped", SubjectID: "p-1", Preview: "your interaction was stopped by the agent owner"},
			},
		},
		{
			name:  "gate stopped by a deactivation → notify caller why",
			level: "assistant", status: "stopped",
			caller: sam, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"pending_id":"p-1","reason":"owner_deactivated"}`,
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "interaction_stopped", SubjectID: "p-1", Preview: "your interaction was stopped because the agent owner was deactivated"},
			},
		},
		{
			name:  "gate approved (ok) → notify caller",
			level: "assistant", status: "ok",
			caller: sam, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"joke":"ha","pending_id":"p-1"}`,
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "interaction_approved", SubjectID: "p-1", Preview: "your interaction was approved and processed"},
			},
		},
		{
			name:  "gate approved, run cancelled → notify caller",
			level: "assistant", status: "cancelled",
			caller: sam, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"error":"cancelled before the agent answered","pending_id":"p-1"}`,
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "interaction_approved", SubjectID: "p-1", Preview: "your interaction was approved, but the run was cancelled before the agent answered"},
			},
		},
		{
			name:  "gate unknown status → nothing",
			level: "assistant", status: "weird",
			caller: sam, owner: kai,
			reqJSON:  `{}`,
			respJSON: `{"pending_id":"p-1"}`,
			want:     nil,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := deriveNotifications(c.level, c.status, c.caller, c.owner, c.outboxID, c.agent,
				json.RawMessage(c.reqJSON), json.RawMessage(c.respJSON), nil)
			if len(got) != len(c.want) {
				t.Fatalf("got %d notifications, want %d\ngot: %+v", len(got), len(c.want), got)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("[%d] got %+v\n     want %+v", i, got[i], c.want[i])
				}
			}
		})
	}
}

// parsePollInterval resolves NOTIFIER_POLL_INTERVAL with a default + a floor so
// CI can tighten the projection cadence without risking a busy-spin.
func TestParsePollInterval(t *testing.T) {
	def := 500 * time.Millisecond
	cases := []struct {
		name string
		raw  string
		want time.Duration
	}{
		{"empty falls back to default", "", def},
		{"valid value honoured", "200ms", 200 * time.Millisecond},
		{"whole seconds honoured", "1s", time.Second},
		{"unparseable falls back to default", "not-a-duration", def},
		{"zero falls back to default", "0s", def},
		{"negative falls back to default", "-1s", def},
		{"below floor clamps up to the floor", "1ms", minPollInterval},
		{"exactly the floor is honoured", "50ms", minPollInterval},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parsePollInterval(c.raw, def); got != c.want {
				t.Errorf("parsePollInterval(%q, %v) = %v, want %v", c.raw, def, got, c.want)
			}
		})
	}
}

func TestExtractField(t *testing.T) {
	cases := map[string]string{
		`{"a":"hello"}`:     "hello",
		`{"a":42}`:          "", // not a string
		`{}`:                "",
		``:                  "",
		`not json`:          "",
		`{"a":"x","b":"y"}`: "x",
	}
	for in, want := range cases {
		if got := extractField(json.RawMessage(in), "a"); got != want {
			t.Errorf("extractField(%q, a) = %q, want %q", in, got, want)
		}
	}
}
