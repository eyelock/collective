package echo

import "testing"

func TestPgxStore_ImplementsStore(t *testing.T) {
	var _ Store = PgxStore{}
}

func TestDedupWindow_IsTenMinutes(t *testing.T) {
	if DedupWindow.Minutes() != 10 {
		t.Errorf("DedupWindow = %v, want 10m (ADR-0066 §2.8)", DedupWindow)
	}
}
