package main

// slaBreachParties computes who owes the overdue turn and who is waiting on it
// for a consultancy SLA breach (ADR-0052). The owing party is the one who is
// NOT the last actor; the waiting party is the last actor. lastAuthor is the
// latest turn's author, or nil before any turn — in which case the client was
// the last actor (they accepted) and the provider owes the first turn.
//
// Pure + table-tested; detectSLABreaches (DB-coupled, in main.go) calls it.
func slaBreachParties(provider, client string, lastAuthor *string) (owing, waiting string) {
	// Default: last actor is the client (true before any turn, since acceptance
	// is the client's action), so the provider owes.
	owing, waiting = provider, client
	if lastAuthor != nil && *lastAuthor == provider {
		owing, waiting = client, provider
	}
	return owing, waiting
}
