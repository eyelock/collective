package integrations

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestListIntegrationKinds_MatchesSpinesForKindCeiling(t *testing.T) {
	// The catalog is a second copy of spinesForKind by construction — guard
	// against the two drifting apart as new kinds are added to one but not
	// the other.
	if len(integrationKindCatalog) != len(spinesForKind) {
		t.Fatalf("catalog has %d kinds, spinesForKind has %d — kept out of sync", len(integrationKindCatalog), len(spinesForKind))
	}
	for _, opt := range integrationKindCatalog {
		ceiling, ok := spinesForKind[opt.Kind]
		if !ok {
			t.Errorf("catalog kind %q has no entry in spinesForKind", opt.Kind)
			continue
		}
		if !reflect.DeepEqual(opt.Spines, ceiling) {
			t.Errorf("catalog kind %q spines = %v, spinesForKind = %v", opt.Kind, opt.Spines, ceiling)
		}
	}
}

func TestHandleListIntegrationKinds_ReturnsCatalog(t *testing.T) {
	d := &Deps{Logger: discardLogger()}
	rec := httptest.NewRecorder()
	d.HandleListIntegrationKinds(rec, httptest.NewRequest(http.MethodGet, "/v1/integration-kinds", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Kinds []integrationKindOption `json:"kinds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad body: %v: %s", err, rec.Body.String())
	}
	if len(out.Kinds) != len(integrationKindCatalog) {
		t.Fatalf("got %d kinds, want %d", len(out.Kinds), len(integrationKindCatalog))
	}
}
