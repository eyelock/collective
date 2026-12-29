package integrations

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

func TestPointsElsewhere(t *testing.T) {
	type creds = map[string]string
	for _, tc := range []struct {
		name, kind   string
		stored, next creds
		want         bool
	}{
		{"github default spelled out", "github", creds{}, creds{"api_base": "https://api.github.com/"}, false},
		{"github new token", "github", creds{"token": "a"}, creds{"token": "b"}, false},
		{"github new address", "github", creds{}, creds{"api_base": "https://ghe.example.invalid"}, true},
		{"jira trailing slash", "jira", creds{"site_url": "https://a.invalid"}, creds{"site_url": "https://a.invalid/"}, false},
		{"jira new site", "jira", creds{"site_url": "https://a.invalid"}, creds{"site_url": "https://b.invalid"}, true},
		{"jira new site, web form", "jira", creds{"api_base": "https://a.invalid"}, creds{"api_base": "https://b.invalid"}, true},
		{"jira same site, web form", "jira", creds{"api_base": "https://a.invalid"}, creds{"api_base": "https://a.invalid/"}, false},
		{"jira old name sent as site_url", "jira", creds{"api_base": "https://a.invalid"}, creds{"site_url": "https://a.invalid/"}, false},
		{"jira old name, new site_url", "jira", creds{"api_base": "https://a.invalid"}, creds{"site_url": "https://b.invalid"}, true},
		{"jira site_url, old name added beside it", "jira", creds{"site_url": "https://a.invalid"}, creds{"site_url": "https://a.invalid", "api_base": "https://b.invalid"}, false},
		{"slack same token", "slack", creds{"bot_token": "a"}, creds{"bot_token": "a"}, false},
		{"slack same team", "slack", creds{"bot_token": "a", "team_id": "T1"}, creds{"bot_token": "b", "team_id": "T1"}, false},
		{"slack another team", "slack", creds{"bot_token": "a", "team_id": "T1"}, creds{"bot_token": "b", "team_id": "T2"}, true},
		{"slack unconfirmed", "slack", creds{"bot_token": "a", "team_id": "T1"}, creds{"bot_token": "b"}, true},
		{"slack never known", "slack", creds{"bot_token": "a"}, creds{"bot_token": "b"}, true},
		{"slack new address", "slack", creds{"bot_token": "a"}, creds{"bot_token": "a", "api_base": "https://b.invalid"}, true},
		{"email", "email", creds{"smtp_host": "a"}, creds{"smtp_host": "b"}, false},
	} {
		if got := pointsElsewhere(tc.kind, tc.stored, tc.next); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestKeepSlackTeam(t *testing.T) {
	stored := map[string]string{"bot_token": "a", "team_id": "T1"}
	for _, next := range []map[string]string{{"bot_token": "a"}, {"bot_token": "a", "team_id": "TYPED"}} {
		if got := keepSlackTeam("slack", stored, next); got["team_id"] != "T1" {
			t.Errorf("same token: team %q", got["team_id"])
		}
	}
	if got := keepSlackTeam("slack", stored, map[string]string{"bot_token": "b"}); got["team_id"] != "" {
		t.Errorf("new token: team %q", got["team_id"])
	}
}

// The team is what auth.test says of the token, never what was there before.
func TestSlackEnrich_ForgetsAnUnconfirmedTeam(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	answer := `{"ok":false,"error":"invalid_auth"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	d := &Deps{Logger: discardLogger()}
	creds := map[string]string{"api_base": srv.URL, "bot_token": "b", "team_id": "T1"}
	d.slackEnrich(context.Background(), creds)
	if _, kept := creds["team_id"]; kept {
		t.Errorf("team kept: %v", creds)
	}
	answer = `{"ok":true,"url":"https://acme.slack.invalid/","team_id":"T2"}`
	d.slackEnrich(context.Background(), creds)
	if creds["team_id"] != "T2" {
		t.Errorf("team %q, want T2", creds["team_id"])
	}
}

func TestDropKeptWebhookSecret(t *testing.T) {
	stored := map[string]string{"token": "t", "webhook_secret": "old"}
	for name, tc := range map[string]struct{ next, want map[string]string }{
		"carried over": {map[string]string{"token": "t", "webhook_secret": "old"}, map[string]string{"token": "t"}},
		"replaced": {
			map[string]string{"token": "t", "webhook_secret": "new"},
			map[string]string{"token": "t", "webhook_secret": "new"},
		},
	} {
		before := maps.Clone(tc.next)
		if got := dropKeptWebhookSecret(stored, tc.next); !maps.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
		if !maps.Equal(tc.next, before) {
			t.Errorf("%s: the edit's own map changed: %v", name, tc.next)
		}
	}
}
