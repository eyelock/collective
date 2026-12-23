package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMeterWithRequestLogging_Passthrough(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := withRequestLogging(logger, inner)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rr.Code, http.StatusOK)
	}
}

func TestMeterStatusWriter_CapturesStatus(t *testing.T) {
	rr := httptest.NewRecorder()
	sw := &statusWriter{ResponseWriter: rr, status: 200}

	sw.WriteHeader(http.StatusNotFound)

	if sw.status != http.StatusNotFound {
		t.Errorf("sw.status = %d, want %d", sw.status, http.StatusNotFound)
	}
	if rr.Code != http.StatusNotFound {
		t.Errorf("recorder.Code = %d, want %d", rr.Code, http.StatusNotFound)
	}
}

func TestMeterRespondJSON_WritesJSON(t *testing.T) {
	rr := httptest.NewRecorder()
	respondJSON(rr, http.StatusCreated, map[string]string{"status": "ok"})

	if ct := rr.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if rr.Code != http.StatusCreated {
		t.Errorf("status = %d, want %d", rr.Code, http.StatusCreated)
	}

	var got map[string]string
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("body decode failed: %v", err)
	}
	if got["status"] != "ok" {
		t.Errorf("body[status] = %q, want %q", got["status"], "ok")
	}
}

func TestGetenv_EnvSet(t *testing.T) {
	t.Setenv("SOME_KEY", "val")
	if got := getenv("SOME_KEY", "def"); got != "val" {
		t.Errorf("getenv = %q, want %q", got, "val")
	}
}

func TestGetenv_EnvUnset(t *testing.T) {
	t.Setenv("SOME_KEY", "")
	if got := getenv("SOME_KEY", "def"); got != "def" {
		t.Errorf("getenv = %q, want %q", got, "def")
	}
}
