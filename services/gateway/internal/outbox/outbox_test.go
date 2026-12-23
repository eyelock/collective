package outbox

import "testing"

// PgxStore's only logic is a literal INSERT — covered by the existing E2E
// suite against real Postgres. This file exists to assert the package
// compiles as its own unit (Store is satisfiable, PgxStore implements it),
// consistent with every other extracted internal/ package.
func TestPgxStore_ImplementsStore(t *testing.T) {
	var _ Store = PgxStore{}
}
