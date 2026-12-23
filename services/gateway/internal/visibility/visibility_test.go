package visibility

import "testing"

func TestClient_ImplementsChecker(t *testing.T) {
	var _ Checker = (*Client)(nil)
}
