// RBAC permission checks.
//
// Authorisation is the single most-load-bearing decision across the platform.
// Handlers never check role slugs directly — they ask "does this Partner have
// permission X at scope Y?" via the rbacStore seam (see rbac_store.go), and the
// role/permission schema (infra/docker/postgres-init.sql) is the only source
// of truth. The SQL lives in pgxRBACStore.HasPermission; this file holds the
// shared scope vocabulary.
package main

// ScopeWorkspace and ScopeCollective are the only valid scope_type values
// in Phase 2. Future scopes (e.g. plugin, agent) extend this set.
const (
	ScopeWorkspace  = "workspace"
	ScopeCollective = "collective"
	// ScopeChannel scopes a grant to ONE discussion forum (channel.owner —
	// assigned to the creator at forum mint, the project.owner pattern).
	ScopeChannel = "channel"
)
