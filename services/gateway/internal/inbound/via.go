package inbound

import "time"

// Via is the integration whose secret verified a delivery. It decides which
// bindings the delivery may reach (its own) and which handles it may map
// (ADR-0093). The zero value has no id: it reaches nothing.
type Via struct {
	IntegrationID   string
	CollectiveOwned bool
	OwnerPartnerID  string // the owner of a personal integration
}

// Origin is the record a stored row keeps of what it arrived through.
func (v Via) Origin() Origin {
	return Origin{IntegrationID: v.IntegrationID, Personal: !v.CollectiveOwned, OwnerPartnerID: v.OwnerPartnerID}
}

// Origin is stored on the row, so the rule survives a rebind and the deletion
// of the integration. The zero value (a row that did not arrive through a
// personal integration) restricts nothing.
type Origin struct {
	IntegrationID  string
	Personal       bool
	OwnerPartnerID string
	// At is when the row was stored. Set on reads only: it decides whose proof
	// of a handle applies to the row.
	At time.Time
}

// Ref is the question read-time resolution asks about a row's external handle.
func (o Origin) Ref(address string) ExternalAuthorRef {
	return ExternalAuthorRef{IntegrationID: o.IntegrationID, Address: address, At: o.At}
}

// MayMap reports whether the row's external handle may be shown as partnerID:
// through a personal integration, only as that integration's owner (ADR-0135).
func (o Origin) MayMap(partnerID string) bool {
	return !o.Personal || (o.OwnerPartnerID != "" && o.OwnerPartnerID == partnerID)
}
