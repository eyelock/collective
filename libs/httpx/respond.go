// Package httpx holds small, dependency-free HTTP helpers shared across services.
// It must never import a database driver or any service-specific or domain type —
// see ADR-0029.
package httpx

import (
	"encoding/json"
	"net/http"
)

// RespondJSON writes body as JSON with the given status code and the
// application/json content type. It is the single implementation behind each
// service's response helper; an encoding failure is intentionally swallowed
// (the status line is already committed by the time Encode runs).
func RespondJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
