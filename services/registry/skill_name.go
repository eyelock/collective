package main

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"
)

// errSkillNameTaken refuses a create, rename or make-live that would give two
// skills of a workspace one name: agents and bundles know a skill by its live
// version's name, the editor by its working copy's (ADR-0186 §2).
var errSkillNameTaken = errors.New("another skill in this workspace already uses that name, live or in its working copy")

// isSkillNameTaken reports errSkillNameTaken, or the database refusing either
// name's unique constraint.
func isSkillNameTaken(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName == "skills_workspace_id_name_key" ||
			pgErr.ConstraintName == "skills_workspace_live_name_key"
	}
	return errors.Is(err, errSkillNameTaken)
}

func respondSkillNameTaken(w http.ResponseWriter) {
	respondJSON(w, http.StatusConflict, map[string]string{
		"status": "error", "code": "name_taken", "reason": errSkillNameTaken.Error(),
	})
}
