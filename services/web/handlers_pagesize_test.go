package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The pager's size control (templates/partials/pager.html) writes
// list.page_size through as the partner's new default (ADR-0080) and
// redirects back to "next" with this section's limit/offset reset to page 1
// at the new size — one dial, not a per-page override.
func TestHandleSetListPageSize_WritesPreferenceAndRedirects(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()

	req := ctxReq(http.MethodPost, "/me/list-page-size",
		"size=20&next=%2Fdirectory%3Ffilter%3Dpartners%26limit%3D50%26offset%3D50&param_prefix=", nil)
	s.handleSetListPageSize(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d", rec.Code)
	}
	got := reg.lastTo(http.MethodPut, "/v1/me/preferences")
	if got == nil || !strings.Contains(string(got.body), `"list.page_size":20`) {
		t.Errorf("must PUT list.page_size=20, got %v", got)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "filter=partners") {
		t.Errorf("redirect = %q, must preserve unrelated query params from next", loc)
	}
	if !strings.Contains(loc, "limit=20") || !strings.Contains(loc, "offset=0") {
		t.Errorf("redirect = %q, must set limit=20 and reset offset=0", loc)
	}
}

// A multi-section page (Network's Cards + Associates) namespaces its
// limit/offset via param_prefix — the size control must only reset ITS
// section's cursor, never the other section's independently-paginated state.
func TestHandleSetListPageSize_NamespacesParamPrefix(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()

	req := ctxReq(http.MethodPost, "/me/list-page-size",
		"size=100&next=%2Fnetwork%3Fcards_limit%3D50%26cards_offset%3D0%26assoc_limit%3D10%26assoc_offset%3D10&param_prefix=cards_", nil)
	s.handleSetListPageSize(rec, req)

	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "cards_limit=100") || !strings.Contains(loc, "cards_offset=0") {
		t.Errorf("redirect = %q, must set cards_limit=100 and reset cards_offset=0", loc)
	}
	if !strings.Contains(loc, "assoc_limit=10") || !strings.Contains(loc, "assoc_offset=10") {
		t.Errorf("redirect = %q, must preserve the Associates section's own cursor untouched", loc)
	}
}

// An off-site or malformed "next" is never trusted as a redirect target.
func TestHandleSetListPageSize_RejectsOffSiteNext(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()

	req := ctxReq(http.MethodPost, "/me/list-page-size",
		"size=50&next=https%3A%2F%2Fevil.example%2Fsteal&param_prefix=", nil)
	s.handleSetListPageSize(rec, req)

	loc := rec.Header().Get("Location")
	if strings.Contains(loc, "evil.example") {
		t.Errorf("redirect = %q, must never honor an off-site next", loc)
	}
	if loc != "/" {
		t.Errorf("redirect = %q, want a safe fallback (/) for a rejected next", loc)
	}
}

// An unrecognised size value (not one of the control's own options) falls
// back to defaultPageSize rather than trusting an arbitrary client value —
// the registry's isPageSize allowlist would reject it anyway, but the web
// side shouldn't even try.
func TestHandleSetListPageSize_RejectsUnknownSize(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()

	req := ctxReq(http.MethodPost, "/me/list-page-size",
		"size=7&next=%2Fadmin&param_prefix=", nil)
	s.handleSetListPageSize(rec, req)

	got := reg.lastTo(http.MethodPut, "/v1/me/preferences")
	if got == nil || !strings.Contains(string(got.body), `"list.page_size":50`) {
		t.Errorf("unrecognised size must fall back to defaultPageSize (50), got %v", got)
	}
}
