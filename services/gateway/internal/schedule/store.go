// store.go — data-access seam for the Schedule domain (ADR-0162, the fourth
// ADR-0066 spine). PgxStore is the Postgres-backed implementation; its SQL is
// E2E-owned. Handlers depend on the Store interface so they are
// unit-testable with a fake.
package schedule

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the data-access seam for availability + bookings.
type Store interface {
	// ListWindows returns a partner's weekly windows, ordered by weekday.
	ListWindows(ctx context.Context, collectiveID, partnerID string) ([]AvailabilityWindow, error)
	// CreateWindow inserts a weekly window; returns its new id.
	CreateWindow(ctx context.Context, collectiveID, partnerID string, w AvailabilityWindow) (string, error)
	// DeleteWindow removes a window owned by partnerID. rowsAffected=0 when
	// absent or not owned.
	DeleteWindow(ctx context.Context, collectiveID, partnerID, windowID string) (int64, error)

	// ListExceptions returns a partner's dated exceptions overlapping [from, to].
	ListExceptions(ctx context.Context, collectiveID, partnerID string, from, to time.Time) ([]AvailabilityException, error)
	// CreateException inserts a dated exception; returns its new id.
	CreateException(ctx context.Context, collectiveID, partnerID string, e AvailabilityException) (string, error)
	// DeleteException removes an exception owned by partnerID.
	DeleteException(ctx context.Context, collectiveID, partnerID, exceptionID string) (int64, error)

	// GetSettings returns a partner's schedule settings, defaulted (30min/human)
	// when the partner has never configured them.
	GetSettings(ctx context.Context, collectiveID, partnerID string) (ScheduleSettings, error)
	// UpsertSettings creates or updates a partner's schedule settings.
	UpsertSettings(ctx context.Context, collectiveID, partnerID string, s ScheduleSettings) error

	// BusyBookings returns the (starts_at, ends_at) of every hold or confirmed
	// booking for bookeeID overlapping [from, to) — subtracted from computed
	// slots. Expired holds (created_at + 72h passed, still status='hold') are
	// excluded lazily rather than requiring a sweeper.
	BusyBookings(ctx context.Context, collectiveID, bookeeID string, from, to time.Time) ([]Slot, error)
	// BusyExternalIntervals returns external_busy_intervals for bookeeID
	// overlapping [from, to). Always empty in S1 (no adapter writes yet).
	BusyExternalIntervals(ctx context.Context, collectiveID, bookeeID string, from, to time.Time) ([]Slot, error)

	// CreateBooking inserts a booking hold + outbox event + notifier feed row
	// atomically.
	CreateBooking(ctx context.Context, b bookingInsert, payloadJSON []byte, ev scheduleEvent) error
	// GetBooking loads one booking, lazily expiring a stale hold first (a hold
	// past scheduleHoldExpiryHours with status still 'hold' flips to 'expired'
	// in the same read). pgx.ErrNoRows when absent.
	GetBooking(ctx context.Context, collectiveID, bookingID string) (BookingSummary, error)
	// ListBookings returns bookings visible under filter f, newest first,
	// bounded by limit (ADR-0139 — the caller passes offset+pageLimit+1 so it
	// can detect "more" without a second query).
	ListBookings(ctx context.Context, collectiveID string, f bookingFilter, limit int) ([]BookingSummary, error)
	// TransitionBooking moves a booking from fromStatus to toStatus atomically
	// (guards the compare-and-swap so a race can't double-confirm/double-cancel),
	// emitting an outbox event + notifier feed row. rowsAffected=0 means the
	// booking was not in fromStatus (stale read, already resolved by someone else).
	// confirmedByAgentID is empty for every human/system decision; non-empty
	// stamps the audit column the confirm-within-policy path relies on
	// (ADR-0162 S5) — never set on a human-issued decision.
	TransitionBooking(ctx context.Context, collectiveID, bookingID, fromStatus, toStatus, outboxID string, payloadJSON []byte, ev scheduleEvent, confirmedByAgentID string) (int64, error)
	// EscalateToHuman sets the one-way escalated_to_human flag (ADR-0162 §2's
	// fail-open invariant). rowsAffected=0 when the booking wasn't a live hold.
	EscalateToHuman(ctx context.Context, collectiveID, bookingID string) (int64, error)
	// CreateBookingMessage appends one turn to a hold's Q&A thread.
	CreateBookingMessage(ctx context.Context, collectiveID string, m BookingMessage) (string, error)
	// ListBookingMessages returns a hold's Q&A thread, oldest first.
	ListBookingMessages(ctx context.Context, collectiveID, bookingID string) ([]BookingMessage, error)
	// RecordScheduleEvent writes one standalone schedule_events row (the
	// notifier feed) outside a booking-status transition — the escalate action
	// (ADR-0162 §2) doesn't change status, so it has no transition to ride.
	RecordScheduleEvent(ctx context.Context, collectiveID, bookingID string, ev scheduleEvent) error
	// GetAgentPolicyLevel returns the bookee->booker relationship policy
	// level (OQ7's settled grain), defaulting to "answer_only" when no
	// explicit override row exists — fail-closed, no global switch.
	GetAgentPolicyLevel(ctx context.Context, collectiveID, bookeeID, bookerID string) (string, error)
	// UpsertAgentPolicy creates or updates one bookee->booker override.
	UpsertAgentPolicy(ctx context.Context, collectiveID, bookeeID, bookerID, level string) error
	// DeleteAgentPolicy removes one override, reverting that relationship to
	// the answer_only default.
	DeleteAgentPolicy(ctx context.Context, collectiveID, bookeeID, bookerID string) (int64, error)
	// ListAgentPolicies returns bookeeID's explicit relationship overrides —
	// the policy editor's content (partner_id only; the web tier resolves
	// names, ADR-0073's no-UUIDs-in-the-UI rule).
	ListAgentPolicies(ctx context.Context, collectiveID, bookeeID string) ([]RelationshipAgentPolicy, error)
	// ResolveGrantedAgent finds ownerPartnerID's designated schedule-front-desk
	// agent (agents.schedule_grant=true, not withdrawn) — the fail-closed check
	// behind switching confirmation_mode to "agent". ok=false means the owner
	// has none right now.
	ResolveGrantedAgent(ctx context.Context, collectiveID, ownerPartnerID string) (agentID string, ok bool, err error)
	// AgentHasScheduleGrant re-checks one agent still carries the grant and is
	// still live — the same fail-closed check ResolveGrantedAgent makes,
	// re-run against a settings row's stored agent_id at sweep time so a
	// revoked grant reverts the notch instead of silently mediating anyway.
	AgentHasScheduleGrant(ctx context.Context, collectiveID, agentID string) (bool, error)
	// ListAgentModeHolds returns every live hold (across every collective,
	// same cross-tenant sweep shape as ExpireAllStaleHolds) whose bookee is
	// currently in confirmation_mode="agent" and not yet escalated to a
	// human — the agent-mediated sweep's input set.
	ListAgentModeHolds(ctx context.Context) ([]AgentModeHold, error)
	// SetAgentScheduleGrant flips the schedule-front-desk designation
	// (owner-only write, ownership checked and enforced in the same
	// statement — no separate lookup to race against). Granting an agent
	// clears the grant from every other agent the same owner has in this
	// collective first: "explicitly designate ONE" is a database invariant,
	// not just a UI convention. rowsAffected=0 means agentID doesn't exist or
	// isn't owned by ownerPartnerID.
	SetAgentScheduleGrant(ctx context.Context, collectiveID, agentID, ownerPartnerID string, granted bool) (int64, error)
	// BookingConflict reports whether [starts, ends) for bookeeID collides with
	// a blocking exception or another live (hold/confirmed) booking — the
	// hold→confirm re-check (ADR-0162 §1; external busy joins the check in S4).
	// excludeBookingID keeps the booking under confirmation out of its own check.
	BookingConflict(ctx context.Context, collectiveID, bookeeID, excludeBookingID string, starts, ends time.Time) (bool, error)

	// GetActiveFeedToken returns partnerID's current active feed token row, if
	// any. pgx.ErrNoRows when the partner has never created one (or their only
	// token has been rotated away).
	GetActiveFeedToken(ctx context.Context, collectiveID, partnerID string) (FeedToken, error)
	// CreateFeedToken inserts a new active feed token row for partnerID,
	// hashing tokenHash (already computed by the caller — this store never
	// sees the raw token). Returns the new row's id.
	CreateFeedToken(ctx context.Context, collectiveID, partnerID, tokenHash string) (string, error)
	// RotateFeedToken deactivates every active token row for partnerID
	// (immediate revoke, OQ5 — no grace period) and inserts a new active one
	// with tokenHash, atomically. Returns the new row's id.
	RotateFeedToken(ctx context.Context, collectiveID, partnerID, tokenHash string) (string, error)
	// LookupFeedToken resolves an active token by its hash, for an owner who is
	// not deactivated (ADR-0144). pgx.ErrNoRows otherwise — the caller (the
	// public feed handler) must not distinguish the reasons, all 404 the same way.
	LookupFeedToken(ctx context.Context, tokenHash string) (FeedToken, error)
	// ListFeedBookings returns bookeeID's confirmed + cancelled bookings
	// starting within the next scheduleFeedHorizonDays — the outbound feed's
	// content. Hold/declined/expired bookings are never calendar-relevant.
	ListFeedBookings(ctx context.Context, collectiveID, bookeeID string, horizonEnd time.Time) ([]BookingSummary, error)

	// ReplaceExternalBusyIntervals is the S4 adapter write path (ADR-0162 §7,
	// replace-on-poll): swaps a partner+source's external_busy_intervals rows
	// in one transaction. It writes nothing and returns ErrCalendarDisconnected
	// once the calendar named by source has been removed.
	ReplaceExternalBusyIntervals(ctx context.Context, collectiveID, partnerID, source string, intervals []BusyInterval) error
	// PurgeExternalBusyIntervals removes a partner+source's busy rows — the
	// calendar-disconnect side effect (epic #494 item 3).
	PurgeExternalBusyIntervals(ctx context.Context, collectiveID, partnerID, source string) error
	// ExpireAllStaleHolds actively flips every past-due hold to 'expired'
	// across every collective, riding the calendar poll loop's cadence (epic
	// #494 item 6). Returns the number of bookings flipped.
	ExpireAllStaleHolds(ctx context.Context) (int64, error)

	// PartnerDisplayNames resolves partner IDs to a display handle
	// (display_name, falling back to username) — used to render a
	// human-legible ICS calendar title rather than leaking the freetext
	// Purpose as SUMMARY (found during the S6 walkthrough: a purpose like
	// "just want to talk about X" makes an unreadable/awkward calendar
	// title). Missing ids are simply absent from the returned map — callers
	// fall back to the raw id rather than failing the render.
	PartnerDisplayNames(ctx context.Context, ids []string) (map[string]string, error)
}

// rowScanner is satisfied by both pgx.Row and pgx.Rows. Deliberately
// duplicated from review_store.go (package main) — trivial, avoids an
// import across an unrelated domain boundary.
type rowScanner interface {
	Scan(dest ...any) error
}

// nullableStr returns nil for "" (-> SQL NULL) and the string otherwise.
// Deliberately duplicated from ticket_store.go (package main).
func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// itoa converts a small int to its decimal string for SQL placeholder
// building. Deliberately duplicated from ticket_store.go (package main).
func itoa(n int) string {
	const digits = "0123456789"
	if n < 10 {
		return string(digits[n])
	}
	return string(digits[n/10]) + string(digits[n%10])
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) ListWindows(ctx context.Context, collectiveID, partnerID string) ([]AvailabilityWindow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, weekday, start_time::text, end_time::text, timezone
		FROM availability_windows
		WHERE collective_id = $1 AND partner_id = $2
		ORDER BY weekday, start_time
	`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AvailabilityWindow{}
	for rows.Next() {
		var w AvailabilityWindow
		w.PartnerID = partnerID
		if err := rows.Scan(&w.ID, &w.Weekday, &w.StartTime, &w.EndTime, &w.Timezone); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s PgxStore) CreateWindow(ctx context.Context, collectiveID, partnerID string, w AvailabilityWindow) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO availability_windows (collective_id, partner_id, weekday, start_time, end_time, timezone)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text
	`, collectiveID, partnerID, w.Weekday, w.StartTime, w.EndTime, w.Timezone).Scan(&id)
	return id, err
}

func (s PgxStore) DeleteWindow(ctx context.Context, collectiveID, partnerID, windowID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		DELETE FROM availability_windows WHERE collective_id = $1 AND partner_id = $2 AND id = $3
	`, collectiveID, partnerID, windowID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) ListExceptions(ctx context.Context, collectiveID, partnerID string, from, to time.Time) ([]AvailabilityException, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, start_date::text, end_date::text, kind, COALESCE(note, '')
		FROM availability_exceptions
		WHERE collective_id = $1 AND partner_id = $2
		  AND start_date <= $4::date AND end_date >= $3::date
		ORDER BY start_date
	`, collectiveID, partnerID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AvailabilityException{}
	for rows.Next() {
		var e AvailabilityException
		e.PartnerID = partnerID
		if err := rows.Scan(&e.ID, &e.StartDate, &e.EndDate, &e.Kind, &e.Note); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s PgxStore) CreateException(ctx context.Context, collectiveID, partnerID string, e AvailabilityException) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO availability_exceptions (collective_id, partner_id, start_date, end_date, kind, note)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text
	`, collectiveID, partnerID, e.StartDate, e.EndDate, e.Kind, nullableStr(e.Note)).Scan(&id)
	return id, err
}

func (s PgxStore) DeleteException(ctx context.Context, collectiveID, partnerID, exceptionID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		DELETE FROM availability_exceptions WHERE collective_id = $1 AND partner_id = $2 AND id = $3
	`, collectiveID, partnerID, exceptionID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) GetSettings(ctx context.Context, collectiveID, partnerID string) (ScheduleSettings, error) {
	out := ScheduleSettings{PartnerID: partnerID, SlotDurationMinutes: 30, ConfirmationMode: "human"}
	var agentID sql.NullString
	err := s.Pool.QueryRow(ctx, `
		SELECT slot_duration_minutes, confirmation_mode, COALESCE(agent_id::text, '')
		FROM schedule_settings WHERE collective_id = $1 AND partner_id = $2
	`, collectiveID, partnerID).Scan(&out.SlotDurationMinutes, &out.ConfirmationMode, &agentID)
	if err == pgx.ErrNoRows {
		return out, nil
	}
	out.AgentID = agentID.String
	return out, err
}

func (s PgxStore) UpsertSettings(ctx context.Context, collectiveID, partnerID string, set ScheduleSettings) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO schedule_settings (collective_id, partner_id, slot_duration_minutes, confirmation_mode, agent_id)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (collective_id, partner_id) DO UPDATE
		  SET slot_duration_minutes = EXCLUDED.slot_duration_minutes,
		      confirmation_mode     = EXCLUDED.confirmation_mode,
		      agent_id              = EXCLUDED.agent_id,
		      updated_at            = now()
	`, collectiveID, partnerID, set.SlotDurationMinutes, set.ConfirmationMode, nullableUUID(set.AgentID))
	return err
}

// GetAgentPolicyLevel returns the explicit override for bookeeID->bookerID,
// or "answer_only" when none exists (OQ7's fail-closed default).
func (s PgxStore) GetAgentPolicyLevel(ctx context.Context, collectiveID, bookeeID, bookerID string) (string, error) {
	var level string
	err := s.Pool.QueryRow(ctx, `
		SELECT level FROM schedule_agent_relationship_policies
		WHERE collective_id = $1 AND bookee_partner_id = $2 AND booker_partner_id = $3
	`, collectiveID, bookeeID, bookerID).Scan(&level)
	if err == pgx.ErrNoRows {
		return "answer_only", nil
	}
	return level, err
}

func (s PgxStore) UpsertAgentPolicy(ctx context.Context, collectiveID, bookeeID, bookerID, level string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO schedule_agent_relationship_policies (collective_id, bookee_partner_id, booker_partner_id, level)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (collective_id, bookee_partner_id, booker_partner_id) DO UPDATE
		  SET level = EXCLUDED.level, updated_at = now()
	`, collectiveID, bookeeID, bookerID, level)
	return err
}

func (s PgxStore) DeleteAgentPolicy(ctx context.Context, collectiveID, bookeeID, bookerID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		DELETE FROM schedule_agent_relationship_policies
		WHERE collective_id = $1 AND bookee_partner_id = $2 AND booker_partner_id = $3
	`, collectiveID, bookeeID, bookerID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) ListAgentPolicies(ctx context.Context, collectiveID, bookeeID string) ([]RelationshipAgentPolicy, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT booker_partner_id::text, level FROM schedule_agent_relationship_policies
		WHERE collective_id = $1 AND bookee_partner_id = $2
		ORDER BY updated_at DESC
	`, collectiveID, bookeeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelationshipAgentPolicy{}
	for rows.Next() {
		var p RelationshipAgentPolicy
		if err := rows.Scan(&p.BookerPartnerID, &p.Level); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ResolveGrantedAgent finds ownerPartnerID's live schedule-grant agent, if
// any. Deterministic tie-break (oldest first) when more than one agent
// somehow carries the grant — the settings PUT is the only writer and keeps
// it to one, but a read-side tie-break costs nothing and avoids surprises.
func (s PgxStore) ResolveGrantedAgent(ctx context.Context, collectiveID, ownerPartnerID string) (string, bool, error) {
	var agentID string
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text FROM agents
		WHERE collective_id = $1 AND owner_partner = $2 AND schedule_grant = TRUE AND withdrawn_at IS NULL
		ORDER BY created_at ASC LIMIT 1
	`, collectiveID, ownerPartnerID).Scan(&agentID)
	if err == pgx.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return agentID, true, nil
}

func (s PgxStore) SetAgentScheduleGrant(ctx context.Context, collectiveID, agentID, ownerPartnerID string, granted bool) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if granted {
		if _, err := tx.Exec(ctx, `
			UPDATE agents SET schedule_grant = FALSE
			WHERE collective_id = $1 AND owner_partner = $2 AND id != $3
		`, collectiveID, ownerPartnerID, agentID); err != nil {
			return 0, err
		}
	}
	tag, err := tx.Exec(ctx, `
		UPDATE agents SET schedule_grant = $4
		WHERE collective_id = $1 AND id = $2 AND owner_partner = $3
	`, collectiveID, agentID, ownerPartnerID, granted)
	if err != nil {
		return 0, err
	}
	affected := tag.RowsAffected()
	return affected, tx.Commit(ctx)
}

func (s PgxStore) AgentHasScheduleGrant(ctx context.Context, collectiveID, agentID string) (bool, error) {
	if agentID == "" {
		return false, nil
	}
	var ok bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM agents
			WHERE collective_id = $1 AND id = $2 AND schedule_grant = TRUE AND withdrawn_at IS NULL
		)
	`, collectiveID, agentID).Scan(&ok)
	return ok, err
}

func (s PgxStore) ListAgentModeHolds(ctx context.Context) ([]AgentModeHold, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT b.collective_id::text, ss.agent_id::text,
		       b.id::text, b.booker_partner_id::text, b.bookee_partner_id::text,
		       b.starts_at, b.ends_at, b.status, b.purpose,
		       COALESCE(b.source_kind, ''), b.source_id::text,
		       b.created_at, b.updated_at, b.escalated_to_human, COALESCE(b.confirmed_by_agent_id::text, '')
		FROM bookings b
		JOIN schedule_settings ss ON ss.collective_id = b.collective_id AND ss.partner_id = b.bookee_partner_id
		WHERE b.status = 'hold' AND b.escalated_to_human = FALSE
		  AND ss.confirmation_mode = 'agent' AND ss.agent_id IS NOT NULL
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentModeHold{}
	for rows.Next() {
		var m AgentModeHold
		var startsAt, endsAt, createdAt, updatedAt time.Time
		var sourceID sql.NullString
		if err := rows.Scan(
			&m.CollectiveID, &m.AgentID,
			&m.Booking.ID, &m.Booking.BookerPartnerID, &m.Booking.BookeePartnerID,
			&startsAt, &endsAt, &m.Booking.Status, &m.Booking.Purpose,
			&m.Booking.SourceKind, &sourceID,
			&createdAt, &updatedAt, &m.Booking.EscalatedToHuman, &m.Booking.ConfirmedByAgentID,
		); err != nil {
			return nil, err
		}
		m.Booking.SourceID = sourceID.String
		m.Booking.StartsAt = startsAt.UTC().Format(time.RFC3339)
		m.Booking.EndsAt = endsAt.UTC().Format(time.RFC3339)
		m.Booking.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		m.Booking.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
		out = append(out, m)
	}
	return out, rows.Err()
}

// scanOverlappingSlots is shared by BusyBookings/BusyExternalIntervals.
func scanOverlappingSlots(rows pgx.Rows) ([]Slot, error) {
	out := []Slot{}
	for rows.Next() {
		var startsAt, endsAt time.Time
		if err := rows.Scan(&startsAt, &endsAt); err != nil {
			return nil, err
		}
		out = append(out, Slot{StartsAt: startsAt.UTC().Format(time.RFC3339), EndsAt: endsAt.UTC().Format(time.RFC3339)})
	}
	return out, rows.Err()
}

func (s PgxStore) BusyBookings(ctx context.Context, collectiveID, bookeeID string, from, to time.Time) ([]Slot, error) {
	// Lazy expiry inline: a hold past its 72h window is excluded from the busy
	// set here even before TransitionBooking/GetBooking gets around to flipping
	// its status row — the slot must free up for computation the instant the
	// hold goes stale, not just at its own next read.
	rows, err := s.Pool.Query(ctx, `
		SELECT starts_at, ends_at FROM bookings
		WHERE collective_id = $1 AND bookee_partner_id = $2
		  AND starts_at < $4 AND ends_at > $3
		  AND (status = 'confirmed'
		       OR (status = 'hold' AND created_at > now() - make_interval(hours => $5)))
	`, collectiveID, bookeeID, from, to, scheduleHoldExpiryHours)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOverlappingSlots(rows)
}

func (s PgxStore) BusyExternalIntervals(ctx context.Context, collectiveID, bookeeID string, from, to time.Time) ([]Slot, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT starts_at, ends_at FROM external_busy_intervals
		WHERE collective_id = $1 AND partner_id = $2 AND starts_at < $4 AND ends_at > $3
	`, collectiveID, bookeeID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOverlappingSlots(rows)
}

func (s PgxStore) CreateBooking(ctx context.Context, b bookingInsert, payloadJSON []byte, ev scheduleEvent) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO bookings (id, collective_id, booker_partner_id, bookee_partner_id,
		                       starts_at, ends_at, purpose, source_kind, source_id, outbox_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, b.BookingID, b.CollectiveID, b.BookerPartnerID, b.BookeePartnerID,
		b.StartsAt, b.EndsAt, b.Purpose, nullableStr(b.SourceKind), nullableUUID(b.SourceID), b.OutboxID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, b.OutboxID, b.CollectiveID, "booking.hold_created", payloadJSON); err != nil {
		return err
	}
	if err := insertScheduleEvent(ctx, tx, b.CollectiveID, b.BookingID, ev); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// insertScheduleEvent writes one notifier feed row inside the booking tx.
func insertScheduleEvent(ctx context.Context, tx pgx.Tx, collectiveID, bookingID string, ev scheduleEvent) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO schedule_events (collective_id, booking_id, event_type, recipient_partner_id, preview)
		VALUES ($1, $2, $3, $4, $5)
	`, collectiveID, bookingID, ev.EventType, ev.RecipientPartnerID, ev.Preview)
	return err
}

const bookingSummarySelect = `
	SELECT id::text, booker_partner_id::text, bookee_partner_id::text,
	       starts_at, ends_at, status, purpose,
	       COALESCE(source_kind, ''), source_id::text,
	       created_at, updated_at, escalated_to_human, COALESCE(confirmed_by_agent_id::text, '')
	FROM bookings`

func scanBookingSummary(sc rowScanner) (BookingSummary, error) {
	var v BookingSummary
	var startsAt, endsAt, createdAt, updatedAt time.Time
	var sourceID sql.NullString
	if err := sc.Scan(
		&v.ID, &v.BookerPartnerID, &v.BookeePartnerID,
		&startsAt, &endsAt, &v.Status, &v.Purpose,
		&v.SourceKind, &sourceID,
		&createdAt, &updatedAt, &v.EscalatedToHuman, &v.ConfirmedByAgentID,
	); err != nil {
		return BookingSummary{}, err
	}
	v.SourceID = sourceID.String
	v.StartsAt = startsAt.UTC().Format(time.RFC3339)
	v.EndsAt = endsAt.UTC().Format(time.RFC3339)
	v.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	v.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	return v, nil
}

// expireStaleHold flips a booking to 'expired' if it is still a 'hold' whose
// created_at is older than scheduleHoldExpiryHours (OQ2/OQ4 lazy expiry, S1).
// Best-effort: errors are swallowed by the caller's own subsequent read/write,
// which will simply see the pre-expiry status if this update racing-loses.
func (s PgxStore) expireStaleHold(ctx context.Context, collectiveID, bookingID string) {
	_, _ = s.Pool.Exec(ctx, `
		UPDATE bookings SET status = 'expired', updated_at = now()
		WHERE collective_id = $1 AND id = $2 AND status = 'hold'
		  AND created_at <= now() - make_interval(hours => $3)
	`, collectiveID, bookingID, scheduleHoldExpiryHours)
}

func (s PgxStore) GetBooking(ctx context.Context, collectiveID, bookingID string) (BookingSummary, error) {
	s.expireStaleHold(ctx, collectiveID, bookingID)
	row := s.Pool.QueryRow(ctx, bookingSummarySelect+`
		WHERE collective_id = $1 AND id = $2`, collectiveID, bookingID)
	return scanBookingSummary(row)
}

func (s PgxStore) ListBookings(ctx context.Context, collectiveID string, f bookingFilter, limit int) ([]BookingSummary, error) {
	q := bookingSummarySelect + ` WHERE collective_id = $1`
	args := []any{collectiveID}
	if f.InvolvedPartnerID != "" {
		args = append(args, f.InvolvedPartnerID)
		n := itoa(len(args))
		q += ` AND (booker_partner_id = $` + n + ` OR bookee_partner_id = $` + n + `)`
	}
	if f.BookerPartnerID != "" {
		args = append(args, f.BookerPartnerID)
		q += ` AND booker_partner_id = $` + itoa(len(args))
	}
	if f.BookeePartnerID != "" {
		args = append(args, f.BookeePartnerID)
		q += ` AND bookee_partner_id = $` + itoa(len(args))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		q += ` AND status = $` + itoa(len(args))
	}
	args = append(args, limit)
	q += ` ORDER BY updated_at DESC LIMIT $` + itoa(len(args))

	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookingSummary{}
	for rows.Next() {
		v, err := scanBookingSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) TransitionBooking(ctx context.Context, collectiveID, bookingID, fromStatus, toStatus, outboxID string, payloadJSON []byte, ev scheduleEvent, confirmedByAgentID string) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE bookings SET status = $4, updated_at = now(), confirmed_by_agent_id = $5
		WHERE collective_id = $1 AND id = $2 AND status = $3
	`, collectiveID, bookingID, fromStatus, toStatus, nullableUUID(confirmedByAgentID))
	if err != nil {
		return 0, err
	}
	affected := tag.RowsAffected()
	if affected == 0 {
		return 0, tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, outboxID, collectiveID, "booking."+toStatus, payloadJSON); err != nil {
		return 0, err
	}
	if err := insertScheduleEvent(ctx, tx, collectiveID, bookingID, ev); err != nil {
		return 0, err
	}
	return affected, tx.Commit(ctx)
}

// RecordScheduleEvent writes one notifier feed row outside a transition tx —
// used by the escalate action, which changes no booking status.
func (s PgxStore) RecordScheduleEvent(ctx context.Context, collectiveID, bookingID string, ev scheduleEvent) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO schedule_events (collective_id, booking_id, event_type, recipient_partner_id, preview)
		VALUES ($1, $2, $3, $4, $5)
	`, collectiveID, bookingID, ev.EventType, ev.RecipientPartnerID, ev.Preview)
	return err
}

// EscalateToHuman sets the one-way flag (ADR-0162 §2's fail-open invariant,
// S5). Gated on status='hold' — a decided booking has nothing left to escalate.
func (s PgxStore) EscalateToHuman(ctx context.Context, collectiveID, bookingID string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE bookings SET escalated_to_human = TRUE, updated_at = now()
		WHERE collective_id = $1 AND id = $2 AND status = 'hold'
	`, collectiveID, bookingID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) CreateBookingMessage(ctx context.Context, collectiveID string, m BookingMessage) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO booking_messages (collective_id, booking_id, sender_kind, sender_partner_id, agent_id, body)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text
	`, collectiveID, m.BookingID, m.SenderKind, nullableUUID(m.SenderPartnerID), nullableUUID(m.AgentID), m.Body).Scan(&id)
	return id, err
}

func (s PgxStore) ListBookingMessages(ctx context.Context, collectiveID, bookingID string) ([]BookingMessage, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, sender_kind, COALESCE(sender_partner_id::text, ''), COALESCE(agent_id::text, ''), body, created_at
		FROM booking_messages
		WHERE collective_id = $1 AND booking_id = $2
		ORDER BY created_at
	`, collectiveID, bookingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookingMessage{}
	for rows.Next() {
		var m BookingMessage
		var createdAt time.Time
		m.BookingID = bookingID
		if err := rows.Scan(&m.ID, &m.SenderKind, &m.SenderPartnerID, &m.AgentID, &m.Body, &createdAt); err != nil {
			return nil, err
		}
		m.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s PgxStore) GetActiveFeedToken(ctx context.Context, collectiveID, partnerID string) (FeedToken, error) {
	var t FeedToken
	t.PartnerID = partnerID
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text FROM schedule_feed_tokens
		WHERE collective_id = $1 AND partner_id = $2 AND active
	`, collectiveID, partnerID).Scan(&t.ID)
	return t, err
}

func (s PgxStore) CreateFeedToken(ctx context.Context, collectiveID, partnerID, tokenHash string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO schedule_feed_tokens (collective_id, partner_id, token_hash)
		VALUES ($1, $2, $3)
		RETURNING id::text
	`, collectiveID, partnerID, tokenHash).Scan(&id)
	return id, err
}

func (s PgxStore) RotateFeedToken(ctx context.Context, collectiveID, partnerID, tokenHash string) (string, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Immediate revoke (OQ5): every previously active row goes inactive in the
	// same transaction that creates the replacement, so there is no window
	// where both the old and new token work.
	if _, err := tx.Exec(ctx, `
		UPDATE schedule_feed_tokens SET active = false, rotated_at = now()
		WHERE collective_id = $1 AND partner_id = $2 AND active
	`, collectiveID, partnerID); err != nil {
		return "", err
	}
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO schedule_feed_tokens (collective_id, partner_id, token_hash)
		VALUES ($1, $2, $3)
		RETURNING id::text
	`, collectiveID, partnerID, tokenHash).Scan(&id); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func (s PgxStore) LookupFeedToken(ctx context.Context, tokenHash string) (FeedToken, error) {
	var t FeedToken
	err := s.Pool.QueryRow(ctx, `
		SELECT t.id::text, t.collective_id::text, t.partner_id::text
		FROM schedule_feed_tokens t
		JOIN partners p ON p.id = t.partner_id
		WHERE t.token_hash = $1 AND t.active AND p.deactivated_at IS NULL
	`, tokenHash).Scan(&t.ID, &t.CollectiveID, &t.PartnerID)
	return t, err
}

func (s PgxStore) ListFeedBookings(ctx context.Context, collectiveID, bookeeID string, horizonEnd time.Time) ([]BookingSummary, error) {
	rows, err := s.Pool.Query(ctx, bookingSummarySelect+`
		WHERE collective_id = $1 AND bookee_partner_id = $2
		  AND status IN ('confirmed', 'cancelled')
		  AND starts_at < $3
		ORDER BY starts_at
	`, collectiveID, bookeeID, horizonEnd)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookingSummary{}
	for rows.Next() {
		v, err := scanBookingSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) BookingConflict(ctx context.Context, collectiveID, bookeeID, excludeBookingID string, starts, ends time.Time) (bool, error) {
	var conflict bool
	// Live bookings use the same lazy-expiry predicate as BusyBookings so a
	// stale hold never blocks a confirm. Blocking exceptions compare on the
	// booking's UTC calendar dates (exceptions are date-only, ADR-0162 §5).
	// external_busy_intervals joins the check in S4 (epic #494 item 4): the
	// hold->confirm re-check now also re-reads whatever the calendar poll last
	// saw, converting a stale-poll race into a visible decline rather than a
	// silent double-booking (ADR-0162 §1).
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM bookings
			WHERE collective_id = $1 AND bookee_partner_id = $2
			  AND ($3::uuid IS NULL OR id <> $3::uuid)
			  AND starts_at < $5 AND ends_at > $4
			  AND (status = 'confirmed'
			       OR (status = 'hold' AND created_at > now() - make_interval(hours => $6)))
		) OR EXISTS (
			SELECT 1 FROM availability_exceptions
			WHERE collective_id = $1 AND partner_id = $2 AND kind = 'block'
			  AND start_date <= ($5 AT TIME ZONE 'UTC')::date
			  AND end_date   >= ($4 AT TIME ZONE 'UTC')::date
		) OR EXISTS (
			SELECT 1 FROM external_busy_intervals
			WHERE collective_id = $1 AND partner_id = $2
			  AND starts_at < $5 AND ends_at > $4
		)
	`, collectiveID, bookeeID, nullableUUID(excludeBookingID), starts, ends, scheduleHoldExpiryHours).Scan(&conflict)
	return conflict, err
}

// ErrCalendarDisconnected means the calendar was removed while it was being
// checked, so what the check read must not be written.
var ErrCalendarDisconnected = errors.New("calendar integration is disconnected")

// ReplaceExternalBusyIntervals implements the replace-on-poll write (ADR-0162
// §7): a partner+source's rows are deleted and re-inserted in one
// transaction, so a stale or failed poll can only ever widen or narrow the
// busy window, never leave orphaned intervals behind.
//
// The transaction first locks the integration row, so that no busy time
// outlives a disconnect. A disconnect already committed leaves no row and
// nothing is written; a later one waits for this commit, and the purge that
// follows it removes what was written.
func (s PgxStore) ReplaceExternalBusyIntervals(ctx context.Context, collectiveID, partnerID, source string, intervals []BusyInterval) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var connected int
	err = tx.QueryRow(ctx, `
		SELECT 1 FROM integrations
		WHERE collective_id = $1 AND partner_id = $2 AND kind || ':' || id::text = $3
		FOR KEY SHARE
	`, collectiveID, partnerID, source).Scan(&connected)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCalendarDisconnected
	}
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM external_busy_intervals WHERE collective_id = $1 AND partner_id = $2 AND source = $3
	`, collectiveID, partnerID, source); err != nil {
		return err
	}
	for _, iv := range intervals {
		if _, err := tx.Exec(ctx, `
			INSERT INTO external_busy_intervals (collective_id, partner_id, source, starts_at, ends_at)
			VALUES ($1, $2, $3, $4, $5)
		`, collectiveID, partnerID, source, iv.StartsAt, iv.EndsAt); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// PurgeExternalBusyIntervals removes every busy interval a source ever wrote
// for a partner — the disconnect side effect (epic #494 item 3): a removed
// calendar integration must not leave stale busy data blocking slots forever.
func (s PgxStore) PurgeExternalBusyIntervals(ctx context.Context, collectiveID, partnerID, source string) error {
	_, err := s.Pool.Exec(ctx, `
		DELETE FROM external_busy_intervals WHERE collective_id = $1 AND partner_id = $2 AND source = $3
	`, collectiveID, partnerID, source)
	return err
}

// ExpireAllStaleHolds flips every hold past scheduleHoldExpiryHours to
// 'expired', across every collective — the active sweep epic #494 item 6
// asks for, riding the calendar poll loop's own cadence rather than a
// dedicated ticker. GetBooking/BusyBookings/BookingConflict already apply the
// same cutoff lazily, so this sweep only makes the status visible sooner; it
// changes no decision any read path wasn't already making.
func (s PgxStore) ExpireAllStaleHolds(ctx context.Context) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE bookings SET status = 'expired', updated_at = now()
		WHERE status = 'hold' AND created_at <= now() - make_interval(hours => $1)
	`, scheduleHoldExpiryHours)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) PartnerDisplayNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, COALESCE(NULLIF(display_name, ''), username) FROM partners WHERE id = ANY($1)
	`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, handle string
		if err := rows.Scan(&id, &handle); err != nil {
			return nil, err
		}
		out[id] = handle
	}
	return out, rows.Err()
}
