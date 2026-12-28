package outboxemit

// A caller can leave before a run has been answered. What the run did and
// spent is still recorded (ADR-0195, ADR-0196).

import (
	"context"
	"errors"
	"time"
)

const (
	// StatusCancelled is the interaction status of a run whose caller left
	// before it was answered.
	StatusCancelled = "cancelled"
	// recordTimeout bounds writing the record once the request no longer does.
	recordTimeout = 10 * time.Second
)

// CallerLeft reports whether ctx was cancelled, as opposed to running out of
// time.
func CallerLeft(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.Canceled)
}

// RecordContext is what a run is recorded with: the request's values without
// its cancellation.
func RecordContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
}
