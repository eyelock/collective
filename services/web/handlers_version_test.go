package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleVersion(t *testing.T) {
	const token = "s3cret-probe-token"
	newServer := func() *server {
		return &server{
			version:           "v0.5.16",
			commit:            "abcdef1234567890",
			branch:            "main",
			versionProbeToken: token,
		}
	}

	t.Run("404 when token unset (probe disabled)", func(t *testing.T) {
		s := newServer()
		s.versionProbeToken = ""
		rec := httptest.NewRecorder()
		s.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/version?token="+token, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})

	t.Run("404 on wrong token", func(t *testing.T) {
		s := newServer()
		rec := httptest.NewRecorder()
		s.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/version?token=wrong", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})

	t.Run("404 on missing token", func(t *testing.T) {
		s := newServer()
		rec := httptest.NewRecorder()
		s.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/version", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})

	t.Run("200 + JSON body on correct token", func(t *testing.T) {
		s := newServer()
		rec := httptest.NewRecorder()
		s.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/version?token="+token, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		var got versionInfo
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("body not JSON: %v", err)
		}
		if got.Version != "v0.5.16" || got.Commit != "abcdef1234567890" || got.Branch != "main" {
			t.Errorf("body = %+v, want version/commit/branch populated", got)
		}
	})
}
