// Pure, unit-testable logic for the collaboration-projects handlers (ADR-0030
// seam): request validation and dynamic-SQL builders. No I/O — these are the
// branches the diff-coverage gate (ADR-0036) expects covered, and they keep the
// HTTP handlers in projects.go thin.
package main

import "strings"

// validProjectRole gates which system roles can be granted at project scope.
func validProjectRole(slug string) bool {
	return slug == "project.owner" || slug == "project.member"
}

// buildProjectUpdate turns a partial update into a parameterised SET clause +
// args for `UPDATE projects SET <clause> WHERE id = $1`. args[0] is always the
// project id; only sent (non-nil) fields are included. Mirrors buildWorkspaceUpdate.
func buildProjectUpdate(req updateProjectRequest, projectID string) (setClause string, args []any, hasFields bool) {
	sets := []string{}
	args = []any{projectID}
	if req.DisplayName != nil {
		args = append(args, strings.TrimSpace(*req.DisplayName))
		sets = append(sets, "display_name = $"+itoa(len(args)))
	}
	if req.Description != nil {
		args = append(args, *req.Description)
		sets = append(sets, "description = NULLIF($"+itoa(len(args))+", '')")
	}
	return strings.Join(sets, ", "), args, len(sets) > 0
}
