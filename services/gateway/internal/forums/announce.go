// Release-announcement endpoint (ADR-0142).
//
// POST /v1/internal/release-announce
//
//	Authorization: Bearer <RELEASE_ANNOUNCE_TOKEN>
//	{"tag":"v0.5.26","body":"## What's New\n..."}
//
// The handler fans out to every collective whose motd_forum_id is set, posting
// the release notes as a discussion. Auth is a static bearer token checked with
// constant-time compare — no Keycloak, no per-collective credentials. Disabled
// (404) when RELEASE_ANNOUNCE_TOKEN is unset, matching the /version probe pattern.
package forums

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/eyelock/collective/libs/httpx"
)

type announceRequest struct {
	Tag  string `json:"tag"`
	Body string `json:"body"`
}

type announceResponse struct {
	Posted  int `json:"posted"`
	Skipped int `json:"skipped"`
}

func (d *Deps) HandleReleaseAnnounce(w http.ResponseWriter, r *http.Request) {
	if d.ReleaseAnnounceToken == "" {
		http.NotFound(w, r)
		return
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(d.ReleaseAnnounceToken)) != 1 {
		http.NotFound(w, r)
		return
	}

	var req announceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Tag = strings.TrimSpace(req.Tag)
	req.Body = strings.TrimSpace(req.Body)
	if req.Tag == "" || req.Body == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "tag and body are required"})
		return
	}

	targets, err := d.Store.MOTDTargets(r.Context(), d.Channel)
	if err != nil {
		d.Logger.Error("release-announce: MOTDTargets failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "targets query failed"})
		return
	}

	topic := "Release " + req.Tag
	posted, skipped := 0, 0
	for _, t := range targets {
		_, err := d.Discussion.OpenThread(r.Context(), domainOpenThreadRequest(
			t.CollectiveID, t.AdminID, t.ForumID, "Announcements", topic, req.Body,
		))
		if err != nil {
			d.Logger.Warn("release-announce: post failed", "collective", t.CollectiveID, "err", err)
			skipped++
			continue
		}
		posted++
	}

	d.Logger.Info("release-announce complete", "tag", req.Tag, "posted", posted, "skipped", skipped)
	httpx.RespondJSON(w, http.StatusOK, announceResponse{Posted: posted, Skipped: skipped})
}
