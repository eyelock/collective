// types.go — scenario YAML types for the demo-seed builder.
package main

// Scenario is the root of the declarative demo scenario loaded from scenario.yaml.
type Scenario struct {
	Services Services `yaml:"services"`

	CollectiveID   string `yaml:"collective_id"`
	CollectiveSlug string `yaml:"collective_slug"`

	Partners      []PartnerCred  `yaml:"partners"`
	MintAssocs    []MintAssoc    `yaml:"mint_associates"`
	MintForums    []MintForum    `yaml:"mint_forums"`
	Contacts      []ContactSpec  `yaml:"contacts"`
	Agents        []AgentSpec    `yaml:"agents"`
	Plugins       []PluginSpec   `yaml:"plugins"`
	Skills        []SkillSpec    `yaml:"skills"`
	Projects      []ProjectSpec  `yaml:"projects"`
	Tasks         []TaskSpec     `yaml:"tasks"`
	Reviews       []ReviewSpec   `yaml:"reviews"`
	Consultancies []ConsultSpec  `yaml:"consultancies"`
	Questions     []QuestionSpec `yaml:"questions"`
	Forums        []ForumSpec    `yaml:"forums"`
	Spend         []SpendSpec    `yaml:"spend"`
	NetworkEvents []NetworkEvent `yaml:"network_events"`
	Availability  []WindowSpec   `yaml:"availability"`
	Bookings      []BookingSpec  `yaml:"bookings"`
	Backdate      BackdateSpec   `yaml:"backdate"`
}

type Services struct {
	Keycloak string `yaml:"keycloak"`
	Registry string `yaml:"registry"`
	Gateway  string `yaml:"gateway"`
	Meter    string `yaml:"meter"` // for the spend-idempotency cost read (ADR-0118)
}

type PartnerCred struct {
	Ref      string `yaml:"ref"`
	Password string `yaml:"password"`
}

type MintAssoc struct {
	Ref         string `yaml:"ref"`
	Introducer  string `yaml:"introducer"`
	CardName    string `yaml:"card_name"`
	Contact     string `yaml:"contact"` // the card's contact email — becomes the Associate's login email (ADR-0120/0121), required to invite
	Username    string `yaml:"username"`
	DisplayName string `yaml:"display_name"`
}

type MintForum struct {
	Slug  string `yaml:"slug"`
	Name  string `yaml:"name"`
	Owner string `yaml:"owner"`
}

// AgentSpec creates a persona's own agent (ADR-0062) via
// POST /v1/workspaces/{owner}/agents, beyond the migration-seeded baseline —
// so a persona can carry richer skills/bundles on an agent that actually
// belongs to them. Idempotent — skips an agent already present by name. A
// fresh agent has NO ACL rows at all (default-deny); Open grants open=full
// so the rest of the collective can actually reach it, matching the baseline
// agents' posture.
type AgentSpec struct {
	Owner          string `yaml:"owner"`
	Name           string `yaml:"name"`
	Description    string `yaml:"description"`
	Classification string `yaml:"classification"` // assistant | consultant, default assistant
	SystemPrompt   string `yaml:"system_prompt"`
	ResponseField  string `yaml:"response_field"` // default "answer"
	Open           bool   `yaml:"open"`
}

// PluginSpec seeds a skill bundle (ADR-0062 §1 — "the unit that gets
// downloaded, versioned, and assembled into a YNH harness") via
// POST /v1/workspaces/{owner}/plugins. Idempotent — skips a plugin already
// present by name. PrimaryAgent (an agent NAME within Owner's workspace) is
// optional; when set, it's wired via PATCH /v1/plugins/{id}/primary-agent.
type PluginSpec struct {
	Owner        string `yaml:"owner"`
	Name         string `yaml:"name"`
	Description  string `yaml:"description"`
	Version      string `yaml:"version"`
	PrimaryAgent string `yaml:"primary_agent"`
}

// SkillSpec seeds a workspace skill (ADR-0062) via POST /v1/workspaces/{owner}/skills,
// optionally listing it in the internal marketplace (ADR-0133 §4) so a fresh
// dev/demo DB has cross-partner marketplace listings out of the box. If
// Plugin is set (an owner|name key into PluginSpec), the skill is created
// inside that bundle instead (POST /v1/plugins/{id}/skills) — plugins must be
// seeded first. AttachTo lists agent refs ("owner/name") the skill should be
// attached to (POST /v1/agents/{id}/skills) so it actually shapes that
// agent's responses, not just sit unused in the workspace library.
type SkillSpec struct {
	Owner       string   `yaml:"owner"` // partner ref who owns the workspace
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Body        string   `yaml:"body"`
	Listed      bool     `yaml:"listed"`
	Plugin      string   `yaml:"plugin"`
	AttachTo    []string `yaml:"attach_to"`
}

type ProjectSpec struct {
	Slug        string           `yaml:"slug"`
	Owner       string           `yaml:"owner"`
	DisplayName string           `yaml:"display_name"`
	Description string           `yaml:"description"`
	Members     []MemberSpec     `yaml:"members"`
	AgentShares []AgentShareSpec `yaml:"agent_shares"`
	Archive     bool             `yaml:"archive"`
}

type AgentShareSpec struct {
	Agent   string   `yaml:"agent"`
	Members []string `yaml:"members"`
}

type MemberSpec struct {
	Username   string `yaml:"username"`
	Ref        string `yaml:"ref"`
	Role       string `yaml:"role"`
	Introducer string `yaml:"introducer"` // for lean-seed associates whose introducer ≠ project owner
}

type ContactSpec struct {
	Owner      string   `yaml:"owner"`
	Name       string   `yaml:"name"`
	Skills     []string `yaml:"skills"`
	Contact    string   `yaml:"contact"`
	Annotation string   `yaml:"annotation"`
}

type TaskSpec struct {
	Title            string `yaml:"title"`
	Body             string `yaml:"body"`
	Project          string `yaml:"project"`
	Owner            string `yaml:"owner"`
	AssigneeUsername string `yaml:"assignee_username"`
	AssigneeRef      string `yaml:"assignee_ref"`
	Status           string `yaml:"status"`
}

type ReviewSpec struct {
	Ref     string     `yaml:"ref"`
	Opener  string     `yaml:"opener"`
	Agent   string     `yaml:"agent"`
	Topic   string     `yaml:"topic"`
	Turns   []TurnSpec `yaml:"turns"`
	Resolve bool       `yaml:"resolve"`
}

type TurnSpec struct {
	By   string `yaml:"by"`
	Text string `yaml:"text"`
}

type ConsultSpec struct {
	Ref          string     `yaml:"ref"`
	Provider     string     `yaml:"provider"`
	Agent        string     `yaml:"agent"`
	Client       string     `yaml:"client"`
	Topic        string     `yaml:"topic"`
	Scope        string     `yaml:"scope"`
	Compensation string     `yaml:"compensation"`
	Accept       bool       `yaml:"accept"`  // client accepts (mutually exclusive with Decline)
	Decline      bool       `yaml:"decline"` // client declines (mutually exclusive with Accept)
	Turns        []TurnSpec `yaml:"turns"`
	Resolve      bool       `yaml:"resolve"`
}

type QuestionSpec struct {
	Asker string `yaml:"asker"`
	Agent string `yaml:"agent"`
	Text  string `yaml:"text"`
}

// SpendSpec seeds LLM ledger spend (ADR-0117) by driving the real
// POST /v1/llm/usage, so the true-cost distribution (/costs, ADR-0118) shows
// real numbers out of the box. Every seeded row is source=concierge (NULL
// owner_partner); its cost attributes to the caller (`by`) under the concierge
// dial. `key_source` picks the billable bucket — platform bills at the markup,
// collective/partner (BYOK) bill 0 by default but surface as true cost.
type SpendSpec struct {
	By         string `yaml:"by"` // partner ref — the caller who spent
	Vendor     string `yaml:"vendor"`
	Model      string `yaml:"model"`
	Input      int64  `yaml:"input"`
	CacheWrite int64  `yaml:"cache_write"`
	CacheRead  int64  `yaml:"cache_read"`
	Output     int64  `yaml:"output"`
	KeySource  string `yaml:"key_source"` // platform | collective | partner
	Calls      int    `yaml:"calls"`      // emit N identical rows (default 1)
}

type ForumSpec struct {
	Slug        string           `yaml:"slug"`
	Name        string           `yaml:"name"`
	Discussions []DiscussionSpec `yaml:"discussions"`
}

type DiscussionSpec struct {
	Ref      string        `yaml:"ref"`
	Topic    string        `yaml:"topic"`
	Starter  string        `yaml:"starter"`
	Messages []MessageSpec `yaml:"messages"`
}

type MessageSpec struct {
	By   string `yaml:"by"`
	Text string `yaml:"text"`
}

type NetworkEvent struct {
	Type         string `yaml:"type"`
	Introducer   string `yaml:"introducer"`
	AssociateRef string `yaml:"associate_ref"`
	Username     string `yaml:"username"`
	Nominator    string `yaml:"nominator"`
	Approver     string `yaml:"approver"`
}

// WindowSpec seeds one weekly recurring availability window (ADR-0162) via
// POST /v1/schedule/availability/windows. Idempotent — skipped if an
// identical (weekday, start_time, end_time, timezone) window already exists
// for Owner.
type WindowSpec struct {
	Owner     string `yaml:"owner"`
	Weekday   int    `yaml:"weekday"` // 0=Sunday .. 6=Saturday
	StartTime string `yaml:"start_time"`
	EndTime   string `yaml:"end_time"`
	Timezone  string `yaml:"timezone"`
}

// BookingSpec seeds one booking (ADR-0162) via POST /v1/bookings, driven to
// State via the confirm/decline/cancel/escalate endpoints. Bookings must land
// on a real computed free slot (grid enforcement, OQ1) — Slot picks which
// free slot (0-based, in order) from the bookee's grid to use, so the result
// is deterministic across reruns. Idempotent — skipped if a booking with the
// same Purpose already exists among Booker's own bookings.
type BookingSpec struct {
	Ref      string               `yaml:"ref"`
	Booker   string               `yaml:"booker"`
	Bookee   string               `yaml:"bookee"`
	Purpose  string               `yaml:"purpose"`
	Slot     int                  `yaml:"slot"`
	State    string               `yaml:"state"` // hold | confirmed | declined | cancelled | escalated
	Messages []BookingMessageSpec `yaml:"messages"`
}

type BookingMessageSpec struct {
	By   string `yaml:"by"`
	Text string `yaml:"text"`
}

type BackdateSpec struct {
	Projects      map[string]BackdateTimes `yaml:"projects"`
	Reviews       map[string]BackdateTimes `yaml:"reviews"`
	Consultancies map[string]BackdateTimes `yaml:"consultancies"`
	Discussions   map[string]BackdateTimes `yaml:"discussions"`
}

type BackdateTimes struct {
	CreatedAt      int  `yaml:"created_at"`
	OpenedAt       int  `yaml:"opened_at"`
	ResolvedAt     int  `yaml:"resolved_at"`
	ProposedAt     int  `yaml:"proposed_at"`
	RespondedAt    int  `yaml:"responded_at"`
	LastActivityAt int  `yaml:"last_activity_at"`
	Expire         bool `yaml:"expire"` // reviews only — no live sweep flips this via the API, so it's set directly (status='expired')
}

// state holds IDs resolved during the run.
type state struct {
	tokens    map[string]string // partner ref → JWT
	partners  map[string]string // username → partner_id
	projects  map[string]string // slug → project_id
	agentIDs  map[string]string // "owner/name" → agent_id
	reviews   map[string]string // ref → thread_id
	consults  map[string]string // ref → engagement_id
	forums    map[string]string // slug → forum_id
	discuss   map[string]string // ref → discussion_id
	assocIDs  map[string]string // ref → partner_id (for minted associates)
	edgeIDs   map[string]string // ref → edge_id (for network removal)
	skillIDs  map[string]string // "owner|name" → skill_id
	pluginIDs map[string]string // "owner|name" → plugin_id
	bookings  map[string]string // ref → booking_id
	// preloaded existence sets — populated by preloadExisting() for idempotency
	taskTitles  map[string]bool // title → already exists
	contactKeys map[string]bool // "owner|name" → already exists
}

func newState() *state {
	return &state{
		tokens:      map[string]string{},
		partners:    map[string]string{},
		projects:    map[string]string{},
		agentIDs:    map[string]string{},
		reviews:     map[string]string{},
		consults:    map[string]string{},
		forums:      map[string]string{},
		discuss:     map[string]string{},
		assocIDs:    map[string]string{},
		edgeIDs:     map[string]string{},
		skillIDs:    map[string]string{},
		pluginIDs:   map[string]string{},
		bookings:    map[string]string{},
		taskTitles:  map[string]bool{},
		contactKeys: map[string]bool{},
	}
}
