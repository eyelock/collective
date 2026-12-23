package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakePreferenceStore implements preferenceStore with canned responses and
// records the last upsert so tests can assert the write reached the store.
type fakePreferenceStore struct {
	prefs     map[string]json.RawMessage
	getErr    error
	upsertErr error

	upsertedKey   string
	upsertedValue json.RawMessage
}

func (f *fakePreferenceStore) GetPreferences(_ context.Context, _, _ string) (map[string]json.RawMessage, error) {
	return f.prefs, f.getErr
}
func (f *fakePreferenceStore) UpsertPreference(_ context.Context, _, _, key string, value json.RawMessage) error {
	f.upsertedKey = key
	f.upsertedValue = value
	return f.upsertErr
}

// preferencesServer wires the minimum stores for the preference handlers.
// /v1/me/preferences is caller-scoped by construction — no username to
// resolve, no self check to satisfy.
func preferencesServer(prefs *fakePreferenceStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		preferences: prefs,
	}
}

func preferencesReq(method, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, "/v1/me/preferences?collective_id=c0", nil)
	} else {
		r = httptest.NewRequest(method, "/v1/me/preferences?collective_id=c0", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	r = r.WithContext(withCaller(r.Context(), vCaller, "c0"))
	return r
}

// ---- GET /v1/me/preferences ---------------------------------------------------

func TestHandleGetPreferences(t *testing.T) {
	t.Run("success → 200 with stored keys", func(t *testing.T) {
		store := &fakePreferenceStore{prefs: map[string]json.RawMessage{
			"onboarding.dismissed": json.RawMessage(`true`),
		}}
		s := preferencesServer(store)
		rec := httptest.NewRecorder()
		s.handleGetPreferences(rec, preferencesReq(http.MethodGet, ""))
		assertCode(t, rec, http.StatusOK)
		var out struct {
			Preferences map[string]json.RawMessage `json:"preferences"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if string(out.Preferences["onboarding.dismissed"]) != "true" {
			t.Fatalf("missing stored key: %s", rec.Body.String())
		}
	})

	t.Run("empty store → 200 with empty object", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{prefs: nil})
		rec := httptest.NewRecorder()
		s.handleGetPreferences(rec, preferencesReq(http.MethodGet, ""))
		assertCode(t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), `"preferences":{}`) {
			t.Fatalf("want empty preferences object, got %s", rec.Body.String())
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{getErr: errors.New("db down")})
		rec := httptest.NewRecorder()
		s.handleGetPreferences(rec, preferencesReq(http.MethodGet, ""))
		assertCode(t, rec, http.StatusInternalServerError)
	})

	t.Run("no caller in context → 401", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v1/me/preferences?collective_id=c0", nil)
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyCollectiveSlug, "c0"))
		s.handleGetPreferences(rec, r)
		assertCode(t, rec, http.StatusUnauthorized)
	})
}

// ---- PUT /v1/me/preferences ---------------------------------------------------

func TestHandlePutPreferences(t *testing.T) {
	t.Run("onboarding.dismissed bool → 200 and reaches store", func(t *testing.T) {
		store := &fakePreferenceStore{}
		s := preferencesServer(store)
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"onboarding.dismissed":true}}`))
		assertCode(t, rec, http.StatusOK)
		if store.upsertedKey != "onboarding.dismissed" || string(store.upsertedValue) != "true" {
			t.Fatalf("upsert not recorded: key=%q val=%s", store.upsertedKey, store.upsertedValue)
		}
	})

	t.Run("stream.filters object → 200", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"stream.filters":{"show":"waiting","medium":"tasks","depth":"ask"}}}`))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("drawer.state object → 200", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"drawer.state":{"open":true,"size":"expanded"}}}`))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("unknown key → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"theme.dark":true}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("known key wrong value shape → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		// onboarding.dismissed must be a bool, not a string.
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"onboarding.dismissed":"yes"}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("stream.filters bad medium → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"stream.filters":{"medium":"email"}}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("stream.filters unknown field → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"stream.filters":{"sort":"newest"}}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("drawer.state bad size → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"drawer.state":{"open":true,"size":"huge"}}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("a bad key in a batch rejects the whole request (no partial write)", func(t *testing.T) {
		store := &fakePreferenceStore{}
		s := preferencesServer(store)
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"onboarding.dismissed":true,"bogus.key":1}}`))
		assertCode(t, rec, http.StatusBadRequest)
		if store.upsertedKey != "" {
			t.Fatalf("expected no write, but store recorded key %q", store.upsertedKey)
		}
	})

	t.Run("bad JSON → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut, `{bad json`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("upsert store error → 500", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{upsertErr: errors.New("db down")})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"onboarding.dismissed":true}}`))
		assertCode(t, rec, http.StatusInternalServerError)
	})

	t.Run("empty preferences map → 200 (no-op)", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut, `{"preferences":{}}`))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("skills.default_runtime_mode sovereign → 200", func(t *testing.T) {
		store := &fakePreferenceStore{}
		s := preferencesServer(store)
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"skills.default_runtime_mode":"sovereign"}}`))
		assertCode(t, rec, http.StatusOK)
		if store.upsertedKey != "skills.default_runtime_mode" {
			t.Fatalf("upserted key = %q, want skills.default_runtime_mode", store.upsertedKey)
		}
	})

	t.Run("skills.default_runtime_mode native → 200", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"skills.default_runtime_mode":"native"}}`))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("skills.default_runtime_mode invalid value → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"skills.default_runtime_mode":"turbo"}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("release_announcement_last_seen valid RFC3339 → 200", func(t *testing.T) {
		store := &fakePreferenceStore{}
		s := preferencesServer(store)
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"release_announcement_last_seen":"2026-06-30T19:00:00Z"}}`))
		assertCode(t, rec, http.StatusOK)
		if store.upsertedKey != "release_announcement_last_seen" {
			t.Fatalf("upserted key = %q, want release_announcement_last_seen", store.upsertedKey)
		}
	})

	t.Run("release_announcement_last_seen not a timestamp → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"release_announcement_last_seen":"not-a-date"}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("forum.{id}.notifications bool → 200 and reaches store (#365)", func(t *testing.T) {
		store := &fakePreferenceStore{}
		s := preferencesServer(store)
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"forum.11111111-1111-1111-1111-111111111111.notifications":false}}`))
		assertCode(t, rec, http.StatusOK)
		if store.upsertedKey != "forum.11111111-1111-1111-1111-111111111111.notifications" || string(store.upsertedValue) != "false" {
			t.Fatalf("upsert not recorded: key=%q val=%s", store.upsertedKey, store.upsertedValue)
		}
	})

	t.Run("forum.{id}.notifications non-bool value → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"forum.11111111-1111-1111-1111-111111111111.notifications":"nope"}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("forum.notifications missing the id segment → 400 (not matched by the pattern)", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"forum.notifications":true}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("notifications.digest_frequency valid enum values → 200 (#567)", func(t *testing.T) {
		for _, v := range []string{"realtime", "daily", "off"} {
			store := &fakePreferenceStore{}
			s := preferencesServer(store)
			rec := httptest.NewRecorder()
			s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
				`{"preferences":{"notifications.digest_frequency":"`+v+`"}}`))
			assertCode(t, rec, http.StatusOK)
			if store.upsertedKey != "notifications.digest_frequency" || string(store.upsertedValue) != `"`+v+`"` {
				t.Fatalf("upsert not recorded for %q: key=%q val=%s", v, store.upsertedKey, store.upsertedValue)
			}
		}
	})

	t.Run("notifications.digest_frequency invalid value → 400", func(t *testing.T) {
		s := preferencesServer(&fakePreferenceStore{})
		rec := httptest.NewRecorder()
		s.handlePutPreferences(rec, preferencesReq(http.MethodPut,
			`{"preferences":{"notifications.digest_frequency":"weekly"}}`))
		assertCode(t, rec, http.StatusBadRequest)
	})
}
