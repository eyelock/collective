package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestBuildPager(t *testing.T) {
	t.Run("no rows → nothing at all, not even a status line", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/admin", "", nil), "/admin", nil, "", 0, 50)
		if p.TotalPages != 0 || p.Links != nil || p.PrevURL != "" || p.NextURL != "" {
			t.Errorf("got %+v, want the zero value (empty collection — caller's empty-state box covers it)", p)
		}
	})

	t.Run("total fits in one page → status line + size control render, no Prev/Next/number links", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/admin", "", nil), "/admin", nil, "", 30, 50)
		if p.Links != nil || p.PrevURL != "" || p.NextURL != "" {
			t.Errorf("got %+v, want Links/Prev/Next all empty", p)
		}
		if p.Page != 1 || p.TotalPages != 1 || p.PageSize != 50 {
			t.Errorf("got Page=%d TotalPages=%d PageSize=%d, want 1/1/50 — \"Page 1 of 1\" must still render", p.Page, p.TotalPages, p.PageSize)
		}
		if p.CurrentURL != "/admin" {
			t.Errorf("CurrentURL = %q, want the request's own path+query (size control's redirect target)", p.CurrentURL)
		}
	})

	t.Run("middle page: Prev + Next both present, current marked", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/admin?limit=5&offset=5", "", nil), "/admin", nil, "", 12, 50)
		if p.PrevURL != "/admin?limit=5&offset=0" {
			t.Errorf("prev = %q, want offset=0", p.PrevURL)
		}
		if p.NextURL != "/admin?limit=5&offset=10" {
			t.Errorf("next = %q, want offset=10", p.NextURL)
		}
		if len(p.Links) != 3 {
			t.Fatalf("links = %v, want 3 pages (ceil(12/5), all within the window)", p.Links)
		}
		if !p.Links[1].Current || p.Links[1].Num != 2 {
			t.Errorf("links[1] = %+v, want page 2 current", p.Links[1])
		}
	})

	t.Run("first page → no Prev, has Next", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/admin?limit=5", "", nil), "/admin", nil, "", 12, 50)
		if p.PrevURL != "" {
			t.Errorf("prev = %q, want empty on page 1", p.PrevURL)
		}
		if p.NextURL == "" {
			t.Error("expected a Next URL on page 1 of 3")
		}
	})

	t.Run("last page → has Prev, no Next", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/admin?limit=5&offset=10", "", nil), "/admin", nil, "", 12, 50)
		if p.PrevURL == "" {
			t.Error("expected a Prev URL on the last page")
		}
		if p.NextURL != "" {
			t.Errorf("next = %q, want empty on the last page", p.NextURL)
		}
	})

	t.Run("basePath is honored, not hardcoded to /admin", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/directory?limit=5&offset=5", "", nil), "/directory", nil, "", 12, 50)
		if p.NextURL != "/directory?limit=5&offset=10" {
			t.Errorf("next = %q, want rooted at /directory", p.NextURL)
		}
	})

	t.Run("extra query params (e.g. Directory's filter) are preserved on every page URL", func(t *testing.T) {
		extra := url.Values{"filter": {"partners"}}
		p := buildPager(ctxReq(http.MethodGet, "/directory?filter=partners&limit=5&offset=5", "", nil), "/directory", extra, "", 12, 50)
		if p.PrevURL != "/directory?filter=partners&limit=5&offset=0" {
			t.Errorf("prev = %q, want filter preserved", p.PrevURL)
		}
		if p.NextURL != "/directory?filter=partners&limit=5&offset=10" {
			t.Errorf("next = %q, want filter preserved", p.NextURL)
		}
		for _, l := range p.Links {
			if !l.Ellipsis && !strings.Contains(l.URL, "filter=partners") {
				t.Errorf("page link %+v missing filter=partners", l)
			}
		}
	})

	// #600 — a page hosting more than one independently-paginated section
	// (Network's Cards + Associates) needs namespaced params so paging one
	// doesn't collide with or reset the other.
	t.Run("paramPrefix namespaces limit/offset for a multi-section page", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/network?cards_limit=5&cards_offset=5&assoc_limit=2", "", nil),
			"/network", nil, "cards_", 12, 50)
		if p.PrevURL != "/network?cards_limit=5&cards_offset=0" {
			t.Errorf("prev = %q, want the cards_ namespace, not bare limit/offset", p.PrevURL)
		}
		if p.NextURL != "/network?cards_limit=5&cards_offset=10" {
			t.Errorf("next = %q, want the cards_ namespace", p.NextURL)
		}
	})

	t.Run("paramPrefix + extra together preserve the OTHER section's pagination state", func(t *testing.T) {
		extra := url.Values{"assoc_limit": {"2"}, "assoc_offset": {"2"}}
		p := buildPager(ctxReq(http.MethodGet, "/network?cards_limit=5&cards_offset=5&assoc_limit=2&assoc_offset=2", "", nil),
			"/network", extra, "cards_", 12, 50)
		if !strings.Contains(p.NextURL, "assoc_limit=2") || !strings.Contains(p.NextURL, "assoc_offset=2") {
			t.Errorf("next = %q, want the Associates section's own pagination preserved", p.NextURL)
		}
	})

	// The control must stay a small, fixed size no matter how large the
	// collection grows — this is the "will the numbered list just keep
	// growing?" concern: a large collection windows down to first/last plus
	// a run around the current page, with ellipsis gaps, never one button
	// per page.
	t.Run("many pages, current in the middle → windowed with ellipsis both sides", func(t *testing.T) {
		// 1000 rows / limit 10 = 100 pages; offset=500 → current page 51.
		p := buildPager(ctxReq(http.MethodGet, "/admin?limit=10&offset=500", "", nil), "/admin", nil, "", 1000, 50)
		if len(p.Links) != 9 { // 1, …, 49 50 [51] 52 53, …, 100
			t.Fatalf("links = %v (len %d), want 9 (first, ellipsis, 5-wide window, ellipsis, last)", p.Links, len(p.Links))
		}
		if p.Links[0].Num != 1 || p.Links[0].Ellipsis {
			t.Errorf("links[0] = %+v, want page 1", p.Links[0])
		}
		if !p.Links[1].Ellipsis {
			t.Errorf("links[1] = %+v, want an ellipsis gap after page 1", p.Links[1])
		}
		last := p.Links[len(p.Links)-1]
		if last.Num != 100 || last.Ellipsis {
			t.Errorf("last link = %+v, want page 100", last)
		}
		if !p.Links[len(p.Links)-2].Ellipsis {
			t.Errorf("second-to-last link = %+v, want an ellipsis gap before the last page", p.Links[len(p.Links)-2])
		}
		mid := p.Links[4] // 1, …, 49, 50, [51], 52, 53, …, 100 → index 4 = 51
		if !mid.Current || mid.Num != 51 {
			t.Errorf("links[4] = %+v, want page 51 current", mid)
		}
	})

	t.Run("many pages, current page 1 → no leading ellipsis, one trailing", func(t *testing.T) {
		p := buildPager(ctxReq(http.MethodGet, "/admin?limit=10", "", nil), "/admin", nil, "", 1000, 50)
		// window covers 1..3, plus page 1 (already in window) and last (100) → 1 2 3 … 100
		for _, l := range p.Links {
			if l.Ellipsis && l.Num != 0 {
				t.Errorf("ellipsis link should carry no Num, got %+v", l)
			}
		}
		ellipses := 0
		for _, l := range p.Links {
			if l.Ellipsis {
				ellipses++
			}
		}
		if ellipses != 1 {
			t.Errorf("got %d ellipsis gaps, want exactly 1 (only trailing, since page 1 has no room before it)", ellipses)
		}
		if p.Links[0].Num != 1 || !p.Links[0].Current {
			t.Errorf("links[0] = %+v, want page 1 current", p.Links[0])
		}
	})
}
