package dataexport

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// Args is the River job payload.
type Args struct {
	RequestID    string `json:"request_id"`
	CollectiveID string `json:"collective_id"`
	PartnerID    string `json:"partner_id"`
}

// Kind is River's job-type discriminator.
func (Args) Kind() string { return "data_export" }

// Enqueuer is the River enqueue seam (mirrors evalJobEnqueuer).
type Enqueuer interface {
	EnqueueExport(ctx context.Context, args Args) error
}

// Deps holds exactly the dependencies the data-export handlers need.
type Deps struct {
	Store       Store
	Jobs        Enqueuer
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// HandleCreateDataExport queues an export job. The owner is ALWAYS derived
// from the authenticated caller — never a client-supplied id — so a member
// can only ever request their own export.
//
// POST /v1/me/data-export
func (d *Deps) HandleCreateDataExport(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{"error": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id, err := d.Store.Create(r.Context(), collectiveID, callerID)
	if err != nil {
		d.Logger.Error("create data export request failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "create failed"})
		return
	}
	if err := d.Jobs.EnqueueExport(r.Context(), Args{
		RequestID: id, CollectiveID: collectiveID, PartnerID: callerID,
	}); err != nil {
		d.Logger.Error("enqueue data export failed", "err", err, "request_id", id)
		_ = d.Store.MarkFailed(r.Context(), id, "could not queue export job")
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not queue export"})
		return
	}
	httpx.RespondJSON(w, http.StatusAccepted, map[string]string{"id": id, "status": "pending"})
}

// HandleListDataExports lists the caller's own export requests.
//
// GET /v1/me/data-export
func (d *Deps) HandleListDataExports(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{"error": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	reqs, err := d.Store.List(r.Context(), collectiveID, callerID)
	if err != nil {
		d.Logger.Error("list data export requests failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "query failed"})
		return
	}
	if reqs == nil {
		reqs = []Request{}
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"requests": reqs})
}

// HandleDownloadDataExport streams a completed archive. The opaque {token}
// alone is not trusted: ownership is re-verified server-side against the
// authenticated caller on every request (defense in depth, #326) — a 404
// (not 403) on mismatch or expiry so a guess can't distinguish "not yours"
// from "doesn't exist".
//
// GET /v1/me/data-export/{token}/download
func (d *Deps) HandleDownloadDataExport(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{"error": "no caller identity"})
		return
	}
	token := r.PathValue("token")
	archive, ok, err := d.Store.GetForDownload(r.Context(), token, callerID)
	if err != nil {
		d.Logger.Error("data export download lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", archive.Filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(archive.Bytes)
}

// RunDataExport executes one queued export job end to end: gather every
// domain scoped to args.PartnerID (never anything else), zip it, store it,
// mark the row complete (or failed), and notify. Mirrors runSilver's shape
// (skill_silver_worker.go): terminal domain failures still record the job as
// failed rather than leaving it stuck pending; only enqueue/DB infra errors
// propagate for River's bounded retry.
func (d *Deps) RunDataExport(ctx context.Context, args Args) error {
	files := map[string]json.RawMessage{}
	gathers := []struct {
		name string
		fn   func(context.Context, string, string) (json.RawMessage, error)
	}{
		{"interactions.json", d.Store.GatherInteractions},
		{"profile.json", d.Store.GatherProfile},
		{"usage.json", d.Store.GatherUsage},
		{"consents.json", d.Store.GatherConsents},
		{"acl_history.json", d.Store.GatherACLHistory},
	}
	for _, g := range gathers {
		data, err := g.fn(ctx, args.CollectiveID, args.PartnerID)
		if err != nil {
			d.Logger.Error("data export: domain gather failed", "domain", g.name, "request", args.RequestID, "err", err)
			_ = d.Store.MarkFailed(ctx, args.RequestID, "failed gathering "+g.name)
			return nil // terminal — don't retry a query shape that will always fail
		}
		files[g.name] = data
	}

	archive, err := buildExportZip(files)
	if err != nil {
		d.Logger.Error("data export: zip build failed", "request", args.RequestID, "err", err)
		_ = d.Store.MarkFailed(ctx, args.RequestID, "failed building archive")
		return nil
	}

	expiresAt := time.Now().Add(TTL)
	if err := d.Store.MarkCompleted(ctx, args.RequestID, archive, expiresAt); err != nil {
		return err // transient — let River retry the finalise
	}
	if err := d.Store.NotifyExportReady(ctx, args.CollectiveID, args.PartnerID, "Your data export is ready to download."); err != nil {
		d.Logger.Error("data export: notify failed", "request", args.RequestID, "err", err)
		// Non-fatal: the export succeeded; the member can still see it via
		// GET /v1/me/data-export even without the notification.
	}
	d.Logger.Info("data export request processed", "request_id", args.RequestID, "bytes", len(archive))
	return nil
}
