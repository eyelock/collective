package main

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestAgentDeleteError(t *testing.T) {
	other := errors.New("connection reset")
	for _, tc := range []struct {
		name     string
		in, want error
	}{
		{"scheduling front desk", &pgconn.PgError{Code: "23503", ConstraintName: "schedule_settings_agent_id_fkey"}, errAgentIsFrontDesk},
		{"history", &pgconn.PgError{Code: "23503", ConstraintName: "questions_agent_id_fkey"}, errAgentInUse},
		{"anything else", other, other},
	} {
		if got := agentDeleteError(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
