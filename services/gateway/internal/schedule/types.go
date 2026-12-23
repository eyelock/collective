// Package schedule is the Schedule domain (ADR-0162, the fourth ADR-0066
// spine): availability CRUD, bookable-slot computation, the booking lifecycle
// (hold -> confirmed | declined | expired | cancelled), the agent-mediated
// and auto-confirm notches, calendar-integration polling, and the ICS
// output. Extracted verbatim from services/gateway's flat package (ADR-0178
// Part 1 Tier 1) — same routes, same tables, same River-adjacent poll loop,
// same behavior; only the package boundary moved.
package schedule

import "time"

// scheduleHoldExpiryHours is OQ2's hard-coded constant (epic #494: constants,
// not settings). A hold older than the expiry is lazily treated as expired at
// read/confirm time — there is no sweeper yet (S4's poll loop may add one).
const scheduleHoldExpiryHours = 72

// scheduleFeedHorizonDays is OQ4's hard-coded constant (epic #494: constants,
// not settings) — the outbound iCal feed (S3) includes confirmed/cancelled
// bookings up to this many days out, matching S4's planned busy-poll horizon
// so a partner's feed and Collective's own view of their busy time agree.
const scheduleFeedHorizonDays = 60

// slotHorizonDays caps a slots query: nobody browses further ahead than the
// external-busy horizon S4 maintains (epic #494 OQ4: 60 days).
const slotHorizonDays = 60

// scheduleMinLeadTimeHours is OQ2/OQ4's hard-coded minimum notice before a
// bookable slot (epic #494: constants, not settings, in v1) — enforced in
// slot computation itself, not as a separate validation step, so "list slots"
// and "is this exact range still free" (booking create, confirm re-check)
// can never disagree about what counts as bookable.
const scheduleMinLeadTimeHours = 24

// previewLimit truncates notification previews, matching the notifier's
// review/consultancy convention.
const previewLimit = 200

// validSourceKinds are the collaboration kinds a booking may link to (ADR-0073
// paired source_kind/source_id). Deliberately duplicated from
// handlers_tickets.go's validTaskSourceKinds (package main) rather than
// imported — it's a 3-entry constant vocabulary, not live state, and
// importing across an unrelated domain boundary for it would cost more than
// the duplication.
var validSourceKinds = map[string]bool{"review": true, "consultancy": true, "discussion": true}

// nullableUUID returns nil for "" (-> SQL NULL) and the string otherwise. pgx
// casts the string to uuid via the column type. Deliberately duplicated from
// ticket_store.go (package main) — a one-line SQL-null helper, not worth an
// import across domains for.
func nullableUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func truncatePreview(s string) string {
	if len(s) > previewLimit {
		return s[:previewLimit]
	}
	return s
}

// AvailabilityWindow is one weekly window a partner authors.
type AvailabilityWindow struct {
	ID        string `json:"window_id"`
	PartnerID string `json:"partner_id"`
	Weekday   int    `json:"weekday"` // 0=Sunday .. 6=Saturday
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	Timezone  string `json:"timezone"`
}

// AvailabilityException is one dated block/open override.
type AvailabilityException struct {
	ID        string `json:"exception_id"`
	PartnerID string `json:"partner_id"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Kind      string `json:"kind"` // "block" | "open"
	Note      string `json:"note,omitempty"`
}

// ScheduleSettings is a partner's slot duration + confirmation dial notch.
type ScheduleSettings struct {
	PartnerID           string `json:"partner_id"`
	SlotDurationMinutes int    `json:"slot_duration_minutes"`
	ConfirmationMode    string `json:"confirmation_mode"`
	// AgentID is only meaningful while ConfirmationMode == "agent" (ADR-0162
	// S5) — resolved and stored by the settings handler itself, never trusted
	// from the client, so a later grant revocation can't be spoofed by a stale
	// request. The per-relationship policy sub-level (answer_only /
	// confirm_within_policy, OQ7) is NOT here — it lives in
	// schedule_agent_relationship_policies, keyed by bookee x booker.
	AgentID string `json:"agent_id,omitempty"`
}

// Slot is one bookable, discrete slot of a bookee's configured duration.
type Slot struct {
	StartsAt string `json:"starts_at"`
	EndsAt   string `json:"ends_at"`
}

// BookingSummary is the read projection of one booking.
type BookingSummary struct {
	ID              string `json:"booking_id"`
	BookerPartnerID string `json:"booker_partner_id"`
	BookeePartnerID string `json:"bookee_partner_id"`
	StartsAt        string `json:"starts_at"`
	EndsAt          string `json:"ends_at"`
	Status          string `json:"status"`
	Purpose         string `json:"purpose"`
	SourceKind      string `json:"source_kind,omitempty"`
	SourceID        string `json:"source_id,omitempty"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	// EscalatedToHuman is the §2 fail-open invariant made durable (ADR-0162
	// S5): once set for this booking it never reverts, regardless of later
	// policy changes — the requester's "ask for a human" is a one-way door.
	EscalatedToHuman bool `json:"escalated_to_human"`
	// ConfirmedByAgentID is set only when the confirm-within-policy path
	// issued the decision — the audit trail (ADR-0168's owner-attributed
	// convention applied to bookings). Empty for every human/system decision.
	ConfirmedByAgentID string `json:"confirmed_by_agent_id,omitempty"`
}

// BookingMessage is one turn in the requester<->agent<->bookee Q&A thread on
// a hold (ADR-0162 S5). AgentID is set only for sender_kind="agent" rows — a
// reply is always attributable to the agent, never silently to the bookee.
type BookingMessage struct {
	ID              string `json:"message_id"`
	BookingID       string `json:"booking_id"`
	SenderKind      string `json:"sender_kind"` // "requester" | "bookee" | "agent"
	SenderPartnerID string `json:"sender_partner_id,omitempty"`
	AgentID         string `json:"agent_id,omitempty"`
	Body            string `json:"body"`
	CreatedAt       string `json:"created_at"`
}

// RelationshipAgentPolicy is one bookee->booker override row (OQ7's settled
// grain). A relationship with no row behaves as "answer_only" — callers must
// not construct one of these to mean the default; GetAgentPolicyLevel already
// returns the default when no row exists.
type RelationshipAgentPolicy struct {
	BookerPartnerID string `json:"booker_partner_id"`
	Level           string `json:"level"`
}

// AgentModeHold is one row of the agent-mediated sweep's input set: a live
// hold whose bookee is currently in confirmation_mode="agent".
type AgentModeHold struct {
	CollectiveID string
	Booking      BookingSummary
	AgentID      string
}

// FeedToken is the non-secret view of a schedule_feed_tokens row — never the
// raw token, which is returned exactly once at creation/rotation and then
// discarded (only its hash is persisted).
type FeedToken struct {
	ID           string
	CollectiveID string
	PartnerID    string
}

// bookingInsert holds the fields for creating a new booking hold.
type bookingInsert struct {
	BookingID       string
	CollectiveID    string
	BookerPartnerID string
	BookeePartnerID string
	StartsAt        time.Time
	EndsAt          time.Time
	Purpose         string
	SourceKind      string
	SourceID        string
	OutboxID        string
}

// scheduleEvent is one notifier feed row (schedule_events) — the recipient is
// computed by the handler because only it knows who the counterparty is.
type scheduleEvent struct {
	EventType          string // 'hold' | 'confirmed' | 'declined' | 'cancelled'
	RecipientPartnerID string
	Preview            string
}

// bookingFilter holds the optional list filters for ListBookings.
// InvolvedPartnerID selects bookings where the partner is booker OR bookee —
// the caller-scoped default view (visibility by identity, ADR-0099).
type bookingFilter struct {
	InvolvedPartnerID string
	BookerPartnerID   string
	BookeePartnerID   string
	Status            string
}

// BusyInterval is the store-level shape of one flattened external busy
// period — mirrors domain/schedule.BusyInterval so this package's store has
// no import on the adapter contract package; calendar_adapters.go converts
// between the two.
type BusyInterval struct {
	StartsAt time.Time
	EndsAt   time.Time
}

// CalendarIntegrationRow is one live ical/caldav integration due for polling.
// Mirrors package main's calendarIntegrationRow (partner_integration_store.go)
// field-for-field — a separate named type because that one is unexported and
// main is not importable; main.go's composition root converts between them.
type CalendarIntegrationRow struct {
	ID                      string
	CollectiveID            string
	PartnerID               string
	Kind                    string
	Creds                   map[string]string
	ConsecutivePollFailures int
}
