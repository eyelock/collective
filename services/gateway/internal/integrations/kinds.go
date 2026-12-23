// kinds.go — the read-only credential-kind catalog (ADR-0180 S3).
// The web layer's Credentials add-form needs, per kind: a human label and the
// spine ceiling (spinesForKind) to render capability checkboxes BEFORE a row
// exists. This is the single place that mapping is defined — the web layer
// must never hardcode its own copy of it.
package integrations

import (
	"net/http"

	"github.com/eyelock/collective/libs/httpx"
)

// integrationKindOption is one row of the catalog.
type integrationKindOption struct {
	Kind   string   `json:"kind"`
	Label  string   `json:"label"`
	Spines []string `json:"spines"`
}

// integrationKindCatalog enumerates every credential kind in kind-ceiling
// order matching spinesForKind — kept in sync with it deliberately (a kind
// missing here is a kind the add form can never offer, an easy catch in
// review since both live in this package).
var integrationKindCatalog = []integrationKindOption{
	{Kind: "slack", Label: "Slack", Spines: []string{spineDiscuss}},
	{Kind: "github", Label: "GitHub", Spines: []string{spineDiscuss, spineTasks, spineStore}},
	{Kind: "jira", Label: "Jira", Spines: []string{spineTasks}},
	{Kind: "s3", Label: "S3", Spines: []string{spineStore}},
	{Kind: "email", Label: "Email (SMTP)", Spines: []string{}},
	{Kind: "ical", Label: "iCal feed", Spines: []string{spineSchedule}},
	{Kind: "caldav", Label: "CalDAV", Spines: []string{spineSchedule}},
	{Kind: "anthropic", Label: "Anthropic (BYOK)", Spines: []string{}},
	{Kind: "openai", Label: "OpenAI (BYOK)", Spines: []string{}},
}

// HandleListIntegrationKinds returns the credential-kind catalog. Metadata
// only, no secrets and no per-collective data — any authenticated caller may
// read it, same trust level as the adapter dropdown it replaces.
//
//	@Summary      List credential kinds
//	@Description  Returns the catalog of credential kinds, each with its spine ceiling.
//	@Tags         integrations
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/integration-kinds [get]
func (d *Deps) HandleListIntegrationKinds(w http.ResponseWriter, r *http.Request) {
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"kinds": integrationKindCatalog})
}
