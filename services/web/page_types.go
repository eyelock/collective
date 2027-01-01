package main

import "html/template"

// basePage is embedded by every page template data struct.
type basePage struct {
	Title   string
	Me      *session
	Section string
	// UnseenCount drives the top-bar notification bell badge. Zero renders no
	// badge. It is populated centrally in renderStatus (main.go) for every
	// authenticated full-page render via one cheap, best-effort gateway read
	// (s.unseenCount) — a failed read just leaves it 0 and the badge hides.
	UnseenCount int
	// UnseenCountCapped is true when UnseenCount hit the badge ceiling
	// (unseenBadgeCap) and the gateway flagged more unseen rows; the template
	// renders a trailing "+" ("50+") rather than the exact count.
	UnseenCountCapped bool
	// PollSeconds is the collective's live-update cadence (ADR-0141), consumed by
	// the self-polling notification bell. Left 0 on normal page renders — the bell
	// template then defaults to 5s for the first cycle and the badge fragment
	// corrects it to the collective value on the first poll.
	PollSeconds int
	// Flashes are this render's transient user-action messages, surfaced as
	// Basecoat toasts by base.html. Handlers don't set this directly —
	// injectFlashes (main.go) fills it at render time from the page's existing
	// Error / FlashErr / Notice / Flash / Notes fields, so the per-handler
	// conventions keep working unchanged.
	Flashes []Flash
	// HideConcierge suppresses the persistent Concierge drawer for this render.
	// Default false (drawer shows everywhere). Set on focused, concierge-derived
	// pages where the drawer would be redundant/cramping — e.g. the capture
	// form (ADR-0158), which already shows the transcript it was launched from.
	HideConcierge bool
}

// Flash is one transient message rendered as a Basecoat toast. Sticky flashes
// (errors) stay until dismissed; the rest auto-dismiss (Basecoat's default).
type Flash struct {
	Category string // toast category: success | error | warning | info
	Msg      string
	Sticky   bool
}

type WorkspaceOverviewPage struct {
	basePage
	Slug      string
	Workspace map[string]any
	Members   []map[string]any
	Agents    []map[string]any
	Error     string
}

type AgentsListPage struct {
	basePage
	Slug   string
	Agents []map[string]any
	Error  string
}

type AgentDetailPage struct {
	basePage
	Slug    string
	AgentID string
	// CanEval shows the Evals tab: the caller can edit the agent (ADR-0177).
	CanEval    bool
	Agent      map[string]any
	ACLs       []map[string]any
	Effective  []map[string]any
	History    []map[string]any
	Partners   []map[string]any
	Members    []map[string]any
	Safeguards map[string]any
	OwnsAgent  bool
	// CollectiveOwned: the collective owns the agent, so there is no owner to
	// name, question or review.
	CollectiveOwned bool
	// CanPromote gates the owner's Promote affordance (ADR-0109). False when a
	// collective agent of this name already exists — a per-partner template copy
	// (ADR-0095) is already represented at the collective, so it can't be
	// nominated. Default true; the registry is the authoritative guard.
	CanPromote bool
	// PendingNomination is the agent's open nomination (ADR-0109) when one exists,
	// so the Promote tab remembers it's under review instead of re-offering the
	// form. Nil = none pending. Owner-only.
	PendingNomination map[string]any
	// AgentIsPrivate is true when the agent has no open/collective ACL — owner-only
	// (#257). The Promote form then requires an explicit "expose" confirmation so
	// promoting a private agent is a conscious choice, never a stray click.
	AgentIsPrivate bool
	// Tasks assigned to this agent (ADR-0072 Ring 1). Best-effort.
	OwnedTasks []map[string]any
	// Usage rollup scoped to this agent (meter /v1/usage?agent=<id>).
	// Best-effort — a failed read just renders the empty state.
	Usage []map[string]any
	// Models backs the vendor/model edit picker (ADR-0119) — enabled catalogue.
	Models []map[string]any
	// PreferredModelDisplay/Retired/Replacement enrich the raw preferred_model
	// pin (ADR-0152) — display name + retired badge + replacement hint, or the
	// raw string unchanged when the pin has no catalogue match.
	PreferredModelDisplay     string
	PreferredModelRetired     bool
	PreferredModelReplacement string
	// IsScheduleFrontDesk is true when THIS agent currently holds the caller's
	// schedule_grant (ADR-0162 S5) — found missing during the S6 walkthrough:
	// the Designate button gave no feedback, since nothing read the grant back.
	IsScheduleFrontDesk bool
	Notice              string
	Error               string
}

type MembersPage struct {
	basePage
	Slug    string
	Members []map[string]any
	Error   string
}

type NotificationsPage struct {
	basePage
	Notifications []map[string]any
	IncludeSeen   bool
	NextURL       string // non-empty when there are more pages (ADR-0139)
	Error         string
}

type ComingSoonPage struct {
	basePage
	What string
}

type SettingsPage struct {
	basePage
	Slug         string
	Workspace    map[string]any
	Members      []map[string]any
	Routes       []map[string]any // caller's delivery routes — outbound (ADR-0122)
	Identities   []map[string]any // caller's inbound identity links (ADR-0122)
	Carriers     []map[string]any // carrier integration choices for the add-route form
	Integrations []map[string]any // partner's registered integrations (ADR-0070) — non-LLM (LLM keys live on the Models tab)
	// Models tab (ADR-0119): the catalogue + rates, the partner's own default,
	// and their BYOK LLM keys (split out of Integrations).
	Models           []map[string]any
	PartnerDefVendor string
	PartnerDefModel  string
	LLMKeys          []map[string]any
	// ActiveModels/RetiredModels split the full catalogue for the rate-card
	// table + collapsed "Retired models" section (ADR-0152). Read-only here —
	// only the admin console can retire/un-retire/set-replacement.
	ActiveModels       []map[string]any
	RetiredModels      []map[string]any
	DefaultVendorNoKey bool   // axis-cross hint: default runs on a vendor the partner holds no BYOK key for
	ManifestGwURL      string // gateway base for the Slack manifest event Request URL (public if set, else internal dev URL)
	HasPublicGwURL     bool   // true when GATEWAY_PUBLIC_URL is configured (the manifest URL is internet-reachable)
	WebhookBase        string // gateway public base URL for inbound webhook URLs
	CollectiveSlug     string // the ?collective_id=<slug> for inbound webhook URLs
	Tab                string // initial tab from ?tab= query param
	Error              string
	Flash              string
	// Skills (ADR-0138): the Partner's default runtime mode for new skills, and
	// whether this collective permits Native (so the option can be hidden).
	SkillsDefaultMode string
	SkillsNativeAllow bool
}

// SpinesPage backs the workspace "Spines" page (ADR-0180). The Credentials tab
// is the full CRUD surface (S3); Discuss/Tasks/Schedule (S4) are read-only
// views of which credentials can back that spine — those three have no
// aggregate binding-list endpoint to build a real form against (Discuss/Tasks
// bindings are scoped per-forum/per-ticket; Schedule has no binding object at
// all, the credential IS the connection) — so they link out to where binding
// actually happens instead. Store (S4) gets a real create form: store rows
// carry their credential directly, no separate binding step, so it reuses the
// existing /workspace/stores backend wholesale.
type SpinesPage struct {
	basePage
	Slug string
	// FlashErr is why the last change was refused, shown above the tabs.
	FlashErr string
	// Integrations is the caller's own credential rows (unified /v1/integrations,
	// filtered to owner_scope=partner) — named Credentials in the template dict,
	// same underlying rows the old Integrations tab showed.
	Integrations []map[string]any
	// KindOptions is the credential-kind catalog (/v1/integration-kinds): label
	// and spine ceiling per kind.
	KindOptions []map[string]any
	// DiscussCredentials/TasksCredentials/ScheduleCredentials are Integrations
	// filtered to rows with that spine enabled (filterBySpine) — the read-only
	// "which of your credentials can back this" view on those three tabs.
	DiscussCredentials  []map[string]any
	TasksCredentials    []map[string]any
	ScheduleCredentials []map[string]any
	// Stores is the caller's existing Store-spine rows, shown above the create
	// form (same list stores.html renders).
	Stores []map[string]any
	// StoreGithubIntegrations/StoreS3Integrations are credentials strictly
	// filtered to (kind, Store-enabled) — the Store tab's create-form pickers.
	// StoreIntegrationRepos is githubRepoOptions' embedded per-integration repo
	// list, parallel to StoreGithubIntegrations (same client-side repopulation
	// pattern as stores.html).
	StoreGithubIntegrations []NameOption
	StoreS3Integrations     []NameOption
	StoreIntegrationRepos   template.JS
	WorkspaceID             string
	Error                   string
}

type PluginListPage struct {
	basePage
	Slug    string
	Plugins []map[string]any
	Error   string
}

type PluginDetailPage struct {
	basePage
	Slug     string
	PluginID string
	Plugin   map[string]any
	Agents   []map[string]any
	Skills   []map[string]any
	// AgentSkills are the read-only, agent-contributed skills that ship in the
	// bundle (edited on the agent, not here). Skills above is the editable extra layer.
	AgentSkills []map[string]any
	GitURL      string
	ZipURL      string
	PatURL      string
	Notice      string
	Error       string
}

// SkillImportPage is the "import a skill from git" form (ADR-0152, S8b slice 1).
type SkillImportPage struct {
	basePage
	Slug      string
	SourceURL string
	SourceRef string
	SkillPath string
	Error     string
}

type SkillEditorPage struct {
	basePage
	Slug      string
	PluginID  string
	SkillID   string
	Skill     map[string]any
	Error     string
	AutoCheck bool // ADR-0133 "auto-check as I type" toggle initial state (default ON)
	// Imported / Reimported drive a one-shot success flash right after landing
	// here from the import/re-import redirect (ADR-0152 honesty amendment) —
	// query-param triggered, gone on a plain refresh.
	Imported   bool
	Reimported bool
	// Checked flags a just-completed on-demand update check (ADR-0181 §Slice 2)
	// — the drift result itself renders from Skill's import.drift fields.
	Checked bool
	// Promoted flags a reimport that took the zero-downtime shadow-scan
	// promotion path (ADR-0181 §Slice 3) rather than a full re-quarantine.
	Promoted bool
	// Runtime mode (ADR-0138): the Partner default a new skill inherits, and
	// whether this collective permits Native (so the editor can hide the option
	// where it's forbidden). The Native toggle itself ships DISABLED in S2a.
	DefaultRuntimeMode string
	NativeAllowed      bool
	// Evals + Silver (ADR-0140). EvalsJSON is the pretty-printed authored suite for
	// the editor textarea ("" when none); HasEvals gates the Run Silver button.
	// SilverThresholdPct / CollectiveFloorPct are whole-number percentages for the
	// button copy; MinCases is the collective minimum (0 = none); CaseCount drives
	// the cost estimate.
	EvalsJSON          string
	HasEvals           bool
	SilverThresholdPct int
	CollectiveFloorPct int
	MinCases           int
	CaseCount          int
	ActiveRunID        string // non-empty when a run is in flight; drives auto-poll on page load
	// Security shield (ADR-0145, S6) — a separate axis from grade, never derived
	// from the same row. ShieldStatus is the most recent TERMINAL scan's status
	// ("" = never scanned); ActiveSecurityScanID is non-empty while a scan is
	// in flight and drives auto-poll on page load, same pattern as ActiveRunID.
	ShieldStatus         string
	ShieldSeverity       string
	ActiveSecurityScanID string
	// Gold — continuous regression + drift alerting (ADR-0152, S7). GoldLocked
	// mirrors the panel's own gate (no passing Silver row yet) so the page can
	// render the locked state without a round trip. GoldTargets is nil when
	// unenrolled.
	GoldLocked        bool
	GoldEnrolled      bool
	GoldPaused        bool
	GoldCadenceDays   int
	GoldSpendCapCents int
	GoldCanRaise      bool
	GoldTargets       []map[string]any
	// GoldModels is the catalogue (ADR-0119) the enroll/add-target pickers
	// choose from — never a free-text vendor/model field (a raw string a
	// Partner could mistype into an unresolvable pin).
	GoldModels []map[string]any
	// Grade/shield staleness (ADR-0151 §1/§3) — read straight off the skill
	// detail response's `lifecycle` field, no extra round trip. A stale badge
	// is still shown (never hidden/downgraded); these just drive the banner.
	GradeStale       bool
	GradeStaleReason string
	ShieldStale      bool
	// Notice is an informational banner above the editor (ADR-0158, S5): set when
	// a capture-from-use "append" draft was pre-loaded into the body textarea
	// unsaved, so the Partner knows to review and Save. Empty on every other render.
	Notice string
	// Flash / FlashErr report a make-live result after its redirect.
	Flash    string
	FlashErr string
	// Versions (ADR-0186). The editor holds the working copy; agents run the
	// live version. Unpublished: the working copy differs from live. DraftSeq
	// is the version frozen from it by an eval or scan (0 = edits not yet
	// tested), DraftGrade/DraftShield what that content has earned. CanPublish:
	// the caller holds skill:publish. Versions / LiveHistory back the Activity tab.
	LiveSeq     int
	Unpublished bool
	DraftSeq    int
	DraftGrade  string
	DraftShield string
	CanPublish  bool
	Versions    []map[string]any
	LiveHistory []map[string]any
}

// CapturePage backs the capture-from-use form (ADR-0158, S5): turn the current
// concierge transcript into a new skill, or an addendum to an existing one.
type CapturePage struct {
	basePage
	// Transcript is assembled server-side from the session's concierge turns
	// (the same source the drawer renders), shown read-only and carried in a
	// hidden field so the POST bills against exactly what the Partner saw.
	Transcript string
	// Workspaces the Partner can write skills into: [{slug,name}]. Empty slice
	// means no eligible workspace (the form explains rather than dead-ends).
	Workspaces []captureWorkspace
	// Skills backs the dependent "append" picker for a chosen workspace:
	// [{id,name}]. Populated by the fragment endpoint, not the initial render.
	Skills []captureSkill
	Slug   string // the workspace the fragment was rendered for
	Error  string
}

type captureWorkspace struct{ Slug, Name string }
type captureSkill struct{ ID, Name string }

type TokenListPage struct {
	basePage
	Slug     string
	Tokens   []map[string]any
	NewToken string
	Error    string
}
