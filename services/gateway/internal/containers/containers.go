// Package containers serves the container-listing picker: bindable
// containers (Slack channels, GitHub repos, JIRA projects, ...) from an
// already-registered integration instance's live credentials (ADR-0086).
//
// This domain has no store of its own — it reads one integration instance's
// head + credentials from the integrations domain (Tier 2, not yet
// extracted) through a narrow, locally-defined interface; main.go's
// composition root adapts it (ADR-0179 slice 3).
package containers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	ghdiscussions "github.com/eyelock/collective/adapters/github-discussions"
	githubissues "github.com/eyelock/collective/adapters/github-issues"
	jiraadapter "github.com/eyelock/collective/adapters/jira"
	slackadapter "github.com/eyelock/collective/adapters/slack"
	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// ownerScopePartner mirrors integrations' integrationOwnerPartner — a plain
// string tag with no domain logic behind it (same leaf-duplication shape as
// ADR-0179 Stage 0's rowScanner), not worth an interface method.
const ownerScopePartner = "partner"

// IntegrationHead is the narrow integration-instance shape containers needs
// to authorize and dispatch a container listing — not the full row
// (package main, partner_integration_store.go) this mirrors.
type IntegrationHead struct {
	OwnerScope    string
	PartnerID     string
	Kind          string
	EnabledSpines []string
}

// IntegrationCredsResolver is the narrow seam onto the integrations domain:
// the instance's authorization head, its decrypted credentials, and the
// kind/spine → legacy adapter_type mapping (real domain data — the spine
// ceiling table — so it can't be leaf-duplicated the way ownerScopePartner
// was).
type IntegrationCredsResolver interface {
	IntegrationHead(ctx context.Context, collectiveID, integrationID string) (IntegrationHead, bool, error)
	GetPartnerIntegrationCreds(ctx context.Context, integrationID string) (map[string]string, error)
	AdapterTypeForSpine(kind, spine string) (adapterType string, ok bool)
}

// Deps holds exactly the dependencies the containers handler needs.
type Deps struct {
	Integrations IntegrationCredsResolver
	Collectives  collective.Resolver
	Logger       *slog.Logger
}

// HandleIntegrationContainers lists available containers for an integration
// instance (channels, repos, projects, etc.).
//
//	@Summary      List integration containers
//	@Description  Lists bindable containers from the external system (e.g. Slack channels, GitHub repos). Used by the binding picker.
//	@Tags         integrations
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id           path      string  true   "Integration UUID"
//	@Param        name_filter  query     string  false  "Filter containers by name"
//	@Param        visibility   query     string  false  "Filter by visibility (public, private)"
//	@Param        cursor       query     string  false  "Pagination cursor from previous response"
//	@Param        page_size    query     int     false  "Items per page"
//	@Success      200          {object}  map[string]interface{}
//	@Failure      404          {object}  map[string]string
//	@Router       /v1/integrations/{id}/containers [get]
func (d *Deps) HandleIntegrationContainers(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	callerID := authctx.PartnerID(r.Context())
	id := r.PathValue("id")

	// Read-level row guard: a partner-owned instance lists containers only for
	// its owner (anyone else gets the same 404 as a missing row); a
	// collective-owned instance is browsable by ANY member — it backs the
	// binding pickers (names only, never creds).
	if _, err := uuid.Parse(id); err != nil {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "integration not found"})
		return
	}
	head, found, err := d.Integrations.IntegrationHead(r.Context(), collectiveID, id)
	if err != nil {
		d.Logger.Error("integration lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if !found || (head.OwnerScope == ownerScopePartner && head.PartnerID != callerID) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "integration not found"})
		return
	}
	// Which spine the picker is browsing for (a github credential lists
	// different containers per spine — repos for Tasks/Store, repos-then-
	// categories for Discuss). ?spine= narrows explicitly; otherwise the
	// row's first enabled spine, which is correct for the overwhelming
	// majority of credentials that back exactly one spine.
	spine := r.URL.Query().Get("spine")
	if spine == "" && len(head.EnabledSpines) > 0 {
		spine = head.EnabledSpines[0]
	}
	adapterType, ok := d.Integrations.AdapterTypeForSpine(head.Kind, spine)
	if !ok {
		adapterType = head.Kind
	}

	creds, err := d.Integrations.GetPartnerIntegrationCreds(r.Context(), id)
	if err != nil {
		d.Logger.Error("load partner integration creds failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "creds load failed"})
		return
	}

	q := r.URL.Query()
	req := contract.ListContainersRequest{
		CollectiveID: collectiveID,
		NameFilter:   q.Get("name_filter"),
		Visibility:   q.Get("visibility"),
		Cursor:       q.Get("cursor"),
	}
	if ps := q.Get("page_size"); ps != "" {
		if n, err2 := strconv.Atoi(ps); err2 == nil {
			req.PageSize = n
		}
	}

	resp, err := ListContainersForAdapter(r.Context(), adapterType, creds, req)
	if err != nil {
		d.Logger.Error("list partner containers failed", "err", err, "adapter", adapterType)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "list failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"containers":  resp.Containers,
		"next_cursor": resp.NextCursor,
	})
}

// ListContainersForAdapter constructs the right adapter client from stored
// config and calls its ListContainers / channel-list equivalent. Exported —
// the integrations domain (still flat, package main) calls it directly as a
// thin forwarding wrapper (ADR-0179 slice 3: integrations→containers is a
// single ref, listContainersForAdapter, staying a wrapper until integrations
// itself moves).
func ListContainersForAdapter(ctx context.Context, adapterType string, config map[string]string, req contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	switch adapterType {
	case "slack":
		token := config["bot_token"]
		if token == "" {
			return contract.ListContainersResponse{}, fmt.Errorf("slack bot_token not configured")
		}
		client := slackadapter.NewClient(config["api_base"], token, outbound.Client(10*time.Second))
		channels, nextCursor, err := client.ListChannels(ctx, req.NameFilter, req.Cursor, req.PageSize)
		if err != nil {
			return contract.ListContainersResponse{}, err
		}
		out := make([]contract.Container, 0, len(channels))
		for _, ch := range channels {
			vis := "public"
			if ch.IsPrivate {
				vis = "private"
			}
			if req.Visibility != "" && req.Visibility != vis {
				continue
			}
			out = append(out, contract.Container{
				Adapter:    "slack",
				Ref:        ch.ID,
				Name:       ch.Name,
				Visibility: vis,
				Topic:      ch.Topic,
			})
		}
		return contract.ListContainersResponse{Containers: out, NextCursor: nextCursor}, nil

	case "github-issues", "github-repo":
		// A Store credential (github-repo, ADR-0079) probes the same way
		// Issues does — list the repos the token can see under the owner;
		// the repository itself is chosen per store.
		token := config["token"]
		if token == "" {
			return contract.ListContainersResponse{}, fmt.Errorf("github token not configured")
		}
		client := githubissues.NewClient(config["api_base"], token, outbound.Client(15*time.Second))
		adapter := githubissues.NewAdapter(client, config["org"])
		return adapter.ListContainers(ctx, req)

	case "github-discussions":
		token := config["token"]
		if token == "" {
			return contract.ListContainersResponse{}, fmt.Errorf("github token not configured")
		}
		// Two-stage picker: categories are listed PER REPOSITORY, and the
		// instance already stores the owner — the user shouldn't retype what
		// we know. Until the filter names a repo ("owner/repo"), offer the
		// repos the token can see under the stored owner; once a repo is
		// picked, enumerate that repository's discussion categories.
		if !strings.Contains(req.NameFilter, "/") {
			client := githubissues.NewClient(config["api_base"], token, outbound.Client(15*time.Second))
			resp, err := githubissues.NewAdapter(client, config["org"]).ListContainers(ctx, req)
			if err != nil {
				return contract.ListContainersResponse{}, err
			}
			for i := range resp.Containers {
				resp.Containers[i].Adapter = "github-discussions"
			}
			return resp, nil
		}
		adapter := ghdiscussions.NewAdapter(ghdiscussions.NewClient(config["api_base"], token, outbound.Client(15*time.Second)))
		return adapter.ListContainers(ctx, req)

	case "jira":
		// JIRA takes the whole credential map (OAuth refresh token + cloud id).
		adapter := jiraadapter.NewAdapter(jiraadapter.NewClient(config, outbound.Client(15*time.Second)))
		return adapter.ListContainers(ctx, req)

	case "email":
		// Email has no container concept.
		return contract.ListContainersResponse{}, nil

	default:
		return contract.ListContainersResponse{}, fmt.Errorf("unsupported adapter: %s", adapterType)
	}
}
