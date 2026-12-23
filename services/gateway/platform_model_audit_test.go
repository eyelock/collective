package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/services/gateway/internal/platformmodeladmin"
)

// fakeAuditStore records every RecordPlatformModelAudit call so a handler test
// can assert exactly one audit row was written, with the right actor/action.
type fakeAuditStore struct {
	entries *[]platformmodeladmin.AuditEntry
	err     error
}

func (f fakeAuditStore) RecordPlatformModelAudit(_ context.Context, e platformmodeladmin.AuditEntry) error {
	if f.err != nil {
		return f.err
	}
	if f.entries != nil {
		*f.entries = append(*f.entries, e)
	}
	return nil
}

func (f fakeAuditStore) ListPlatformModelAudit(_ context.Context, _ int) ([]platformmodeladmin.AuditEntry, error) {
	if f.entries == nil {
		return nil, nil
	}
	return *f.entries, nil
}

// auditingModelServer mirrors modelActionServer but also wires an audit store,
// so the catalogue-mutation handlers exercise their ADR-0164 audit write.
func auditingModelServer(store llmDispatchStore, allow bool, rec *[]platformmodeladmin.AuditEntry) *server {
	s := modelActionServer(store, allow)
	s.platformAudit = fakeAuditStore{entries: rec}
	return s
}

func TestRetireLLMModel_WritesAudit(t *testing.T) {
	id := uuid.New()
	var entries []platformmodeladmin.AuditEntry
	s := auditingModelServer(fakeLLMDispatchStore{retiredIDs: map[uuid.UUID]bool{}}, true, &entries)
	rec := httptest.NewRecorder()
	s.handleRetireLLMModel(rec, ctxReq(http.MethodPost, "/x", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Actor != vUsername || e.Action != "retire_model" || e.Target != id.String() {
		t.Errorf("audit = %+v, want actor=%q action=retire_model target=%s", e, vUsername, id)
	}
	if string(e.After) != `{"retired":true}` {
		t.Errorf("after = %s, want {\"retired\":true}", e.After)
	}
}

func TestUnretireLLMModel_WritesAudit(t *testing.T) {
	id := uuid.New()
	var entries []platformmodeladmin.AuditEntry
	s := auditingModelServer(fakeLLMDispatchStore{retiredIDs: map[uuid.UUID]bool{id: true}}, true, &entries)
	rec := httptest.NewRecorder()
	s.handleUnretireLLMModel(rec, ctxReq(http.MethodPost, "/x", "", "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(entries) != 1 || entries[0].Action != "unretire_model" {
		t.Fatalf("audit entries = %+v, want one unretire_model", entries)
	}
}

func TestSetModelReplacement_WritesAudit(t *testing.T) {
	id := uuid.New()
	var entries []platformmodeladmin.AuditEntry
	s := auditingModelServer(fakeLLMDispatchStore{replacementByID: map[uuid.UUID]*uuid.UUID{}}, true, &entries)
	rec := httptest.NewRecorder()
	// Empty replacement clears the pointer — the simplest valid path (no
	// catalogue lookup), still audited.
	s.handleSetModelReplacement(rec, ctxReq(http.MethodPost, "/x", `{"replacement_model_id":""}`, "p-uuid", vSlug, map[string]string{"id": id.String()}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 || entries[0].Action != "set_replacement" {
		t.Fatalf("audit entries = %+v, want one set_replacement", entries)
	}
}

func TestCreateLLMModel_WritesAudit(t *testing.T) {
	var entries []platformmodeladmin.AuditEntry
	s := auditingModelServer(fakeLLMDispatchStore{created: map[string]LLMModel{}}, true, &entries)
	rec := httptest.NewRecorder()
	body := `{"vendor":"anthropic","model":"claude-x","display_name":"Claude X","context_window":200000,"input_per_mtok":1,"output_per_mtok":2}`
	s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/x", body, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 || entries[0].Action != "create_model" || entries[0].Target != "anthropic:claude-x" {
		t.Fatalf("audit entries = %+v, want one create_model for anthropic:claude-x", entries)
	}
}

func TestCreateLLMModel_ConflictWritesNoAudit(t *testing.T) {
	var entries []platformmodeladmin.AuditEntry
	// createExists → the store reports the (vendor,model) already exists (409);
	// a refused mutation must NOT leave an audit record.
	s := auditingModelServer(fakeLLMDispatchStore{createExists: true}, true, &entries)
	rec := httptest.NewRecorder()
	body := `{"vendor":"anthropic","model":"claude-x","display_name":"Claude X","context_window":200000}`
	s.handleCreateLLMModel(rec, ctxReq(http.MethodPost, "/x", body, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if len(entries) != 0 {
		t.Fatalf("audit entries = %d, want 0 (no mutation happened)", len(entries))
	}
}

func TestSetPlatformDefault_WritesAuditWithBeforeAfter(t *testing.T) {
	var entries []platformmodeladmin.AuditEntry
	store := fakeLLMDispatchStore{
		models:       []LLMModel{{Vendor: "anthropic", Model: "claude-sonnet-4-6"}},
		platVendor:   "anthropic",
		platModel:    "claude-haiku-4-5",
		platFound:    true,
		platSetCalls: map[string]string{},
	}
	s := auditingModelServer(store, true, &entries)
	rec := httptest.NewRecorder()
	s.handleSetPlatformLLMDefault(rec, ctxReq(http.MethodPut, "/x", `{"vendor":"anthropic","model":"claude-sonnet-4-6"}`, "p-uuid", vSlug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 || entries[0].Action != "set_platform_default" {
		t.Fatalf("audit entries = %+v, want one set_platform_default", entries)
	}
	// before must capture the prior default, after the new one.
	var before, after map[string]string
	_ = json.Unmarshal(entries[0].Before, &before)
	_ = json.Unmarshal(entries[0].After, &after)
	if before["model"] != "claude-haiku-4-5" || after["model"] != "claude-sonnet-4-6" {
		t.Errorf("before=%v after=%v, want haiku→sonnet", before, after)
	}
}

func TestAuditModelAction_NilStoreIsNoOp(t *testing.T) {
	// A server with no audit store configured must not panic.
	s := &server{logger: discardLogger()}
	s.auditModelAction(context.Background(), "retire_model", "x", nil, nil)
}

func TestAuditModelAction_StoreErrorDoesNotPanic(t *testing.T) {
	// A store write failure is logged, never propagated — the mutation already
	// happened, so the request must not fail on an audit hiccup.
	s := &server{logger: discardLogger(), platformAudit: fakeAuditStore{err: errors.New("boom")}}
	s.auditModelAction(context.Background(), "retire_model", "x", nil, map[string]any{"retired": true})
}
