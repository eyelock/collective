// A reusable numbered pager for bounded, offset-based lists that emit
// X-Total-Count (CONTRIBUTING.md's "Web UI consumption pattern" — the
// bounded/offset-list shape; the keyset-firehose counterpart is the
// "Load more" pattern in handlers_other.go). Any handler rendering such a
// list builds one of these and renders it with {{template "pager" .}}
// (templates/partials/pager.html).
package main

import (
	"net/http"
	"net/url"
	"strconv"
)

// PagerLink is one entry in a numbered pager: a page number (a link unless
// it's the current page) or an ellipsis gap.
type PagerLink struct {
	Num      int
	URL      string
	Current  bool
	Ellipsis bool // true → render "…"; Num/URL/Current unused
}

// Pager is the full widget: a "Page X of Y" status line always shown when the
// collection has any rows, plus a windowed run of page-number links (see
// pagerWindow) and Prev/Next URLs — the latter three stay empty when the
// collection fits on one page (Page 1 of 1), so only the status + size
// control render, no dead Prev/Next controls. A zero value (TotalPages == 0)
// means there's nothing to page over at all — render nothing (the caller's
// empty-state box already covers that case).
type Pager struct {
	Links   []PagerLink
	PrevURL string
	NextURL string
	// Page/TotalPages back the "Page X of Y" status line.
	Page       int
	TotalPages int
	// PageSize is the limit actually applied to this render — pre-selects the
	// size control's dropdown, which may differ from the partner's stored
	// default when the URL carries an explicit ?limit= override.
	PageSize int
	// ParamPrefix is threaded through to the size control so its POST knows
	// which section's cursor to reset on a multi-pager page (Network's
	// cards_/assoc_ split) — same purpose as buildPager's own paramPrefix.
	ParamPrefix string
	// CurrentURL is this request's full path+query (path.RequestURI()) — the
	// size control's "next" hidden field, so its POST handler can flip just
	// this section's limit/offset and redirect back preserving everything
	// else (other section's cursor, active filters, …) without buildPager
	// having to reconstruct them.
	CurrentURL string
}

// defaultPageSize mirrors the registry/gateway's own list-endpoint default
// (services/registry/main.go's parseLimitOffset) — the page size assumed when
// a request carries no explicit ?limit=, so the pager's page count matches
// what was actually fetched.
const defaultPageSize = 50

// pagerWindow bounds how many page-number links render around the current
// page (first, …, current-2..current+2, …, last) so the control stays a
// fixed, small size no matter how large the collection grows — a plain
// unwindowed "one button per page" list would grow without bound.
const pagerWindow = 2

// buildPager turns the request's own offset/limit plus a collection's total
// row count into a windowed numbered pager rooted at basePath (e.g. "/admin").
// paramPrefix namespaces the limit/offset query params ("" → "limit"/"offset";
// "cards_" → "cards_limit"/"cards_offset") — needed when a page hosts more than
// one independently-paginated section (e.g. Network's Cards + Associates),
// so paging one section's query params don't collide with or reset the
// other's. extra carries additional query params every generated page URL
// must preserve (Directory's ?filter=partners, or — for a multi-section page —
// the OTHER section's current limit/offset); pass nil when there's nothing to
// preserve. defaultLimit is the effective limit to assume when the URL carries
// no explicit ?{prefix}limit= — callers resolve this once via
// s.effectivePageSize(ctx, sess) so an unset URL param falls back to the
// partner's stored size-control preference, not a hardcoded constant.
// Returns a zero-value Pager (TotalPages == 0) when the collection is empty;
// a non-empty collection always gets Page/TotalPages/PageSize/CurrentURL
// populated even when it fits on one page — only Links/PrevURL/NextURL stay
// empty in that case, so "Page 1 of 1" plus the size control still render
// without dead Prev/Next controls.
func buildPager(r *http.Request, basePath string, extra url.Values, paramPrefix string, total, defaultLimit int) Pager {
	limitParam, offsetParam := paramPrefix+"limit", paramPrefix+"offset"
	limit := defaultLimit
	if v, err := strconv.Atoi(r.URL.Query().Get(limitParam)); err == nil && v > 0 {
		limit = v
	}
	offset := 0
	if v, err := strconv.Atoi(r.URL.Query().Get(offsetParam)); err == nil && v > 0 {
		offset = v
	}
	if total <= 0 || limit <= 0 {
		return Pager{}
	}
	totalPages := (total + limit - 1) / limit
	current := offset/limit + 1
	pageURL := func(n int) string {
		q := url.Values{}
		for k, vs := range extra {
			q[k] = vs
		}
		q.Set(limitParam, strconv.Itoa(limit))
		q.Set(offsetParam, strconv.Itoa((n-1)*limit))
		return basePath + "?" + q.Encode()
	}

	p := Pager{
		Page:        current,
		TotalPages:  totalPages,
		PageSize:    limit,
		ParamPrefix: paramPrefix,
		CurrentURL:  r.URL.RequestURI(),
	}
	if totalPages <= 1 {
		return p
	}

	show := map[int]bool{1: true, totalPages: true}
	for n := current - pagerWindow; n <= current+pagerWindow; n++ {
		if n >= 1 && n <= totalPages {
			show[n] = true
		}
	}
	var links []PagerLink
	last := 0
	for n := 1; n <= totalPages; n++ {
		if !show[n] {
			continue
		}
		if last != 0 && n != last+1 {
			links = append(links, PagerLink{Ellipsis: true})
		}
		links = append(links, PagerLink{Num: n, URL: pageURL(n), Current: n == current})
		last = n
	}
	p.Links = links
	if current > 1 {
		p.PrevURL = pageURL(current - 1)
	}
	if current < totalPages {
		p.NextURL = pageURL(current + 1)
	}
	return p
}
