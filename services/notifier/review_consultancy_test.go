package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDeriveNotifications_ReviewCases covers the review engagement-level paths.
func TestDeriveNotifications_ReviewCases(t *testing.T) {
	const (
		owner = "00000000-0000-0000-0000-000000000001"
		sam   = "00000000-0000-0000-0000-000000000003"
	)

	cases := []struct {
		name     string
		status   string
		caller   string
		ownerP   string
		reqJSON  string
		respJSON string
		rc       *reviewContext
		want     []derivedNotification
	}{
		{
			name:   "review opened → notify owner",
			status: "opened",
			caller: sam, ownerP: owner,
			rc: &reviewContext{threadID: "t-1", topic: "help", otherParty: sam},
			want: []derivedNotification{
				{RecipientPartner: owner, Type: "review_opened", SubjectID: "t-1", Preview: "help"},
			},
		},
		{
			name:   "review turn → notify other party",
			status: "turn",
			caller: sam, ownerP: owner,
			reqJSON: `{"text":"my reply"}`,
			rc:      &reviewContext{threadID: "t-1", otherParty: sam},
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "review_turn", SubjectID: "t-1", Preview: "my reply"},
			},
		},
		{
			name:   "review turn → long text truncated to 200 chars",
			status: "turn",
			caller: sam, ownerP: owner,
			reqJSON: func() string {
				b, _ := json.Marshal(map[string]string{"text": strings.Repeat("a", 300)})
				return string(b)
			}(),
			rc: &reviewContext{threadID: "t-1", otherParty: sam},
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "review_turn", SubjectID: "t-1", Preview: strings.Repeat("a", 200)},
			},
		},
		{
			name:   "review resolved → notify other party",
			status: "resolved",
			caller: sam, ownerP: owner,
			rc: &reviewContext{threadID: "t-1", otherParty: sam},
			want: []derivedNotification{
				{RecipientPartner: sam, Type: "review_resolved", SubjectID: "t-1", Preview: "thread resolved"},
			},
		},
		{
			name:   "review missing threadID → nil",
			status: "opened",
			caller: sam, ownerP: owner,
			rc:   &reviewContext{threadID: ""},
			want: nil,
		},
		{
			name:   "review nil rc → nil",
			status: "opened",
			caller: sam, ownerP: owner,
			rc:   nil,
			want: nil,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := deriveNotifications("review", c.status, c.caller, c.ownerP, "", "",
				json.RawMessage(c.reqJSON), json.RawMessage(c.respJSON), c.rc)
			if len(got) != len(c.want) {
				t.Fatalf("got %d notifications, want %d\ngot: %+v\nwant: %+v", len(got), len(c.want), got, c.want)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("[%d] got  %+v\n     want %+v", i, got[i], c.want[i])
				}
			}
		})
	}
}

// TestDeriveNotifications_ConsultancyCases covers the consultancy engagement-level paths.
func TestDeriveNotifications_ConsultancyCases(t *testing.T) {
	const (
		provider = "00000000-0000-0000-0000-000000000001"
		client   = "00000000-0000-0000-0000-000000000002"
		other    = "00000000-0000-0000-0000-000000000003"
	)

	cases := []struct {
		name     string
		status   string
		caller   string
		ownerP   string
		reqJSON  string
		respJSON string
		want     []derivedNotification
	}{
		{
			name:   "consultancy proposed → notify client",
			status: "proposed",
			caller: provider, ownerP: provider,
			respJSON: `{"engagement_id":"e-1","client_partner":"` + client + `","topic":"my project"}`,
			want: []derivedNotification{
				{RecipientPartner: client, Type: "consultancy_proposed", SubjectID: "e-1", Preview: "my project"},
			},
		},
		{
			name:   "consultancy accepted → notify owner (provider)",
			status: "accepted",
			caller: client, ownerP: provider,
			respJSON: `{"engagement_id":"e-1"}`,
			want: []derivedNotification{
				{RecipientPartner: provider, Type: "consultancy_accepted", SubjectID: "e-1", Preview: "your consultancy proposal was accepted"},
			},
		},
		{
			name:   "consultancy declined → notify owner",
			status: "declined",
			caller: client, ownerP: provider,
			respJSON: `{"engagement_id":"e-1"}`,
			want: []derivedNotification{
				{RecipientPartner: provider, Type: "consultancy_declined", SubjectID: "e-1", Preview: "your consultancy proposal was declined"},
			},
		},
		{
			name:   "consultancy turn → notify other_party",
			status: "turn",
			caller: provider, ownerP: provider,
			reqJSON:  `{"text":"here is my update"}`,
			respJSON: `{"engagement_id":"e-1","other_party":"` + other + `"}`,
			want: []derivedNotification{
				{RecipientPartner: other, Type: "consultancy_turn", SubjectID: "e-1", Preview: "here is my update"},
			},
		},
		{
			name:   "consultancy turn → long text truncated to 200 chars",
			status: "turn",
			caller: provider, ownerP: provider,
			reqJSON: func() string {
				b, _ := json.Marshal(map[string]string{"text": strings.Repeat("b", 300)})
				return string(b)
			}(),
			respJSON: `{"engagement_id":"e-1","other_party":"` + other + `"}`,
			want: []derivedNotification{
				{RecipientPartner: other, Type: "consultancy_turn", SubjectID: "e-1", Preview: strings.Repeat("b", 200)},
			},
		},
		{
			name:   "consultancy resolved → notify other_party",
			status: "resolved",
			caller: provider, ownerP: provider,
			respJSON: `{"engagement_id":"e-1","other_party":"` + other + `"}`,
			want: []derivedNotification{
				{RecipientPartner: other, Type: "consultancy_resolved", SubjectID: "e-1", Preview: "the consultancy engagement was resolved"},
			},
		},
		{
			name:   "consultancy missing engagement_id → nil",
			status: "proposed",
			caller: provider, ownerP: provider,
			respJSON: `{"client_partner":"` + client + `","topic":"no id"}`,
			want:     nil,
		},
		{
			name:   "consultancy proposed missing client → nil",
			status: "proposed",
			caller: provider, ownerP: provider,
			respJSON: `{"engagement_id":"e-1","topic":"no client"}`,
			want:     nil,
		},
		{
			name:   "consultancy turn missing other_party → nil",
			status: "turn",
			caller: provider, ownerP: provider,
			reqJSON:  `{"text":"hello"}`,
			respJSON: `{"engagement_id":"e-1"}`,
			want:     nil,
		},
		{
			name:   "consultancy resolved missing other_party → nil",
			status: "resolved",
			caller: provider, ownerP: provider,
			respJSON: `{"engagement_id":"e-1"}`,
			want:     nil,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := deriveNotifications("consultancy", c.status, c.caller, c.ownerP, "", "",
				json.RawMessage(c.reqJSON), json.RawMessage(c.respJSON), nil)
			if len(got) != len(c.want) {
				t.Fatalf("got %d notifications, want %d\ngot: %+v\nwant: %+v", len(got), len(c.want), got, c.want)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("[%d] got  %+v\n     want %+v", i, got[i], c.want[i])
				}
			}
		})
	}
}
