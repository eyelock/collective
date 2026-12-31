// Package usagequery names the query parameters of the meter's GET /v1/usage,
// so the meter and the services that call it cannot drift apart.
package usagequery

const (
	Partner = "partner" // the calling Partner's id
	Agent   = "agent"
	Since   = "since"
	To      = "to"
	GroupBy = "group_by"
	Format  = "format"
)
