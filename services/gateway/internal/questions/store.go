// Package questions is the question surface (ADR-0030, FR27): a Partner asks
// another Partner's agent something out-of-band, the target Partner answers
// later via POST /v1/questions/{id}/answers. Extracted from the gateway's *server (ADR-0176
// Tier 1) — handleInbox stays in package main since it aggregates questions,
// reviews, and consultancy in one response.
package questions

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// QuestionView is the shape returned by /v1/questions/{id} and /v1/inbox.
type QuestionView struct {
	ID             string  `json:"id"`
	AskerPartner   string  `json:"asker_partner"`
	AskerUsername  string  `json:"asker_username"`
	TargetPartner  string  `json:"target_partner"`
	TargetUsername string  `json:"target_username"`
	AgentID        string  `json:"agent_id"`
	AgentName      string  `json:"agent_name"`
	Question       string  `json:"question"`
	Answer         *string `json:"answer,omitempty"`
	Status         string  `json:"status"`
	AskedAt        string  `json:"asked_at"`
	AnsweredAt     *string `json:"answered_at,omitempty"`
}

// Insert carries the columns for a new questions row. Groups the SubmitQuestion
// arguments so the call site stays readable.
type Insert struct {
	ID            string
	CollectiveID  string
	OutboxID      string
	AskerPartner  string
	TargetPartner string
	AgentID       string
	Question      string
}

// Store is the data-access seam for the question surface. Handlers depend on
// this interface, not on *pgxpool.Pool, so their authorization/validation
// branches can be unit-tested with a fake. PgxStore is the production
// implementation; the SQL is moved verbatim from the inline handler queries,
// so behaviour is unchanged and the existing E2E remains the safety net.
type Store interface {
	// GetQuestion returns the question rows matching id within the collective.
	// Zero rows (not one) when absent — the caller decides 404 vs authz.
	GetQuestion(ctx context.Context, collectiveID, id string) ([]QuestionView, error)
	// ListInboxQuestions returns the open questions asked of the caller, newest
	// asked first. includeAsked adds the open questions the caller asked.
	ListInboxQuestions(ctx context.Context, collectiveID, partnerID string, includeAsked bool) ([]QuestionView, error)
	// LoadQuestionForAnswer fetches the routing fields the answer handler needs
	// to authorize the caller. A non-nil error (incl. pgx.ErrNoRows) maps to
	// "question not found".
	LoadQuestionForAnswer(ctx context.Context, collectiveID, id string) (target, asker, agentID, status string, err error)
	// AnswerQuestion records an answer + its outbox event atomically. The
	// UPDATE is guarded on status='open'; when no row matches it returns
	// (0, nil) without writing the outbox event so the caller can report the
	// lost-race conflict. payloadJSON is the pre-built outbox payload.
	AnswerQuestion(ctx context.Context, collectiveID, id, answer, outboxID string, payloadJSON []byte) (int64, error)
	// SubmitQuestion records a new question + its outbox event atomically
	// (FR27 — no agent invocation). payloadJSON is the pre-built outbox payload.
	SubmitQuestion(ctx context.Context, q Insert, payloadJSON []byte) error
	// CountAnsweredByPartner counts questions the partner has answered (as
	// target, status='answered') within the collective. Read-only; backs the
	// FR52 Community recognition signal.
	CountAnsweredByPartner(ctx context.Context, collectiveID, partnerID string) (int64, error)
}

// questionsQuery is the SELECT used by both /v1/inbox and /v1/questions/{id}.
const questionsQuery = `
	SELECT q.id::text, q.asker_partner::text, ap.username,
	       q.target_partner::text, tp.username,
	       q.agent_id::text, a.name,
	       q.question, q.answer, q.status,
	       q.asked_at, q.answered_at
	FROM questions q
	JOIN partners ap ON ap.id = q.asker_partner
	JOIN partners tp ON tp.id = q.target_partner
	JOIN agents   a  ON a.id  = q.agent_id
`

func scanQuestionViews(rows pgx.Rows) ([]QuestionView, error) {
	out := []QuestionView{}
	for rows.Next() {
		var q QuestionView
		var answer *string
		var askedAt time.Time
		var answeredAt *time.Time
		if err := rows.Scan(
			&q.ID, &q.AskerPartner, &q.AskerUsername,
			&q.TargetPartner, &q.TargetUsername,
			&q.AgentID, &q.AgentName,
			&q.Question, &answer, &q.Status,
			&askedAt, &answeredAt,
		); err != nil {
			return nil, err
		}
		q.Answer = answer
		q.AskedAt = askedAt.UTC().Format(time.RFC3339)
		if answeredAt != nil {
			s := answeredAt.UTC().Format(time.RFC3339)
			q.AnsweredAt = &s
		}
		out = append(out, q)
	}
	return out, nil
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) GetQuestion(ctx context.Context, collectiveID, id string) ([]QuestionView, error) {
	rows, err := s.Pool.Query(ctx, questionsQuery+` WHERE q.collective_id = $1 AND q.id = $2`, collectiveID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanQuestionViews(rows)
}

func (s PgxStore) ListInboxQuestions(ctx context.Context, collectiveID, partnerID string, includeAsked bool) ([]QuestionView, error) {
	scopeSQL := `q.target_partner = $2`
	if includeAsked {
		scopeSQL = `(q.target_partner = $2 OR q.asker_partner = $2)`
	}
	rows, err := s.Pool.Query(ctx, questionsQuery+` WHERE q.collective_id = $1 AND `+scopeSQL+` AND q.status = 'open' ORDER BY q.asked_at DESC LIMIT 100`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanQuestionViews(rows)
}

func (s PgxStore) LoadQuestionForAnswer(ctx context.Context, collectiveID, id string) (target, asker, agentID, status string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT target_partner::text, asker_partner::text, agent_id::text, status
		FROM questions WHERE collective_id = $1 AND id = $2
	`, collectiveID, id).Scan(&target, &asker, &agentID, &status)
	return
}

func (s PgxStore) AnswerQuestion(ctx context.Context, collectiveID, id, answer, outboxID string, payloadJSON []byte) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE questions
		SET answer = $1, status = 'answered', answered_at = now()
		WHERE collective_id = $2 AND id = $3 AND status = 'open'
	`, answer, collectiveID, id)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		// Lost the race — another writer already closed it. Don't emit an
		// outbox event; let the caller report the conflict.
		return 0, nil
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, outboxID, collectiveID, "interaction.executed", payloadJSON); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) CountAnsweredByPartner(ctx context.Context, collectiveID, partnerID string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `
		SELECT count(*) FROM questions
		WHERE collective_id = $1 AND target_partner = $2 AND status = 'answered'
	`, collectiveID, partnerID).Scan(&n)
	return n, err
}

func (s PgxStore) SubmitQuestion(ctx context.Context, q Insert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO questions (id, collective_id, outbox_id, asker_partner, target_partner, agent_id, question)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, q.ID, q.CollectiveID, q.OutboxID, q.AskerPartner, q.TargetPartner, q.AgentID, q.Question); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, q.OutboxID, q.CollectiveID, "interaction.executed", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
