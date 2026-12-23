package containers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/libs/outbound"
)

func TestListContainersForAdapter_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()

	for name, tc := range map[string]struct {
		adapter, filter string
		creds           map[string]string
	}{
		"slack":                     {"slack", "", map[string]string{"bot_token": "t", "api_base": srv.URL}},
		"github issues":             {"github-issues", "", map[string]string{"token": "t", "org": "o", "api_base": srv.URL}},
		"github discussions repos":  {"github-discussions", "", map[string]string{"token": "t", "org": "o", "api_base": srv.URL}},
		"github discussions topics": {"github-discussions", "o/r", map[string]string{"token": "t", "org": "o", "api_base": srv.URL}},
		"jira":                      {"jira", "", map[string]string{"token": "t", "email": "a@example.com", "site_url": srv.URL}},
	} {
		t.Run(name, func(t *testing.T) {
			hits.Store(0)
			_, err := ListContainersForAdapter(context.Background(), tc.adapter, tc.creds,
				contract.ListContainersRequest{CollectiveID: "c0", NameFilter: tc.filter, PageSize: 1})
			if !errors.Is(err, outbound.ErrRefused) {
				t.Errorf("err = %v, want ErrRefused", err)
			}
			if n := hits.Load(); n != 0 {
				t.Errorf("the internal server got %d requests", n)
			}
		})
	}
}
