// Package schedule defines the ScheduleAdapter contract that every calendar
// integration satisfies (ADR-0162 §7, the fourth ADR-0066 spine after
// Discuss / Tasks / Store).
//
// Symmetric to the task package: "Drive" methods are called by the gateway
// after the spine write (fan out a confirmed booking to an external
// calendar); "Observe" describes inbound events whose origin is the external
// system (busy-interval polls). No adapter implements this contract yet — S1
// is spine-only, human-confirm path; iCal/CalDAV adapters land in S4.
package schedule

import (
	"context"
	"errors"
	"time"

	"github.com/eyelock/collective/domain/contract"
)

// ErrUnsupported is returned by adapters for verbs they cannot meaningfully
// implement (e.g. an iCal feed is read-only inbound; it cannot Drive a write).
// The framework treats it as a no-op, not a failure.
var ErrUnsupported = errors.New("verb not supported by this adapter")

// ScheduleAdapter is the contract every calendar integration satisfies.
// Adding an adapter (iCal feed, CalDAV) means writing a new type that
// implements this interface and registering it.
type ScheduleAdapter interface {
	// Type returns the discriminator slug ("ical" | "caldav").
	Type() string

	// ListContainers returns the adapter's calendar layer (one entry per
	// calendar the credential can see) for binding-selection UX.
	ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error)

	// --- Drive (Collective-origin) ---

	// PublishBooking mirrors a confirmed booking out to the external calendar
	// (per-booking .ics / outbound feed refresh). Adapters that are inbound-only
	// (a busy-interval poll with no publish surface) return ErrUnsupported.
	PublishBooking(ctx context.Context, req PublishBookingRequest) (contract.ExternalRef, error)
	// RetractBooking removes a previously published booking from the external
	// calendar (the booking was cancelled or declined after publish).
	RetractBooking(ctx context.Context, req contract.ExternalRef) error

	// --- Observe (external-origin) ---

	// StartIngress begins the adapter's poll loop, flattening the external
	// calendar into busy intervals over the bounded horizon (ADR-0162 §5) and
	// writing them through the SpineWriter. Read-only adapters (iCal feed,
	// CalDAV in v1) only ever call ReplaceBusyIntervals.
	StartIngress(ctx context.Context, sw SpineWriter) error
}

// SpineWriter is the callback interface the framework passes to adapters at
// StartIngress time.
type SpineWriter interface {
	// ReplaceBusyIntervals swaps a partner+source's external_busy_intervals in
	// one operation (replace-on-poll, ADR-0162 §7) — a stale poll can only
	// widen or narrow the busy window, never leave orphaned intervals behind.
	ReplaceBusyIntervals(ctx context.Context, partner contract.PartnerRef, source string, intervals []BusyInterval) error
}

// BusyInterval is one flattened busy period from an external calendar.
// Always UTC-normalised on the wire; the adapter is responsible for
// expanding any source-side recurrence before handing intervals to the spine
// (RRULEs are never stored or evaluated in the spine, ADR-0162 §5).
type BusyInterval struct {
	StartsAt time.Time
	EndsAt   time.Time
}

// PublishBookingRequest carries a confirmed booking out to an adapter for
// calendar publication (.ics generation, outbound feed inclusion).
type PublishBookingRequest struct {
	SpineID      string
	CollectiveID string
	Booker       contract.PartnerRef
	Bookee       contract.PartnerRef
	StartsAt     time.Time
	EndsAt       time.Time
	Purpose      string
	Metadata     *contract.Metadata
}
