package bindings

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

const namedPI = `"partner_integration_id":"11111111-1111-1111-1111-111111111111"`

func TestCreateBinding_IntegrationRules(t *testing.T) {
	bound := &pgconn.PgError{Code: "23505"}
	cases := []struct {
		name, body, kind string
		storeErr         error
		want             int
		reason           string
	}{
		{"no integration", `{"adapter_type":"slack","external_ref":"C1"}`, "slack", nil, http.StatusBadRequest, "partner_integration_id is required"},
		{"empty integration", `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":""}`, "slack", nil, http.StatusBadRequest, "partner_integration_id is required"},
		{"other kind", `{"adapter_type":"slack","external_ref":"C1",` + namedPI + `}`, "github", nil, http.StatusBadRequest, "does not match adapter_type"},
		{"github issues", `{"adapter_type":"github-issues","external_ref":"a/b/1",` + namedPI + `}`, "github", nil, http.StatusOK, ""},
		{"reference already bound", `{"adapter_type":"slack","external_ref":"C1",` + namedPI + `}`, "slack", bound, http.StatusConflict, "already bound"},
	}
	for _, scope := range []string{"forums", "tickets"} {
		for _, tc := range cases {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				srv := bindingServer(&fakeBindingStore{discCreateID: "b", discCreateErr: tc.storeErr, taskCreateID: "b", taskCreateErr: tc.storeErr})
				srv.setPerms(&fakePerms{allow: true})
				srv.Integrations = &fakeIntegrationStore{ownerPartner: vCaller, ownerKind: tc.kind, ownerFound: true}
				handle := srv.HandleCreateForumBinding
				if scope == "tickets" {
					handle = srv.HandleCreateTaskBinding
				}
				rec := httptest.NewRecorder()
				handle(rec, ctxReq(http.MethodPost, "/v1/"+scope+"/"+vUUID+"/bindings", tc.body, vCaller, vSlug, map[string]string{"id": vUUID}))
				if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.reason) {
					t.Fatalf("status = %d, want %d with %q: %s", rec.Code, tc.want, tc.reason, rec.Body.String())
				}
			})
		}
	}
}
