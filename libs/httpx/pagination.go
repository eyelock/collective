package httpx

import (
	"net/http"
	"net/url"
	"strconv"
)

// SetNextLink advertises the next page of a list response with an RFC 8288
// Link header (ADR-0139):
//
//	Link: </v1/things?limit=50&after=…>; rel="next"
//
// Its presence is the only "has more" signal — callers omit it on the last
// page, so absence means the list is exhausted. path is the endpoint path and
// query carries the cursor plus the echoed sort/filter for the next page. The
// resulting URL is opaque to clients (offset or keyset is the server's choice);
// svcclient.NextLink reads it back.
func SetNextLink(w http.ResponseWriter, path string, query url.Values) {
	u := url.URL{Path: path, RawQuery: query.Encode()}
	w.Header().Add("Link", "<"+u.String()+`>; rel="next"`)
}

// SetTotalCount emits an X-Total-Count header (ADR-0139 §6) for bounded
// offset-paginated endpoints where COUNT(*) is cheap. Omit on keyset firehoses
// and large open-ended sets where a count is expensive or meaningless.
func SetTotalCount(w http.ResponseWriter, n int) {
	w.Header().Set("X-Total-Count", strconv.Itoa(n))
}

// ParseLimitOffset reads ?limit= and ?offset= from the request, applying
// defaults (50) and a hard cap (100).
func ParseLimitOffset(r *http.Request) (limit, offset int) {
	limit = 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	return
}
