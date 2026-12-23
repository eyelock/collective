// platform_model_admin_wrapper.go — requirePlatformModelAdmin/auditModelAction
// are called directly from llm_config.go's catalogue-mutation handlers (a
// different domain) in addition to internal/platformmodeladmin's own
// grant/revoke handlers. Kept as thin forwarding wrappers, built fresh per
// call from *server's own platformAdmins/platformAudit fields, so neither
// domain's call sites need touching.
package main

import (
	"context"
	"net/http"

	"github.com/eyelock/collective/services/gateway/internal/platformmodeladmin"
)

func (s *server) platformModelAdminDeps() *platformmodeladmin.Deps {
	return &platformmodeladmin.Deps{Admins: s.platformAdmins, Audit: s.platformAudit, Logger: s.logger}
}

func (s *server) requirePlatformModelAdmin(w http.ResponseWriter, r *http.Request, reason string) bool {
	return s.platformModelAdminDeps().RequireAdmin(w, r, reason)
}

func (s *server) auditModelAction(ctx context.Context, action, target string, before, after any) {
	s.platformModelAdminDeps().AuditAction(ctx, action, target, before, after)
}
