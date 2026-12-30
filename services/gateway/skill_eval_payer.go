// Who pays for an eval run a member starts (ADR-0156 §4). The collective's
// setting is read once, when the run starts, and stored on the run. It decides
// whose key pays the vendor and who the cost split bills (ADR-0118).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

const (
	// payerMember: the member who starts the run is billed, and their own key
	// is used first.
	payerMember = "member"
	// payerCollective: the cost is shared evenly, and the member's own key is
	// never used.
	payerCollective = "collective"
)

// evalSettingsStore is the persistence seam for the setting.
type evalSettingsStore interface {
	// EvalPayer returns the collective's setting; payerMember when unset.
	EvalPayer(ctx context.Context, collectiveID string) (string, error)
	SetEvalPayer(ctx context.Context, collectiveID, payer, updatedBy string) error
}

// evalPayer reads the setting for a run that is starting. An error must stop
// the run: assuming payerMember could spend a key the collective meant to spare.
func (s *server) evalPayer(ctx context.Context, collectiveID string) (string, error) {
	if s.evalSettings == nil {
		return payerMember, nil
	}
	return s.evalSettings.EvalPayer(ctx, collectiveID)
}

// evalKeyHolder is the member whose own key may pay a run: nobody when the
// collective pays, so key resolution goes to the collective's key and then the
// platform's (ADR-0119 §3).
func evalKeyHolder(payer, callerID string) string {
	if payer == payerCollective {
		return ""
	}
	return callerID
}

// evalKeyRefusal says why a run can't start for want of a key, or "".
func (s *server) evalKeyRefusal(resolved *resolvedLLM, payer string) string {
	if s.llm.canCall(resolved.Vendor, resolved.APIKey) {
		return ""
	}
	if payer == payerCollective {
		return fmt.Sprintf("The run didn't start. The collective pays for eval runs, and there is no working %s API key for it to use. Your own key is not used. Ask a collective admin to add one.", resolved.Vendor)
	}
	return fmt.Sprintf("The run didn't start. There is no working %s API key for it. Add your own, or ask a collective admin to add one.", resolved.Vendor)
}

type evalSettingsBody struct {
	EvalPayer string `json:"eval_payer"`
}

// handleGetEvalSettings returns who pays for eval runs. Any member may read it.
//
//	@Summary      Get eval settings
//	@Description  Who pays for an eval run a member starts: "member" (default) or "collective".
//	@Tags         evals
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  evalSettingsBody
//	@Router       /v1/evals/settings [get]
func (s *server) handleGetEvalSettings(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	payer, err := s.evalPayer(r.Context(), collectiveID)
	if err != nil {
		s.logger.Error("eval settings read failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "could not read the eval settings"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, evalSettingsBody{EvalPayer: payer})
}

// handlePutEvalSettings changes who pays for eval runs. It spends the
// collective's money, so it takes billing:configure, as Cost policy does.
// Runs already started keep the payer they started with.
//
//	@Summary      Set eval settings
//	@Description  Body {"eval_payer": "member"|"collective"}. Needs billing:configure.
//	@Tags         evals
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        body  body      evalSettingsBody  true  "settings"
//	@Success      200   {object}  evalSettingsBody
//	@Router       /v1/evals/settings [put]
func (s *server) handlePutEvalSettings(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	if s.perms == nil || s.evalSettings == nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "eval settings unavailable"})
		return
	}
	allowed, err := s.perms.HasPermission(r.Context(), authctx.CollectiveSlug(r.Context()), callerID, "billing:configure", "collective", collectiveID)
	if err != nil {
		s.logger.Error("eval settings permission check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return
	}
	if !allowed {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "missing permission: billing:configure"})
		return
	}
	var req evalSettingsBody
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.EvalPayer != payerMember && req.EvalPayer != payerCollective) {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": `eval_payer must be "member" or "collective"`})
		return
	}
	if err := s.evalSettings.SetEvalPayer(r.Context(), collectiveID, req.EvalPayer, callerID); err != nil {
		s.logger.Error("eval settings write failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "could not save the eval settings"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, req)
}
