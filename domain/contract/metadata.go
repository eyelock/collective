// Package contract holds shared types used by every integration adapter —
// both Discussion (DiscussionAdapter) and Task (TaskAdapter) domains.
// It has no platform dependencies: plain value types + stdlib only.
package contract

// Metadata holds per-event labels and adapter-specific attribute bags.
// It flows through Open*/Post*/Edit*/Update* requests — never its own verb.
//
// Labels are normalised across adapters; Attributes are opaque and stored
// as a JSONB column on the spine row for audit and read-back.
type Metadata struct {
	Labels     []string          // normalised, projected across adapters
	Attributes map[string]string // adapter-specific bag, opaque to framework
}

// ExternalRef is the adapter's handle on an object it owns in the external
// system. Both ThreadRef and MessageRef are adapter-meaningful identifiers
// (e.g. Slack channel_id + ts, GitHub issue_number + comment_id).
type ExternalRef struct {
	Adapter    string
	ThreadRef  string
	MessageRef string
}

// PartnerRef identifies a Partner acting within Collective.
// PartnerID may be empty when the author is unmapped (external-only identity).
type PartnerRef struct {
	PartnerID string
	Username  string
}

// Container is one grouping unit in an adapter (forum, Slack channel,
// GitHub repo, Confluence space). Used by ListContainers for binding-selection UX.
type Container struct {
	Adapter    string // "slack" | "forum" | "github-issues" | ...
	Ref        string // adapter-meaningful id
	Name       string // human-readable
	Visibility string // "public" | "private" | "unknown"
	Topic      string // optional
}

// ListContainersRequest is shared by DiscussionAdapter and TaskAdapter.
// Search and pagination are mandatory — real workspaces can have hundreds of
// channels/repos, and ListContainers drives the binding-selection UX.
type ListContainersRequest struct {
	CollectiveID  string
	ActingPartner PartnerRef // whose credentials drive visibility

	NameFilter string // optional substring filter; case-insensitive
	Visibility string // "" (all) | "public" | "private"

	Cursor   string // opaque continuation token; "" = first page
	PageSize int    // hint; adapter may cap (default 50, max 200)
}

// ListContainersResponse is the paginated result of ListContainers.
type ListContainersResponse struct {
	Containers []Container
	NextCursor string // "" when no more pages
}
