package schedule

import (
	"context"
	"time"
)

// fakeStore is the full Store fake shared by every test file in this
// package.

type fakeStore struct {
	windows    []AvailabilityWindow
	exceptions []AvailabilityException
	settings   ScheduleSettings
	busy       []Slot
	external   []Slot

	booking BookingSummary
	getErr  error
	list    []BookingSummary

	conflict bool

	createdBooking *bookingInsert
	createdEvent   *scheduleEvent
	transitionTo   string
	transitionEv   *scheduleEvent
	transitionN    int64

	createdWindow    *AvailabilityWindow
	createdException *AvailabilityException
	upserted         *ScheduleSettings
	deleteN          int64

	feedToken        FeedToken
	feedTokenErr     error
	createdTokenHash string
	rotatedTokenHash string
	feedBookings     []BookingSummary

	transitionAgentID string // last confirmedByAgentID passed to TransitionBooking

	escalateN     int64
	escalatedID   string
	recordedEvent *scheduleEvent

	messages        []BookingMessage
	createdMessage  *BookingMessage
	createMessageID string

	agentPolicies    []RelationshipAgentPolicy
	agentPolicyLevel string // GetAgentPolicyLevel's canned answer ("" => defaults to answer_only, same as the real store)
	upsertedPolicy   *RelationshipAgentPolicy
	deletedPolicyN   int64

	grantedAgentID string
	grantedAgentOK bool
	agentGrantOK   bool
	grantSetN      int64
	grantSetTo     bool

	agentModeHolds []AgentModeHold

	displayNames    map[string]string
	displayNamesErr error

	// Error injection — every field below is nil in the happy path; a set
	// value forces the matching store method to fail, exercising the
	// handlers' internal-error branches.
	resolveGrantedAgentErr error
	setGrantErr            error
	listPoliciesErr        error
	upsertPolicyErr        error
	deletePolicyErr        error
	escalateErr            error
	recordEventErr         error
	createMessageErr       error
	listMessagesErr        error
	agentModeHoldsErr      error
	agentGrantCheckErr     error
	agentPolicyLevelErr    error
	bookingConflictErr     error
	transitionErr          error
	windowsErr             error
	exceptionsErr          error
	settingsErr            error
	createWindowErr        error
	deleteWindowErr        error
	createExceptionErr     error
	deleteExceptionErr     error
	upsertSettingsErr      error
	createBookingErr       error
	listBookingsErr        error
	feedBookingsErr        error
	createFeedTokenErr     error
	rotateFeedTokenErr     error
	replaceExternalErr     error
	replacedIntervals      []BusyInterval
	expireAllErr           error
	expireAllN             int64
}

func (f *fakeStore) ListWindows(_ context.Context, _, _ string) ([]AvailabilityWindow, error) {
	if f.windowsErr != nil {
		return nil, f.windowsErr
	}
	return f.windows, nil
}
func (f *fakeStore) CreateWindow(_ context.Context, _, _ string, w AvailabilityWindow) (string, error) {
	if f.createWindowErr != nil {
		return "", f.createWindowErr
	}
	f.createdWindow = &w
	return "w-new", nil
}
func (f *fakeStore) DeleteWindow(_ context.Context, _, _, _ string) (int64, error) {
	if f.deleteWindowErr != nil {
		return 0, f.deleteWindowErr
	}
	return f.deleteN, nil
}
func (f *fakeStore) ListExceptions(_ context.Context, _, _ string, _, _ time.Time) ([]AvailabilityException, error) {
	if f.exceptionsErr != nil {
		return nil, f.exceptionsErr
	}
	return f.exceptions, nil
}
func (f *fakeStore) CreateException(_ context.Context, _, _ string, e AvailabilityException) (string, error) {
	if f.createExceptionErr != nil {
		return "", f.createExceptionErr
	}
	f.createdException = &e
	return "e-new", nil
}
func (f *fakeStore) DeleteException(_ context.Context, _, _, _ string) (int64, error) {
	if f.deleteExceptionErr != nil {
		return 0, f.deleteExceptionErr
	}
	return f.deleteN, nil
}
func (f *fakeStore) GetSettings(_ context.Context, _, partnerID string) (ScheduleSettings, error) {
	if f.settingsErr != nil {
		return ScheduleSettings{}, f.settingsErr
	}
	s := f.settings
	if s.SlotDurationMinutes == 0 {
		s = ScheduleSettings{PartnerID: partnerID, SlotDurationMinutes: 60, ConfirmationMode: "human"}
	}
	return s, nil
}
func (f *fakeStore) UpsertSettings(_ context.Context, _, _ string, s ScheduleSettings) error {
	if f.upsertSettingsErr != nil {
		return f.upsertSettingsErr
	}
	f.upserted = &s
	return nil
}
func (f *fakeStore) BusyBookings(_ context.Context, _, _ string, _, _ time.Time) ([]Slot, error) {
	return f.busy, nil
}
func (f *fakeStore) BusyExternalIntervals(_ context.Context, _, _ string, _, _ time.Time) ([]Slot, error) {
	return f.external, nil
}
func (f *fakeStore) CreateBooking(_ context.Context, b bookingInsert, _ []byte, ev scheduleEvent) error {
	if f.createBookingErr != nil {
		return f.createBookingErr
	}
	f.createdBooking = &b
	f.createdEvent = &ev
	return nil
}
func (f *fakeStore) GetBooking(_ context.Context, _, _ string) (BookingSummary, error) {
	return f.booking, f.getErr
}
func (f *fakeStore) ListBookings(_ context.Context, _ string, _ bookingFilter, _ int) ([]BookingSummary, error) {
	if f.listBookingsErr != nil {
		return nil, f.listBookingsErr
	}
	return f.list, nil
}
func (f *fakeStore) TransitionBooking(_ context.Context, _, _, _, toStatus, _ string, _ []byte, ev scheduleEvent, confirmedByAgentID string) (int64, error) {
	if f.transitionErr != nil {
		return 0, f.transitionErr
	}
	f.transitionTo = toStatus
	f.transitionEv = &ev
	f.transitionAgentID = confirmedByAgentID
	return f.transitionN, nil
}
func (f *fakeStore) EscalateToHuman(_ context.Context, _, bookingID string) (int64, error) {
	if f.escalateErr != nil {
		return 0, f.escalateErr
	}
	f.escalatedID = bookingID
	return f.escalateN, nil
}
func (f *fakeStore) CreateBookingMessage(_ context.Context, _ string, m BookingMessage) (string, error) {
	if f.createMessageErr != nil {
		return "", f.createMessageErr
	}
	f.createdMessage = &m
	f.messages = append(f.messages, m)
	return f.createMessageID, nil
}
func (f *fakeStore) ListBookingMessages(_ context.Context, _, _ string) ([]BookingMessage, error) {
	if f.listMessagesErr != nil {
		return nil, f.listMessagesErr
	}
	return f.messages, nil
}
func (f *fakeStore) RecordScheduleEvent(_ context.Context, _, _ string, ev scheduleEvent) error {
	if f.recordEventErr != nil {
		return f.recordEventErr
	}
	f.recordedEvent = &ev
	return nil
}
func (f *fakeStore) GetAgentPolicyLevel(_ context.Context, _, _, _ string) (string, error) {
	if f.agentPolicyLevelErr != nil {
		return "", f.agentPolicyLevelErr
	}
	if f.agentPolicyLevel == "" {
		return "answer_only", nil
	}
	return f.agentPolicyLevel, nil
}
func (f *fakeStore) UpsertAgentPolicy(_ context.Context, _, bookeeID, bookerID, level string) error {
	if f.upsertPolicyErr != nil {
		return f.upsertPolicyErr
	}
	f.upsertedPolicy = &RelationshipAgentPolicy{BookerPartnerID: bookerID, Level: level}
	_ = bookeeID
	return nil
}
func (f *fakeStore) DeleteAgentPolicy(_ context.Context, _, _, _ string) (int64, error) {
	if f.deletePolicyErr != nil {
		return 0, f.deletePolicyErr
	}
	return f.deletedPolicyN, nil
}
func (f *fakeStore) ListAgentPolicies(_ context.Context, _, _ string) ([]RelationshipAgentPolicy, error) {
	if f.listPoliciesErr != nil {
		return nil, f.listPoliciesErr
	}
	return f.agentPolicies, nil
}
func (f *fakeStore) ResolveGrantedAgent(_ context.Context, _, _ string) (string, bool, error) {
	if f.resolveGrantedAgentErr != nil {
		return "", false, f.resolveGrantedAgentErr
	}
	return f.grantedAgentID, f.grantedAgentOK, nil
}
func (f *fakeStore) AgentHasScheduleGrant(_ context.Context, _, _ string) (bool, error) {
	if f.agentGrantCheckErr != nil {
		return false, f.agentGrantCheckErr
	}
	return f.agentGrantOK, nil
}
func (f *fakeStore) SetAgentScheduleGrant(_ context.Context, _, agentID, _ string, granted bool) (int64, error) {
	if f.setGrantErr != nil {
		return 0, f.setGrantErr
	}
	f.grantedAgentID = agentID
	f.grantSetTo = granted
	return f.grantSetN, nil
}
func (f *fakeStore) ListAgentModeHolds(_ context.Context) ([]AgentModeHold, error) {
	if f.agentModeHoldsErr != nil {
		return nil, f.agentModeHoldsErr
	}
	return f.agentModeHolds, nil
}
func (f *fakeStore) BookingConflict(_ context.Context, _, _, _ string, _, _ time.Time) (bool, error) {
	if f.bookingConflictErr != nil {
		return false, f.bookingConflictErr
	}
	return f.conflict, nil
}
func (f *fakeStore) GetActiveFeedToken(_ context.Context, _, _ string) (FeedToken, error) {
	return f.feedToken, f.feedTokenErr
}
func (f *fakeStore) CreateFeedToken(_ context.Context, _, _, tokenHash string) (string, error) {
	if f.createFeedTokenErr != nil {
		return "", f.createFeedTokenErr
	}
	f.createdTokenHash = tokenHash
	return "tok-new", nil
}
func (f *fakeStore) RotateFeedToken(_ context.Context, _, _, tokenHash string) (string, error) {
	if f.rotateFeedTokenErr != nil {
		return "", f.rotateFeedTokenErr
	}
	f.rotatedTokenHash = tokenHash
	return "tok-rotated", nil
}
func (f *fakeStore) LookupFeedToken(_ context.Context, _ string) (FeedToken, error) {
	return f.feedToken, f.feedTokenErr
}
func (f *fakeStore) ListFeedBookings(_ context.Context, _, _ string, _ time.Time) ([]BookingSummary, error) {
	if f.feedBookingsErr != nil {
		return nil, f.feedBookingsErr
	}
	return f.feedBookings, nil
}
func (f *fakeStore) ReplaceExternalBusyIntervals(_ context.Context, _, _, _ string, intervals []BusyInterval) error {
	if f.replaceExternalErr != nil {
		return f.replaceExternalErr
	}
	f.replacedIntervals = intervals
	return nil
}
func (f *fakeStore) PurgeExternalBusyIntervals(_ context.Context, _, _, _ string) error {
	return nil
}
func (f *fakeStore) ExpireAllStaleHolds(_ context.Context) (int64, error) {
	if f.expireAllErr != nil {
		return 0, f.expireAllErr
	}
	return f.expireAllN, nil
}

func (f *fakeStore) PartnerDisplayNames(_ context.Context, ids []string) (map[string]string, error) {
	if f.displayNamesErr != nil {
		return nil, f.displayNamesErr
	}
	if f.displayNames == nil {
		return map[string]string{}, nil
	}
	out := map[string]string{}
	for _, id := range ids {
		if handle, ok := f.displayNames[id]; ok {
			out[id] = handle
		}
	}
	return out, nil
}

// tueWindow is a Tuesday 09:00–12:00 UTC weekly window; 2030-07-02 is a Tuesday.
func tueWindow() []AvailabilityWindow {
	return []AvailabilityWindow{{ID: "w1", Weekday: 2, StartTime: "09:00:00", EndTime: "12:00:00", Timezone: "UTC"}}
}

func holdBooking(status string) BookingSummary {
	return BookingSummary{
		ID: vUUID, BookerPartnerID: schedBooker, BookeePartnerID: schedBookee,
		StartsAt: "2030-07-02T09:00:00Z", EndsAt: "2030-07-02T10:00:00Z",
		Status: status, Purpose: "Kick-off chat",
	}
}
