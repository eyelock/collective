// recognition_reviews_adapter.go — composition-root glue between
// internal/recognition.Reviews (a narrow, locally-defined interface) and
// internal/review.Store.ListReviews, which returns review.ReviewThreadSummary.
// Nothing but a field projection — recognition only ever reads .Status.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/recognition"
	"github.com/eyelock/collective/services/gateway/internal/review"
)

type recognitionReviewsAdapter struct {
	store review.Store
}

func (a recognitionReviewsAdapter) ListReviews(ctx context.Context, collectiveID, partnerID, statusFilter string, limit, offset int) ([]recognition.Review, error) {
	rows, err := a.store.ListReviews(ctx, collectiveID, partnerID, statusFilter, limit, offset)
	if err != nil {
		return nil, err
	}
	out := make([]recognition.Review, 0, len(rows))
	for _, r := range rows {
		out = append(out, recognition.Review{Status: r.Status})
	}
	return out, nil
}
