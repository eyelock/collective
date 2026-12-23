package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestHandlePrivacy(t *testing.T) {
	t.Run("redirects to the profile Data & Privacy tab", func(t *testing.T) {
		s := newTestServer(t, newFake(), nil, nil)
		rec := run(t, s.handlePrivacy, ctxReq(http.MethodGet, "/privacy", "", nil))
		if rec.Code != http.StatusFound {
			t.Fatalf("code = %d, want %d", rec.Code, http.StatusFound)
		}
		loc := rec.Header().Get("Location")
		if loc != "/profile?tab=data#data" {
			t.Errorf("Location = %q, want /profile?tab=data#data", loc)
		}
	})

	t.Run("preserves an existing query string alongside the tab", func(t *testing.T) {
		s := newTestServer(t, newFake(), nil, nil)
		rec := run(t, s.handlePrivacy, ctxReq(http.MethodGet, "/privacy?notice=hi", "", nil))
		if rec.Code != http.StatusFound {
			t.Fatalf("code = %d, want %d", rec.Code, http.StatusFound)
		}
		loc := rec.Header().Get("Location")
		if loc != "/profile?tab=data&notice=hi#data" {
			t.Errorf("Location = %q, want /profile?tab=data&notice=hi#data", loc)
		}
	})

	t.Run("drops a query string that is not a local URL", func(t *testing.T) {
		s := newTestServer(t, newFake(), nil, nil)
		rec := run(t, s.handlePrivacy, ctxReq(http.MethodGet, `/privacy?notice=a\b`, "", nil))
		if loc := rec.Header().Get("Location"); loc != "/profile?tab=data#data" {
			t.Errorf("Location = %q, want /profile?tab=data#data", loc)
		}
	})
}

func TestHandlePrivacyDeletionRequest(t *testing.T) {
	t.Run("502 on transport error", func(t *testing.T) {
		reg := newFake().onErr("POST", "/v1/partners/alice/deletion-requests", errMeterDown)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handlePrivacyDeletionRequest, ctxReq(http.MethodPost, "/privacy/deletion-requests", "", nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d, want 502", rec.Code)
		}
	})

	t.Run("redirects on 202 from registry", func(t *testing.T) {
		reg := newFake().on("POST", "/v1/partners/alice/deletion-requests", 202, `{"id":"r1","status":"pending"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handlePrivacyDeletionRequest, ctxReq(http.MethodPost, "/privacy/deletion-requests", "", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/profile?tab=data") {
			t.Errorf("redirect should go to /profile?tab=data, got %q", loc)
		}
	})

	t.Run("upstream error surfaces status code", func(t *testing.T) {
		reg := newFake().on("POST", "/v1/partners/alice/deletion-requests", 403, `{"reason":"denied"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handlePrivacyDeletionRequest, ctxReq(http.MethodPost, "/privacy/deletion-requests", "", nil))
		if rec.Code == http.StatusSeeOther {
			t.Fatal("should not redirect on upstream error")
		}
	})

	t.Run("back param with query string → notice appended", func(t *testing.T) {
		reg := newFake().on("POST", "/v1/partners/alice/deletion-requests", 202, `{"id":"r1","status":"pending"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handlePrivacyDeletionRequest,
			ctxReq(http.MethodPost, "/privacy/deletion-requests", "back=/profile?tab=data", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/profile?tab=data") {
			t.Errorf("Location = %q; want back URL", loc)
		}
		if !strings.Contains(loc, "notice=") {
			t.Errorf("Location = %q; want notice param", loc)
		}
	})

	t.Run("back param without query string → notice as first param", func(t *testing.T) {
		reg := newFake().on("POST", "/v1/partners/alice/deletion-requests", 202, `{"id":"r1","status":"pending"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := run(t, s.handlePrivacyDeletionRequest,
			ctxReq(http.MethodPost, "/privacy/deletion-requests", "back=/profile", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/profile?notice=") {
			t.Errorf("Location = %q; want /profile?notice=...", loc)
		}
	})
}

func TestHandlePrivacyDataExport(t *testing.T) {
	t.Run("502 on transport error", func(t *testing.T) {
		gw := newFake().onErr("POST", "/v1/me/data-export", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		rec := run(t, s.handlePrivacyDataExport, ctxReq(http.MethodPost, "/privacy/data-export", "", nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d, want 502", rec.Code)
		}
	})

	t.Run("redirects on 202 from gateway", func(t *testing.T) {
		gw := newFake().on("POST", "/v1/me/data-export", 202, `{"id":"req-1","status":"pending"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := run(t, s.handlePrivacyDataExport, ctxReq(http.MethodPost, "/privacy/data-export", "", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/profile?tab=data") {
			t.Errorf("redirect should go to /profile?tab=data, got %q", loc)
		}
	})

	t.Run("upstream error surfaces status code", func(t *testing.T) {
		gw := newFake().on("POST", "/v1/me/data-export", 403, `{"reason":"denied"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := run(t, s.handlePrivacyDataExport, ctxReq(http.MethodPost, "/privacy/data-export", "", nil))
		if rec.Code == http.StatusSeeOther {
			t.Fatal("should not redirect on upstream error")
		}
	})
}

func TestHandlePrivacyDataExportDownload(t *testing.T) {
	t.Run("streams the archive on 200", func(t *testing.T) {
		gw := newFake().on("GET", "/v1/me/data-export/tok-a/download", 200, "PK\x03\x04fake-zip-bytes")
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/privacy/data-export/tok-a/download", "", nil)
		r.SetPathValue("token", "tok-a")
		rec := run(t, s.handlePrivacyDataExportDownload, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
			t.Errorf("Content-Type = %q, want application/zip", ct)
		}
		if !strings.Contains(rec.Body.String(), "fake-zip-bytes") {
			t.Error("expected the archive body to be streamed through")
		}
	})

	t.Run("404 when the gateway rejects (not owned / expired)", func(t *testing.T) {
		// This is the web-tier half of the tenant-isolation path: the gateway is
		// the one that verifies ownership (data_export.go); the web handler must
		// faithfully surface a non-200 as a download failure, never substitute
		// its own success.
		gw := newFake().on("GET", "/v1/me/data-export/tok-b/download", 404, `{"error":"not found"}`)
		s := newTestServer(t, nil, gw, nil)
		r := ctxReq(http.MethodGet, "/privacy/data-export/tok-b/download", "", nil)
		r.SetPathValue("token", "tok-b")
		rec := run(t, s.handlePrivacyDataExportDownload, r)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})
}
