package slack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
)

func slackSrv(t *testing.T, status int, body string, captured *map[string]any) *httptest.Server {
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

func TestClient_Available(t *testing.T) {
	if NewClient("", "", nil).Available() {
		t.Error("no token should report unavailable")
	}
	if !NewClient("", "xoxb-123", nil).Available() {
		t.Error("token present should report available")
	}
}

func TestClient_AuthTest_OK(t *testing.T) {
	captured := map[string]any{}
	srv := slackSrv(t, http.StatusOK,
		`{"ok":true,"url":"https://acme.slack.com/","team":"Acme","team_id":"T123"}`, &captured)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())

	ws, err := c.AuthTest(context.Background())
	if err != nil {
		t.Fatalf("AuthTest() err=%v", err)
	}
	if ws.URL != "https://acme.slack.com" { // trailing slash trimmed
		t.Errorf("URL = %q, want https://acme.slack.com", ws.URL)
	}
	if ws.TeamID != "T123" || ws.Team != "Acme" {
		t.Errorf("ws = %+v", ws)
	}
	if captured["_auth"] != "Bearer xoxb-test" || captured["_path"] != "/auth.test" {
		t.Errorf("auth=%v path=%v", captured["_auth"], captured["_path"])
	}
}

func TestClient_AuthTest_BadToken(t *testing.T) {
	srv := slackSrv(t, http.StatusOK, `{"ok":false,"error":"invalid_auth"}`, nil)
	c := NewClient(srv.URL, "xoxb-bad", srv.Client())

	if _, err := c.AuthTest(context.Background()); err == nil {
		t.Error("expected error on ok:false")
	} else if IsRetry(err) {
		t.Error("invalid_auth must be permanent, not a RetryError")
	}
}

func TestClient_AuthTest_Transient(t *testing.T) {
	srv := slackSrv(t, http.StatusServiceUnavailable, ``, nil)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())

	if _, err := c.AuthTest(context.Background()); err == nil || !IsRetry(err) {
		t.Errorf("5xx should be a RetryError, got %v", err)
	}
}

func TestClient_Post_OK(t *testing.T) {
	captured := map[string]any{}
	srv := slackSrv(t, http.StatusOK, `{"ok":true,"ts":"1700000000.000100"}`, &captured)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())

	ts, err := c.Post(context.Background(), "C1", "", "hello")
	if err != nil || ts != "1700000000.000100" {
		t.Fatalf("Post() ts=%q err=%v", ts, err)
	}
	if captured["channel"] != "C1" {
		t.Errorf("channel = %v, want C1", captured["channel"])
	}
	if captured["_auth"] != "Bearer xoxb-test" {
		t.Errorf("auth = %v", captured["_auth"])
	}
	if captured["_path"] != "/chat.postMessage" {
		t.Errorf("path = %v", captured["_path"])
	}
	if _, ok := captured["thread_ts"]; ok {
		t.Error("thread_ts must be absent for a new thread")
	}
}

func TestClient_Post_Thread(t *testing.T) {
	captured := map[string]any{}
	srv := slackSrv(t, http.StatusOK, `{"ok":true,"ts":"1700000000.000200"}`, &captured)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())

	if _, err := c.Post(context.Background(), "C1", "1700000000.000100", "reply"); err != nil {
		t.Fatal(err)
	}
	if captured["thread_ts"] != "1700000000.000100" {
		t.Errorf("thread_ts = %v, want 1700000000.000100", captured["thread_ts"])
	}
}

func TestClient_PostAs_Username(t *testing.T) {
	captured := map[string]any{}
	srv := slackSrv(t, http.StatusOK, `{"ok":true,"ts":"1700000000.000300"}`, &captured)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())

	// A non-empty username rides chat.postMessage as the display-name override
	// (requires the app's chat:write.customize scope) — ADR-0135.
	if _, err := c.PostAs(context.Background(), "C1", "", "hi", "dana (Collective)"); err != nil {
		t.Fatal(err)
	}
	if captured["username"] != "dana (Collective)" {
		t.Errorf("username = %v, want 'dana (Collective)'", captured["username"])
	}

	// A blank username (and plain Post) must omit the field entirely.
	captured = map[string]any{}
	if _, err := c.PostAs(context.Background(), "C1", "", "hi", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := captured["username"]; ok {
		t.Error("blank username must be omitted from the payload")
	}
}

func TestClient_PostCustomized_UsernameAndIcon(t *testing.T) {
	captured := map[string]any{}
	srv := slackSrv(t, http.StatusOK, `{"ok":true,"ts":"1700000000.000400"}`, &captured)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())

	if _, err := c.PostCustomized(context.Background(), "C1", "", "hi", "Dana Example", "https://avatars/dana.png"); err != nil {
		t.Fatal(err)
	}
	if captured["username"] != "Dana Example" {
		t.Errorf("username = %v, want 'Dana Example'", captured["username"])
	}
	if captured["icon_url"] != "https://avatars/dana.png" {
		t.Errorf("icon_url = %v, want the avatar", captured["icon_url"])
	}
}

func TestClient_UserInfo(t *testing.T) {
	t.Run("prefers display_name and returns the avatar", func(t *testing.T) {
		captured := map[string]any{}
		srv := slackSrv(t, http.StatusOK,
			`{"ok":true,"user":{"name":"dexample","profile":{"real_name":"Dana Example","display_name":"dana","image_72":"https://a/72.png"}}}`, &captured)
		c := NewClient(srv.URL, "xoxb-test", srv.Client())

		u, err := c.UserInfo(context.Background(), "U123")
		if err != nil {
			t.Fatalf("UserInfo() err=%v", err)
		}
		if u.DisplayName != "dana" || u.IconURL != "https://a/72.png" {
			t.Errorf("user = %+v", u)
		}
		if captured["_path"] != "/users.info" {
			t.Errorf("path = %v, want /users.info", captured["_path"])
		}
	})
	t.Run("falls back display_name → real_name → name", func(t *testing.T) {
		srv := slackSrv(t, http.StatusOK,
			`{"ok":true,"user":{"name":"dexample","profile":{"real_name":"Dana Example","display_name":"","image_72":""}}}`, nil)
		c := NewClient(srv.URL, "xoxb-test", srv.Client())
		if u, _ := c.UserInfo(context.Background(), "U123"); u.DisplayName != "Dana Example" {
			t.Errorf("want real_name fallback, got %q", u.DisplayName)
		}
	})
	t.Run("ok:false is a permanent error", func(t *testing.T) {
		srv := slackSrv(t, http.StatusOK, `{"ok":false,"error":"user_not_found"}`, nil)
		c := NewClient(srv.URL, "xoxb-test", srv.Client())
		if _, err := c.UserInfo(context.Background(), "U123"); err == nil || IsRetry(err) {
			t.Errorf("want permanent error, got %v", err)
		}
	})
}

func TestClient_Post_AppError(t *testing.T) {
	srv := slackSrv(t, http.StatusOK, `{"ok":false,"error":"channel_not_found"}`, nil)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	_, err := c.Post(context.Background(), "C1", "", "hi")
	if err == nil || IsRetry(err) {
		t.Fatalf("ok:false should be a permanent error, got %v", err)
	}
}

func TestClient_Post_Transient(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway} {
		srv := slackSrv(t, code, `{}`, nil)
		c := NewClient(srv.URL, "xoxb-test", srv.Client())
		_, err := c.Post(context.Background(), "C1", "", "hi")
		if !IsRetry(err) {
			t.Errorf("HTTP %d: want RetryError, got %v", code, err)
		}
	}
}

func TestClient_Post_PermanentOnClientError(t *testing.T) {
	srv := slackSrv(t, http.StatusUnauthorized, `{"ok":false,"error":"invalid_auth"}`, nil)
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	_, err := c.Post(context.Background(), "C1", "", "hi")
	if err == nil || IsRetry(err) {
		t.Fatalf("401 should be a permanent error, got %v", err)
	}
}

func TestClient_Post_TransportError_IsRetry(t *testing.T) {
	// Close the server before connecting — produces a transport error wrapped as RetryError.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	client := srv.Client()
	srv.Close()

	c := NewClient(url, "xoxb-test", client)
	_, err := c.Post(context.Background(), "C1", "", "hi")
	if !IsRetry(err) {
		t.Fatalf("transport error should be RetryError, got %T: %v", err, err)
	}
}

func TestRetryError_ErrorAndUnwrap(t *testing.T) {
	cause := errors.New("connection refused")
	re := &RetryError{cause: cause}
	if re.Error() != "connection refused" {
		t.Errorf("Error() = %q", re.Error())
	}
	if errors.Unwrap(re) != cause {
		t.Errorf("Unwrap() = %v, want %v", errors.Unwrap(re), cause)
	}
}

func TestClient_ListChannels_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/conversations.list" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"ok":true,"channels":[
			{"id":"C1","name":"general","is_private":false,"topic":{"value":"chat"},"num_members":10},
			{"id":"C2","name":"random","is_private":false,"num_members":5}
		],"response_metadata":{"next_cursor":""}}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	channels, nextCursor, err := c.ListChannels(context.Background(), "", "", 0)
	if err != nil {
		t.Fatalf("ListChannels() err = %v", err)
	}
	if len(channels) != 2 {
		t.Fatalf("got %d channels, want 2", len(channels))
	}
	if channels[0].Name != "general" || channels[0].Topic != "chat" {
		t.Errorf("channels[0] = %+v", channels[0])
	}
	if nextCursor != "" {
		t.Errorf("nextCursor = %q, want exhausted scan", nextCursor)
	}
}

// twoPageChannelServer reproduces the short-page reality of conversations.list:
// Slack applies `limit` to its raw scan BEFORE dropping private channels the
// bot isn't in, so page 1 comes back short WITH a cursor, and the newest
// channels (here the c0-kai pair) only appear on page 2. The 2026-06-06 dogfood
// walk hit exactly this: 5 of 8 shown, the bound-for channels invisible.
func twoPageChannelServer(t *testing.T, hits *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		if got := r.URL.Query().Get("limit"); got != "200" {
			t.Errorf("raw page limit = %s, want 200 (never the caller's page size)", got)
		}
		switch r.URL.Query().Get("cursor") {
		case "":
			_, _ = w.Write([]byte(`{"ok":true,"channels":[
				{"id":"C1","name":"general","is_private":false},
				{"id":"C2","name":"random","is_private":false},
				{"id":"C3","name":"tech","is_private":false},
				{"id":"C4","name":"c0-collective-general","is_private":false},
				{"id":"C5","name":"c0-collective-help","is_private":false}
			],"response_metadata":{"next_cursor":"page-2"}}`))
		case "page-2":
			_, _ = w.Write([]byte(`{"ok":true,"channels":[
				{"id":"C6","name":"c0-kai-01","is_private":true},
				{"id":"C7","name":"c0-kai-02","is_private":false}
			],"response_metadata":{"next_cursor":""}}`))
		default:
			t.Errorf("unexpected cursor %q", r.URL.Query().Get("cursor"))
		}
	}))
}

func TestClient_ListChannels_FollowsCursorToFillPage(t *testing.T) {
	var hits int
	srv := twoPageChannelServer(t, &hits)
	defer srv.Close()
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	channels, nextCursor, err := c.ListChannels(context.Background(), "", "", 8)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(channels) != 7 {
		t.Fatalf("got %d channels, want all 7 across both pages", len(channels))
	}
	if channels[5].Name != "c0-kai-01" || channels[6].Name != "c0-kai-02" {
		t.Errorf("page-2 channels missing: %+v", channels)
	}
	if nextCursor != "" || hits != 2 {
		t.Errorf("nextCursor = %q hits = %d, want exhausted after 2 pages", nextCursor, hits)
	}
}

func TestClient_ListChannels_FilterScansPastFirstPage(t *testing.T) {
	var hits int
	srv := twoPageChannelServer(t, &hits)
	defer srv.Close()
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	channels, _, err := c.ListChannels(context.Background(), "kai", "", 8)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(channels) != 2 || channels[0].Name != "c0-kai-01" {
		t.Fatalf("filter must reach page 2: got %v", channels)
	}
}

func TestClient_ListChannels_ScanCeiling(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		// Endless workspace: every page has a cursor; nothing matches the filter.
		_, _ = w.Write([]byte(`{"ok":true,"channels":[
			{"id":"C1","name":"nothing-here","is_private":false}
		],"response_metadata":{"next_cursor":"more"}}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	channels, nextCursor, err := c.ListChannels(context.Background(), "kai", "", 8)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(channels) != 0 {
		t.Errorf("got %d channels, want 0", len(channels))
	}
	if hits != channelScanMaxPages {
		t.Errorf("scanned %d pages, want ceiling %d", hits, channelScanMaxPages)
	}
	if nextCursor == "" {
		t.Error("ceiling hit must return a resume cursor, not pretend exhaustion")
	}
}

func TestClient_ListChannels_NameFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"channels":[
			{"id":"C1","name":"general","is_private":false},
			{"id":"C2","name":"engineering","is_private":false},
			{"id":"C3","name":"random","is_private":false}
		]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	channels, _, err := c.ListChannels(context.Background(), "ENG", "", 0)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(channels) != 1 || channels[0].Name != "engineering" {
		t.Fatalf("got %d channels (%v), want 1 (engineering)", len(channels), channels)
	}
}

func TestClient_ListChannels_AppError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"missing_scope"}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "xoxb-test", srv.Client())
	_, _, err := c.ListChannels(context.Background(), "", "", 0)
	if err == nil {
		t.Error("expected error on ok:false")
	}
}

func TestClient_EncodesQueryValues(t *testing.T) {
	const value = "dGVhbTpD+MDYx/NQ==&limit=1%41#end"

	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "xoxb-test", srv.Client())

	t.Run("users.info", func(t *testing.T) {
		if _, err := c.UserInfo(context.Background(), value); err != nil {
			t.Fatalf("UserInfo() err = %v", err)
		}
		want := url.Values{"user": {value}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("query = %v, want %v", got, want)
		}
	})
	t.Run("conversations.list", func(t *testing.T) {
		if _, _, err := c.ListChannels(context.Background(), "", value, 0); err != nil {
			t.Fatalf("ListChannels() err = %v", err)
		}
		want := url.Values{
			"limit":            {"200"},
			"types":            {"public_channel,private_channel"},
			"exclude_archived": {"true"},
			"cursor":           {value},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("query = %v, want %v", got, want)
		}
	})
}
