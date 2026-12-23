package pending

import "testing"

// PgxStore's logic is transactional SQL — covered by the existing E2E suite
// against real Postgres (ADR-0036). This asserts the package compiles as its
// own unit and PgxStore satisfies Store, consistent with every other
// extracted internal/ package.
func TestPgxStore_ImplementsStore(t *testing.T) {
	var _ Store = PgxStore{}
}
