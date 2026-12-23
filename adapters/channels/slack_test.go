package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// slackServer mimics chat.postMessage: records the request, replies with the
// given HTTP status + JSON body.
func slackServer(t *testing.T, status int, body string, captured *map[string]any) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if captured != nil {
			_ = json.NewDecoder(r.Body).Decode(captured)
			(*captured)["_auth"] = r.Header.Get("Authorization")
			(*captured)["_path"] = r.URL.Path
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func slackReq() DeliveryRequest {
	return DeliveryRequest{
		Address:        "C12345",
		Type:           "review_turn",
		Preview:        "Sam replied to your thread",
		DeepLink:       "http://localhost:7500/reviews/t-1",
		CollectiveSlug: "c0",
	}
}

func TestSlackAdapter_Type(t *testing.T) {
	if got := (&SlackAdapter{}).Type(); got != "slack" {
		t.Errorf("Type() = %q, want slack", got)
	}
}

func TestSlackAdapter_NotConfigured(t *testing.T) {
	a := NewSlackAdapter("https://slack.com/api", "", nil) // no token
	status, err := a.Deliver(context.Background(), slackReq())
	if status != StatusPermanentFailure || err == nil {
		t.Fatalf("got (%q, %v), want permanent_failure + error", status, err)
	}
}

func TestSlackAdapter_OK(t *testing.T) {
	captured := map[string]any{}
	ts := slackServer(t, http.StatusOK, `{"ok":true}`, &captured)
	a := NewSlackAdapter(ts.URL, "xoxb-test", ts.Client())

	status, err := a.Deliver(context.Background(), slackReq())
	if status != StatusOK || err != nil {
		t.Fatalf("got (%q, %v), want ok", status, err)
	}
	if captured["channel"] != "C12345" {
		t.Errorf("channel = %v, want C12345", captured["channel"])
	}
	if captured["_auth"] != "Bearer xoxb-test" {
		t.Errorf("auth = %v", captured["_auth"])
	}
	if captured["_path"] != "/chat.postMessage" {
		t.Errorf("path = %v", captured["_path"])
	}
}

func TestSlackAdapter_AppError(t *testing.T) {
	ts := slackServer(t, http.StatusOK, `{"ok":false,"error":"channel_not_found"}`, nil)
	a := NewSlackAdapter(ts.URL, "xoxb-test", ts.Client())
	status, err := a.Deliver(context.Background(), slackReq())
	if status != StatusPermanentFailure || err == nil {
		t.Fatalf("got (%q, %v), want permanent_failure", status, err)
	}
}

func TestSlackAdapter_RateLimitedAndServerErrorRetry(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway} {
		ts := slackServer(t, code, `{"ok":false,"error":"ratelimited"}`, nil)
		a := NewSlackAdapter(ts.URL, "xoxb-test", ts.Client())
		status, err := a.Deliver(context.Background(), slackReq())
		if status != StatusRetry || err == nil {
			t.Fatalf("HTTP %d: got (%q, %v), want retry", code, status, err)
		}
	}
}

func TestSlackAdapter_ClientErrorPermanent(t *testing.T) {
	ts := slackServer(t, http.StatusUnauthorized, `{"ok":false,"error":"invalid_auth"}`, nil)
	a := NewSlackAdapter(ts.URL, "xoxb-test", ts.Client())
	status, err := a.Deliver(context.Background(), slackReq())
	if status != StatusPermanentFailure || err == nil {
		t.Fatalf("got (%q, %v), want permanent_failure", status, err)
	}
}
