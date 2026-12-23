package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRecentErrorsScopedToCaller(t *testing.T) {
	const caller = "00000000-0000-0000-0000-000000000001" // distAPIReq's identity
	const other = "00000000-0000-0000-0000-000000000002"

	cases := []struct {
		name       string
		target     string
		resolveErr error
		queryErr   error
		status     int
	}{
		{"own errors", "/v1/errors/recent", nil, nil, http.StatusOK},
		{"another partner in the query is ignored", "/v1/errors/recent?partner=" + other, nil, nil, http.StatusOK},
		{"unknown collective", "/v1/errors/recent", errors.New("unknown"), nil, http.StatusBadRequest},
		{"query failed", "/v1/errors/recent", nil, errors.New("db down"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var asked string
			h := recentErrorsHandler(fakeResolver{id: "cid", err: c.resolveErr},
				func(_ context.Context, _, partnerID string) ([]recentErrorRow, error) {
					asked = partnerID
					return []recentErrorRow{}, c.queryErr
				}, discardLogger())
			req := httptest.NewRequest(http.MethodGet, c.target, nil).WithContext(distAPIReq().Context())
			rec := httptest.NewRecorder()
			h(rec, req)
			if rec.Code != c.status {
				t.Errorf("code = %d, want %d", rec.Code, c.status)
			}
			if c.resolveErr == nil && asked != caller {
				t.Errorf("queried partner %q, want the caller %q", asked, caller)
			}
		})
	}
}
