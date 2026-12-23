// Version — token-gated deployed-release probe for ops.
//
//	GET /version?token=<VERSION_PROBE_TOKEN> → { "version", "commit", "branch" }
//
// Lets an external check read the running build without box shell access. It is
// disabled unless VERSION_PROBE_TOKEN is set, and a missing/wrong token returns
// the same 404 as a non-existent route so a casual browser learns nothing about
// the endpoint — never 401, which would confirm it exists.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
)

type versionInfo struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Branch  string `json:"branch"`
}

func (s *server) handleVersion(w http.ResponseWriter, r *http.Request) {
	// No token configured ⇒ the probe is off and invisible.
	if s.versionProbeToken == "" {
		http.NotFound(w, r)
		return
	}
	got := r.URL.Query().Get("token")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.versionProbeToken)) != 1 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(versionInfo{
		Version: s.version,
		Commit:  s.commit,
		Branch:  s.branch,
	})
}
