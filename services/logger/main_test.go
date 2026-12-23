package main

import (
	"strings"
	"testing"
)

// Realistic shape of what the gateway emits, used as a baseline. Individual
// fields are stripped/swapped in each sub-case to exercise the validation.
const wellFormedPayload = `{
  "outbox_id": "11111111-1111-1111-1111-111111111111",
  "collective_id": "0c000000-0000-0000-0000-000000000000",
  "caller_partner": "00000000-0000-0000-0000-000000000003",
  "agent_id": "10000000-0000-0000-0000-000000000001",
  "agent_name": "tell-me-a-joke",
  "owner_partner": "00000000-0000-0000-0000-000000000001",
  "engagement_level": "assistant",
  "status": "ok",
  "request_payload": {"question": "tell me a joke"},
  "response_payload": {"joke": "why did the chicken…"},
  "occurred_at": "2026-05-19T19:00:00Z"
}`

func TestParseEvent_SkippedTypes(t *testing.T) {
	cases := []string{
		"some.other.event",
		"interaction.draft",
		"",
		"INTERACTION.EXECUTED", // case-sensitive on purpose
	}
	for _, eventType := range cases {
		t.Run(eventType, func(t *testing.T) {
			r := parseEvent(eventType, []byte(wellFormedPayload))
			if !r.Skipped {
				t.Errorf("expected Skipped=true for %q, got %+v", eventType, r)
			}
			if r.Err != nil {
				t.Errorf("expected no error for skipped event, got %v", r.Err)
			}
			if r.Event != nil {
				t.Errorf("expected no event for skipped, got %+v", r.Event)
			}
		})
	}
}

func TestParseEvent_HappyPath(t *testing.T) {
	for _, et := range []string{"interaction.executed", "interaction.denied"} {
		t.Run(et, func(t *testing.T) {
			r := parseEvent(et, []byte(wellFormedPayload))
			if r.Err != nil {
				t.Fatalf("unexpected error: %v", r.Err)
			}
			if r.Skipped {
				t.Fatalf("should not skip executed events")
			}
			if r.Event == nil {
				t.Fatalf("expected event to be populated")
			}
			if r.Event.AgentName != "tell-me-a-joke" {
				t.Errorf("AgentName = %q", r.Event.AgentName)
			}
			if r.Event.EngagementLevel != "assistant" {
				t.Errorf("EngagementLevel = %q", r.Event.EngagementLevel)
			}
		})
	}
}

func TestParseEvent_RejectsMalformedJSON(t *testing.T) {
	cases := [][]byte{
		[]byte(`{`),                   // truncated
		[]byte(`not even json`),       // garbage
		[]byte(``),                    // empty
		[]byte(`{"caller_partner":}`), // syntactically invalid
	}
	for i, payload := range cases {
		r := parseEvent("interaction.executed", payload)
		if r.Err == nil {
			t.Errorf("case %d: expected error for malformed JSON, got nil", i)
		}
		if r.Event != nil {
			t.Errorf("case %d: expected no event, got %+v", i, r.Event)
		}
		if r.Err != nil && !strings.Contains(r.Err.Error(), "payload unmarshal") {
			t.Errorf("case %d: expected unmarshal error, got %v", i, r.Err)
		}
	}
}

func TestParseEvent_RejectsMissingRequiredFields(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{"missing outbox_id", `{"collective_id":"x","caller_partner":"c","agent_id":"a"}`},
		{"missing collective_id", `{"outbox_id":"o","caller_partner":"c","agent_id":"a"}`},
		{"missing caller_partner", `{"outbox_id":"o","collective_id":"x","agent_id":"a"}`},
		{"missing agent_id", `{"outbox_id":"o","collective_id":"x","caller_partner":"c"}`},
		{"empty payload", `{}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := parseEvent("interaction.executed", []byte(c.payload))
			if r.Err == nil {
				t.Errorf("expected error, got nil")
			}
			if r.Event != nil {
				t.Errorf("expected no event, got %+v", r.Event)
			}
			if r.Err != nil && !strings.Contains(r.Err.Error(), "missing required event fields") {
				t.Errorf("expected 'missing required event fields', got %v", r.Err)
			}
		})
	}
}

func TestParseEvent_DiscussionMessage(t *testing.T) {
	const wellFormed = `{
	  "outbox_id": "e1111111-1111-1111-1111-111111111111",
	  "collective_id": "0c000000-0000-0000-0000-000000000000",
	  "discussion_id": "d2222222-2222-2222-2222-222222222222",
	  "message_id": "m3333333-3333-3333-3333-333333333333",
	  "preview": "take a look at this",
	  "recipients": [{"partner_id":"00000000-0000-0000-0000-000000000002","type":"message"}],
	  "occurred_at": "2026-05-26T10:00:00Z"
	}`

	t.Run("happy path populates DiscussionMessage only", func(t *testing.T) {
		r := parseEvent("discussion.message", []byte(wellFormed))
		if r.Err != nil || r.Skipped {
			t.Fatalf("unexpected: err=%v skipped=%v", r.Err, r.Skipped)
		}
		if r.Event != nil || r.Demand != nil {
			t.Errorf("Event/Demand should be nil for discussion events")
		}
		if r.DiscussionMessage == nil {
			t.Fatal("expected DiscussionMessage to be populated")
		}
		if r.DiscussionMessage.DiscussionID != "d2222222-2222-2222-2222-222222222222" {
			t.Errorf("discussion fields wrong: %+v", r.DiscussionMessage)
		}
	})

	t.Run("missing required fields error", func(t *testing.T) {
		for _, p := range []string{
			`{"collective_id":"c","discussion_id":"d","message_id":"m"}`, // no outbox_id
			`{"outbox_id":"o","collective_id":"c","message_id":"m"}`,     // no discussion_id
			`{"outbox_id":"o","collective_id":"c","discussion_id":"d"}`,  // no message_id
		} {
			if r := parseEvent("discussion.message", []byte(p)); r.Err == nil {
				t.Errorf("expected error for %s", p)
			}
		}
	})
}

func TestParseEvent_DemandUnmatched(t *testing.T) {
	const wellFormedDemand = `{
	  "outbox_id": "d1111111-1111-1111-1111-111111111111",
	  "collective_id": "0c000000-0000-0000-0000-000000000000",
	  "caller_partner": "00000000-0000-0000-0000-000000000003",
	  "query_text": "legal advice on a contract dispute",
	  "signal_type": "probe-all-declined",
	  "candidate_count": 3,
	  "occurred_at": "2026-05-24T19:00:00Z"
	}`

	t.Run("happy path populates Demand, not Event", func(t *testing.T) {
		r := parseEvent("demand.unmatched", []byte(wellFormedDemand))
		if r.Err != nil {
			t.Fatalf("unexpected error: %v", r.Err)
		}
		if r.Skipped {
			t.Fatal("demand.unmatched must not be skipped")
		}
		if r.Event != nil {
			t.Errorf("Event should be nil for demand events, got %+v", r.Event)
		}
		if r.Demand == nil {
			t.Fatal("expected Demand to be populated")
		}
		if r.Demand.SignalType != "probe-all-declined" || r.Demand.CandidateCount != 3 {
			t.Errorf("demand fields wrong: %+v", r.Demand)
		}
	})

	t.Run("missing required demand fields error", func(t *testing.T) {
		cases := []struct {
			name    string
			payload string
		}{
			{"missing outbox_id", `{"collective_id":"c","caller_partner":"p","query_text":"q","signal_type":"discover-empty"}`},
			{"missing query_text", `{"outbox_id":"o","collective_id":"c","caller_partner":"p","signal_type":"discover-empty"}`},
			{"missing signal_type", `{"outbox_id":"o","collective_id":"c","caller_partner":"p","query_text":"q"}`},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r := parseEvent("demand.unmatched", []byte(c.payload))
				if r.Err == nil {
					t.Errorf("expected error, got nil")
				}
				if r.Demand != nil {
					t.Errorf("expected no demand event, got %+v", r.Demand)
				}
			})
		}
	})
}

func TestParseEvent_LLMUsage(t *testing.T) {
	const wellFormed = `{
	  "outbox_id": "u1111111-1111-1111-1111-111111111111",
	  "collective_id": "0c000000-0000-0000-0000-000000000000",
	  "source": "gateway",
	  "vendor": "anthropic",
	  "model": "claude-haiku-4-5",
	  "key_source": "platform",
	  "input_tokens": 120,
	  "cache_write_tokens": 0,
	  "cache_read_tokens": 0,
	  "output_tokens": 45,
	  "interaction_id": "i1111111-1111-1111-1111-111111111111",
	  "caller_partner": "00000000-0000-0000-0000-000000000003",
	  "agent_id": "10000000-0000-0000-0000-000000000001",
	  "owner_partner": "00000000-0000-0000-0000-000000000001",
	  "occurred_at": "2026-06-20T10:00:00Z"
	}`

	t.Run("happy path populates LLMUsage only", func(t *testing.T) {
		r := parseEvent("llm.usage", []byte(wellFormed))
		if r.Err != nil || r.Skipped {
			t.Fatalf("unexpected: err=%v skipped=%v", r.Err, r.Skipped)
		}
		if r.Event != nil || r.Demand != nil || r.DiscussionMessage != nil {
			t.Errorf("only LLMUsage should be populated for llm.usage events")
		}
		if r.LLMUsage == nil {
			t.Fatal("expected LLMUsage to be populated")
		}
		if r.LLMUsage.Vendor != "anthropic" || r.LLMUsage.Model != "claude-haiku-4-5" {
			t.Errorf("llm.usage fields wrong: %+v", r.LLMUsage)
		}
		if r.LLMUsage.InputTokens != 120 || r.LLMUsage.OutputTokens != 45 {
			t.Errorf("token fields wrong: %+v", r.LLMUsage)
		}
	})

	t.Run("missing required fields error", func(t *testing.T) {
		cases := []struct {
			name    string
			payload string
		}{
			{"missing outbox_id", `{"collective_id":"c","vendor":"anthropic","model":"m"}`},
			{"missing collective_id", `{"outbox_id":"o","vendor":"anthropic","model":"m"}`},
			{"missing vendor", `{"outbox_id":"o","collective_id":"c","model":"m"}`},
			{"missing model", `{"outbox_id":"o","collective_id":"c","vendor":"anthropic"}`},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r := parseEvent("llm.usage", []byte(c.payload))
				if r.Err == nil {
					t.Errorf("expected error, got nil")
				}
				if r.LLMUsage != nil {
					t.Errorf("expected no LLMUsage, got %+v", r.LLMUsage)
				}
			})
		}
	})

	t.Run("malformed JSON errors", func(t *testing.T) {
		r := parseEvent("llm.usage", []byte(`{not json`))
		if r.Err == nil {
			t.Errorf("expected unmarshal error")
		}
	})
}

func TestParseEvent_AcceptsOptionalFieldsMissing(t *testing.T) {
	// agent_name, owner_partner, status, etc. are optional from a parser POV —
	// the DB column constraints catch nullable issues. parseEvent only enforces
	// the three identity fields.
	minimal := `{
		"outbox_id": "o",
		"collective_id": "x",
		"caller_partner": "c",
		"agent_id": "a"
	}`
	r := parseEvent("interaction.executed", []byte(minimal))
	if r.Err != nil {
		t.Errorf("unexpected error for minimal payload: %v", r.Err)
	}
	if r.Event == nil {
		t.Fatal("expected event to be populated")
	}
	if r.Event.OutboxID != "o" {
		t.Errorf("OutboxID = %q", r.Event.OutboxID)
	}
}

func TestParseEvent_DiscussionMissingFields(t *testing.T) {
	// discussion.message events require outbox_id, collective_id, discussion_id, message_id.
	cases := []struct {
		name    string
		payload string
	}{
		{"missing outbox_id", `{"collective_id":"c","discussion_id":"d","message_id":"m"}`},
		{"missing discussion_id", `{"outbox_id":"o","collective_id":"c","message_id":"m"}`},
		{"missing message_id", `{"outbox_id":"o","collective_id":"c","discussion_id":"d"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := parseEvent("discussion.message", []byte(c.payload))
			if r.Err == nil {
				t.Errorf("expected error for %s, got nil", c.name)
			}
		})
	}
}

func TestGetenv_LoggerService(t *testing.T) {
	const k = "LOGGER_TEST_GETENV_KEY"
	t.Setenv(k, "override")
	if got := getenv(k, "default"); got != "override" {
		t.Errorf("getenv set = %q, want override", got)
	}
	t.Setenv(k, "")
	if got := getenv(k, "default"); got != "default" {
		t.Errorf("getenv empty = %q, want default", got)
	}
}

func TestJsonOrNull(t *testing.T) {
	if got := jsonOrNull(nil); got != nil {
		t.Errorf("jsonOrNull(nil) = %v, want nil", got)
	}
	raw := []byte(`{"x":1}`)
	if got := jsonOrNull(raw); got == nil {
		t.Errorf("jsonOrNull(json) should not be nil")
	}
}
