package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRespondJSON(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   any
		want   string
	}{
		{"object", http.StatusOK, map[string]string{"hello": "world"}, `{"hello":"world"}`},
		{"created with struct", http.StatusCreated, struct {
			ID int `json:"id"`
		}{ID: 7}, `{"id":7}`},
		{"error shape", http.StatusBadRequest, map[string]string{"error": "bad"}, `{"error":"bad"}`},
		{"nil body encodes as null", http.StatusNoContent, nil, `null`},
		{"slice", http.StatusOK, []int{1, 2, 3}, `[1,2,3]`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			RespondJSON(rec, tt.status, tt.body)

			if rec.Code != tt.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.status)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			// Compare canonical JSON (RespondJSON appends a newline via Encoder).
			var got, want any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("response is not valid JSON: %v (%q)", err, rec.Body.String())
			}
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatalf("bad want fixture: %v", err)
			}
			if g, w := mustMarshal(t, got), mustMarshal(t, want); g != w {
				t.Errorf("body = %s, want %s", g, w)
			}
		})
	}
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}
