package httpx

import (
	"net/http/httptest"
	"testing"
)

func TestParseLimitOffset(t *testing.T) {
	cases := []struct {
		name       string
		query      string
		wantLimit  int
		wantOffset int
	}{
		{"defaults", "", 50, 0},
		{"custom limit and offset", "?limit=10&offset=20", 10, 20},
		{"limit capped at 100", "?limit=500", 100, 0},
		{"zero limit ignored, default kept", "?limit=0", 50, 0},
		{"negative offset ignored, default kept", "?offset=-5", 50, 0},
		{"non-numeric values ignored", "?limit=abc&offset=xyz", 50, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/v1/things"+c.query, nil)
			limit, offset := ParseLimitOffset(r)
			if limit != c.wantLimit || offset != c.wantOffset {
				t.Errorf("ParseLimitOffset(%q) = (%d, %d), want (%d, %d)", c.query, limit, offset, c.wantLimit, c.wantOffset)
			}
		})
	}
}
