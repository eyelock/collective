package collective

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return f.id, f.err }

func TestCallerUUID_ReturnsResolvedID(t *testing.T) {
	rec := httptest.NewRecorder()
	id := CallerUUID(context.Background(), rec, fakeResolver{id: "c-uuid"}, "c0")
	if id != "c-uuid" {
		t.Errorf("CallerUUID = %q, want c-uuid", id)
	}
	if rec.Code != 0 && rec.Code != http.StatusOK {
		t.Errorf("unexpected response written on success: %d", rec.Code)
	}
}

func TestCallerUUID_DeniesOnResolveError(t *testing.T) {
	rec := httptest.NewRecorder()
	id := CallerUUID(context.Background(), rec, fakeResolver{err: errors.New("unknown collective")}, "bogus")
	if id != "" {
		t.Errorf("CallerUUID = %q, want empty on error", id)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestCache_ImplementsResolver(t *testing.T) {
	var _ Resolver = (*Cache)(nil)
}
