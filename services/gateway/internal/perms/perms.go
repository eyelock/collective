// Package perms is the RBAC decision seam (ADR-0015/0037): the gateway never
// decides authorization from local SQL — it asks the registry. Extracted
// ADR-0176 — a pure interface, no implementation of its own: the production
// implementation (*registryClient, registry_client.go) stays in package main
// because it also implements accessResolver, whose ResolveAccess signature
// carries registryAgent — a core domain type referenced in 30+ files and
// deliberately out of scope for this pass. *registryClient satisfies Checker
// structurally with no change on its side; only domains that need "can this
// caller do X" without needing full agent-access resolution import this
// package instead of package main.
package perms

import "context"

// Checker answers "is partnerID permitted permission on scopeType/scopeID
// within this collective?" — the gateway's sole authorization decision path.
type Checker interface {
	HasPermission(ctx context.Context, collectiveSlug, partnerID, permission, scopeType, scopeID string) (bool, error)
}
