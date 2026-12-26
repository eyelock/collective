package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// LLMConfigResponse is the concierge's per-collective LLM resolution (ADR-0119).
// Config only — NO secret. The concierge holds its own per-vendor platform keys;
// a decrypted key must never transit this hop (any partner JWT can reach it).
type LLMConfigResponse struct {
	Vendor    string `json:"vendor"`
	Model     string `json:"model"`
	KeySource string `json:"key_source"`
}

// handleLLMConfig resolves the (vendor, model) the concierge should run for a
// collective's discovery turns: the collective default → platform default
// (ADR-0119 §3 axis 1, no agent — discovery isn't per-agent). key_source is
// always platform: the concierge pays with the platform per-vendor env key
// (its spend is collective-borne, ADR-0117 §5), not a BYOK key it can't decrypt.
//
//	@Summary      Resolve concierge LLM config
//	@Description  Returns the (vendor, model) the concierge should use for the caller's collective. No secret.
//	@Tags         metering
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  LLMConfigResponse
//	@Router       /v1/llm/config [get]
func (s *server) handleLLMConfig(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	var collVendor, collModel string
	if s.llmDispatch != nil {
		v, m, found, err := s.llmDispatch.CollectiveLLMDefault(r.Context(), collectiveID)
		if err != nil {
			s.logger.Error("llm-config: collective default lookup failed", "err", err, "collective", collectiveID)
		} else if found {
			collVendor, collModel = v, m
		}
	}
	// Discovery has no agent, so no agent pin and no partner tier — collective
	// default → platform DB default (ADR-0151) → env-var floor.
	platVendor, platModel := s.platformFloor(r.Context())
	vendor, model, _ := resolveModelVendor(registryAgent{}, "", "", collVendor, collModel, platVendor, platModel, "", "")
	httpx.RespondJSON(w, http.StatusOK, LLMConfigResponse{Vendor: vendor, Model: model, KeySource: keySourcePlatform})
}

// handleListLLMModels returns the enabled catalogue rows (ADR-0119 §2) — the
// source for the web vendor/model pickers (display_name, never raw strings).
// Any member may read it; selection is gated where the choice is persisted.
//
//	@Summary      List selectable LLM models
//	@Tags         metering
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/llm/models [get]
func (s *server) handleListLLMModels(w http.ResponseWriter, r *http.Request) {
	models := []LLMModel{}
	includeRetired := r.URL.Query().Get("all") == "true"
	if s.llmDispatch != nil {
		got, err := s.llmDispatch.ListLLMModels(r.Context(), ListLLMModelsOptions{IncludeRetired: includeRetired, IncludeEmbeddings: includeRetired})
		if err != nil {
			s.logger.Error("list llm models failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "list failed"})
			return
		}
		models = got
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"models": models})
}

// handleGetCollectiveLLMDefault returns the caller collective's default
// (vendor, model) — the middle resolution tier. Empty strings = no default set.
func (s *server) handleGetCollectiveLLMDefault(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	vendor, model := "", ""
	if s.llmDispatch != nil {
		v, m, found, err := s.llmDispatch.CollectiveLLMDefault(r.Context(), collectiveID)
		if err != nil {
			s.logger.Error("get collective llm default failed", "err", err)
		} else if found {
			vendor, model = v, m
		}
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"vendor": vendor, "model": model})
}

// handleSetCollectiveLLMDefault upserts the collective default (ADR-0119 §3).
// Gated by integration:manage — the collective-admin LLM settings permission.
// A non-empty (vendor, model) must be in the enabled catalogue (pick-from-
// enabled); empty clears the default (inherit the platform default).
func (s *server) handleSetCollectiveLLMDefault(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	if !s.requireIntegrationManage(w, r, collectiveID, callerID, "missing permission: integration:manage") {
		return
	}
	var req struct {
		Vendor string `json:"vendor"`
		Model  string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON body"})
		return
	}
	req.Vendor = strings.TrimSpace(req.Vendor)
	req.Model = strings.TrimSpace(req.Model)
	if req.Vendor != "" || req.Model != "" {
		models := []LLMModel{}
		if s.llmDispatch != nil {
			got, err := s.llmDispatch.ListLLMModels(r.Context(), ListLLMModelsOptions{})
			if err != nil {
				s.logger.Error("set collective default: catalogue read failed", "err", err)
				httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "catalogue read failed"})
				return
			}
			models = got
		}
		if !modelEnabled(models, req.Vendor, req.Model) {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "model is not in the enabled catalogue"})
			return
		}
	}
	if err := s.llmDispatch.SetCollectiveLLMDefault(r.Context(), collectiveID, req.Vendor, req.Model, callerID); err != nil {
		s.logger.Error("set collective llm default failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "vendor": req.Vendor, "model": req.Model})
}

// handleGetPartnerLLMDefault returns the caller partner's own default (vendor,
// model) — the tier between an agent pin and the collective default. Empty = none.
func (s *server) handleGetPartnerLLMDefault(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	vendor, model := "", ""
	if s.llmDispatch != nil {
		v, m, found, err := s.llmDispatch.PartnerLLMDefault(r.Context(), callerID)
		if err != nil {
			s.logger.Error("get partner llm default failed", "err", err)
		} else if found {
			vendor, model = v, m
		}
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"vendor": vendor, "model": model})
}

// handleSetPartnerLLMDefault upserts the caller partner's own default. No admin
// gate — a partner owns their default. A non-empty (vendor, model) must be in
// the enabled catalogue; empty clears it (inherit the collective default).
func (s *server) handleSetPartnerLLMDefault(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	var req struct {
		Vendor string `json:"vendor"`
		Model  string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON body"})
		return
	}
	req.Vendor = strings.TrimSpace(req.Vendor)
	req.Model = strings.TrimSpace(req.Model)
	if req.Vendor != "" || req.Model != "" {
		models := []LLMModel{}
		if s.llmDispatch != nil {
			got, err := s.llmDispatch.ListLLMModels(r.Context(), ListLLMModelsOptions{})
			if err != nil {
				s.logger.Error("set partner default: catalogue read failed", "err", err)
				httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "catalogue read failed"})
				return
			}
			models = got
		}
		if !modelEnabled(models, req.Vendor, req.Model) {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "model is not in the enabled catalogue"})
			return
		}
	}
	if err := s.llmDispatch.SetPartnerLLMDefault(r.Context(), callerID, req.Vendor, req.Model); err != nil {
		s.logger.Error("set partner llm default failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "vendor": req.Vendor, "model": req.Model})
}

// handleGetPlatformLLMDefault returns the platform-wide default (vendor,
// model) — the ADR-0151 tier between the collective default and the gateway's
// env-var floor. Empty = none flagged (the env var is used). Any authenticated
// member may read it, same low-sensitivity read as the other default endpoints.
func (s *server) handleGetPlatformLLMDefault(w http.ResponseWriter, r *http.Request) {
	vendor, model := "", ""
	if s.llmDispatch != nil {
		v, m, found, err := s.llmDispatch.PlatformLLMDefault(r.Context())
		if err != nil {
			s.logger.Error("get platform llm default failed", "err", err)
		} else if found {
			vendor, model = v, m
		}
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"vendor": vendor, "model": model})
}

// handleSetPlatformLLMDefault upserts the platform-wide default (ADR-0151).
// Gated by platform model admin (ADR-0150) — the same role that manages the
// catalogue. A non-empty (vendor, model) must be in the enabled catalogue;
// empty clears it (fall back to the env-var floor).
func (s *server) handleSetPlatformLLMDefault(w http.ResponseWriter, r *http.Request) {
	if !s.requirePlatformModelAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	var req struct {
		Vendor string `json:"vendor"`
		Model  string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON body"})
		return
	}
	req.Vendor = strings.TrimSpace(req.Vendor)
	req.Model = strings.TrimSpace(req.Model)
	if req.Vendor != "" || req.Model != "" {
		models := []LLMModel{}
		if s.llmDispatch != nil {
			got, err := s.llmDispatch.ListLLMModels(r.Context(), ListLLMModelsOptions{})
			if err != nil {
				s.logger.Error("set platform default: catalogue read failed", "err", err)
				httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "catalogue read failed"})
				return
			}
			models = got
		}
		if !modelEnabled(models, req.Vendor, req.Model) {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "model is not in the enabled catalogue"})
			return
		}
	}
	// Snapshot the prior default for the audit before-state (best-effort — a
	// read hiccup must not block the write; the record still captures who/what).
	prevVendor, prevModel, _, _ := s.llmDispatch.PlatformLLMDefault(r.Context())
	if err := s.llmDispatch.SetPlatformLLMDefault(r.Context(), req.Vendor, req.Model); err != nil {
		s.logger.Error("set platform llm default failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	s.auditModelAction(r.Context(), "set_platform_default", req.Vendor+":"+req.Model,
		map[string]any{"vendor": prevVendor, "model": prevModel},
		map[string]any{"vendor": req.Vendor, "model": req.Model})
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "vendor": req.Vendor, "model": req.Model})
}

// modelEnabled reports whether (vendor, model) is in the enabled catalogue.
func modelEnabled(models []LLMModel, vendor, model string) bool {
	for _, m := range models {
		if m.Vendor == vendor && m.Model == model {
			return true
		}
	}
	return false
}

// findLLMModelByID returns the catalogue row with the given id, if any.
func findLLMModelByID(models []LLMModel, id uuid.UUID) (LLMModel, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return LLMModel{}, false
}

// handleCreateLLMModel adds a brand-new catalogue model, gated by the
// platform model-admin role (ADR-0150) — the same gate as retire/replace,
// since adding is the mirror-image platform-wide catalogue mutation. The
// catalogue row and its initial price-book rate are created together in one
// transaction. A request that gives no rate at all adds the model with no price
// (ADR-0119 §2 amendment); a rate of 0 is a price. Returns 409 if (vendor, model)
// already exists — creating is a distinct action from repricing an existing
// model (that stays migration-driven, ADR-0149's own skill documents why:
// historical usage must never be re-priced against a mutated rate).
//
//	@Summary      Add a new LLM catalogue model
//	@Tags         metering
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/llm/models [post]
func (s *server) handleCreateLLMModel(w http.ResponseWriter, r *http.Request) {
	if !s.requirePlatformModelAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	var req struct {
		Vendor            string   `json:"vendor"`
		Model             string   `json:"model"`
		DisplayName       string   `json:"display_name"`
		SupportsTools     bool     `json:"supports_tools"`
		ContextWindow     int      `json:"context_window"`
		InputPerMTok      *float64 `json:"input_per_mtok"`
		OutputPerMTok     *float64 `json:"output_per_mtok"`
		CacheWritePerMTok *float64 `json:"cache_write_per_mtok"`
		CacheReadPerMTok  *float64 `json:"cache_read_per_mtok"`
		Currency          string   `json:"currency"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON body"})
		return
	}
	req.Vendor = strings.TrimSpace(req.Vendor)
	req.Model = strings.TrimSpace(req.Model)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.Vendor == "" || req.Model == "" || req.DisplayName == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "vendor, model, and display name are required"})
		return
	}
	if req.ContextWindow <= 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "context window must be positive"})
		return
	}
	var priced bool
	var rates [4]float64
	for i, rate := range []*float64{req.InputPerMTok, req.OutputPerMTok, req.CacheWritePerMTok, req.CacheReadPerMTok} {
		if rate == nil {
			continue
		}
		if *rate < 0 {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "rates cannot be negative"})
			return
		}
		priced, rates[i] = true, *rate
	}
	// A price needs both directions: with one left out, its tokens would cost
	// 0, which reads as free.
	if priced && (req.InputPerMTok == nil || req.OutputPerMTok == nil) {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "give both the input and output rates, or no rates for a model with no price"})
		return
	}
	created, err := s.llmDispatch.CreateLLMModel(r.Context(), LLMModel{
		Vendor:            req.Vendor,
		Model:             req.Model,
		DisplayName:       req.DisplayName,
		SupportsTools:     req.SupportsTools,
		ContextWindow:     req.ContextWindow,
		Priced:            priced,
		InputPerMTok:      rates[0],
		OutputPerMTok:     rates[1],
		CacheWritePerMTok: rates[2],
		CacheReadPerMTok:  rates[3],
		Currency:          req.Currency,
	})
	if err != nil {
		s.logger.Error("create llm model failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "create failed"})
		return
	}
	if !created {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "that vendor/model already exists in the catalogue"})
		return
	}
	s.auditModelAction(r.Context(), "create_model", req.Vendor+":"+req.Model, nil, map[string]any{
		"vendor": req.Vendor, "model": req.Model, "display_name": req.DisplayName,
		"context_window": req.ContextWindow, "supports_tools": req.SupportsTools,
	})
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleRetireLLMModel marks a catalogue model retired (ADR-0149) — a
// platform-wide action gated by the platform model-admin role (ADR-0150),
// not any single collective's integration:manage. Retiring only hides the
// model from future picker option lists; it does not touch any existing pin
// or replacement pointer.
func (s *server) handleRetireLLMModel(w http.ResponseWriter, r *http.Request) {
	if !s.requirePlatformModelAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid model id"})
		return
	}
	if inUse, err := s.llmDispatch.EmbeddingModelInUse(r.Context(), id); err != nil {
		s.logger.Error("retire llm model: index-use check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "retire failed"})
		return
	} else if inUse {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "an embedding index uses this model; re-embed the index with another model first"})
		return
	}
	if err := s.llmDispatch.SetModelRetired(r.Context(), id); err != nil {
		s.logger.Error("retire llm model failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "retire failed"})
		return
	}
	s.auditModelAction(r.Context(), "retire_model", id.String(), map[string]any{"retired": false}, map[string]any{"retired": true})
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleUnretireLLMModel clears a catalogue model's retired state (ADR-0149),
// gated by the platform model-admin role (ADR-0150). Reversible — a stored
// replacement pointer, if any, is left untouched.
func (s *server) handleUnretireLLMModel(w http.ResponseWriter, r *http.Request) {
	if !s.requirePlatformModelAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid model id"})
		return
	}
	if err := s.llmDispatch.SetModelUnretired(r.Context(), id); err != nil {
		s.logger.Error("unretire llm model failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "unretire failed"})
		return
	}
	s.auditModelAction(r.Context(), "unretire_model", id.String(), map[string]any{"retired": true}, map[string]any{"retired": false})
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleSetModelReplacement sets or clears (empty id) a catalogue model's
// replacement pointer (ADR-0149), gated by the platform model-admin role
// (ADR-0150). Usable on an active or retired row — a successor can be
// pre-declared before the model is actually retired. A non-empty replacement
// must exist, must not itself be retired (no chaining to a dead end), and
// must not equal the model being edited.
func (s *server) handleSetModelReplacement(w http.ResponseWriter, r *http.Request) {
	if !s.requirePlatformModelAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid model id"})
		return
	}
	var req struct {
		ReplacementModelID string `json:"replacement_model_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON body"})
		return
	}
	req.ReplacementModelID = strings.TrimSpace(req.ReplacementModelID)
	var replacementID *uuid.UUID
	if req.ReplacementModelID != "" {
		rid, err := uuid.Parse(req.ReplacementModelID)
		if err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid replacement model id"})
			return
		}
		if rid == id {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "a model cannot replace itself"})
			return
		}
		models, err := s.llmDispatch.ListLLMModels(r.Context(), ListLLMModelsOptions{IncludeRetired: true})
		if err != nil {
			s.logger.Error("set model replacement: catalogue read failed", "err", err)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "catalogue read failed"})
			return
		}
		replacement, ok := findLLMModelByID(models, rid)
		if !ok {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "replacement model not found"})
			return
		}
		if replacement.Retired {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "replacement model is itself retired"})
			return
		}
		replacementID = &rid
	}
	if err := s.llmDispatch.SetModelReplacement(r.Context(), id, replacementID); err != nil {
		s.logger.Error("set model replacement failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	s.auditModelAction(r.Context(), "set_replacement", id.String(), nil, map[string]any{"replacement_model_id": req.ReplacementModelID})
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleLookupLLMModel resolves one (vendor, model) pair to its catalogue
// row regardless of enabled/retired state (ADR-0149) — backs the raw-text
// pin displays (agent detail, builder review) that must degrade gracefully
// on a miss rather than error, since preferred_model is free text with no FK.
// Any authenticated member may call it — same low-sensitivity read as the
// catalogue list.
//
//	@Summary      Look up one LLM model by vendor+model
//	@Tags         metering
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/llm/models/lookup [get]
func (s *server) handleLookupLLMModel(w http.ResponseWriter, r *http.Request) {
	vendor := strings.TrimSpace(r.URL.Query().Get("vendor"))
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	if vendor == "" || model == "" || s.llmDispatch == nil {
		httpx.RespondJSON(w, http.StatusOK, map[string]any{"found": false})
		return
	}
	m, found, err := s.llmDispatch.GetLLMModelByVendorModel(r.Context(), vendor, model)
	if err != nil {
		s.logger.Error("lookup llm model failed", "err", err)
		httpx.RespondJSON(w, http.StatusOK, map[string]any{"found": false})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusOK, map[string]any{"found": false})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"found": true, "model": m})
}
