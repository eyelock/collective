package integrations

import (
	"os"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

// The fake Slack, GitHub, JIRA and mail servers in these tests listen on
// loopback; the tests of the refusal clear the setting again.
func TestMain(m *testing.M) {
	_ = os.Setenv(outbound.AllowedHostsEnv, "127.0.0.1,localhost")
	os.Exit(m.Run())
}
