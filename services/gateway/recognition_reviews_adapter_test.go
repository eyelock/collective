package main

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/review"
)

func TestRecognitionReviewsAdapter(t *testing.T) {
	t.Run("projects ReviewThreadSummary rows down to recognition.Review", func(t *testing.T) {
		fake := &fakeReviewStore{list: []review.ReviewThreadSummary{
			{ID: "t1", Status: "open"},
			{ID: "t2", Status: "resolved"},
		}}
		a := recognitionReviewsAdapter{store: fake}
		out, err := a.ListReviews(context.Background(), "collective-1", "partner-1", "", 10, 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out) != 2 {
			t.Fatalf("len(out) = %d, want 2", len(out))
		}
		if out[0].Status != "open" || out[1].Status != "resolved" {
			t.Errorf("projection mismatch: %+v", out)
		}
	})

	t.Run("empty store list → empty slice, no error", func(t *testing.T) {
		fake := &fakeReviewStore{}
		a := recognitionReviewsAdapter{store: fake}
		out, err := a.ListReviews(context.Background(), "collective-1", "partner-1", "", 10, 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out) != 0 {
			t.Errorf("len(out) = %d, want 0", len(out))
		}
	})

	t.Run("store error propagates", func(t *testing.T) {
		wantErr := errors.New("db down")
		fake := &fakeReviewStore{listErr: wantErr}
		a := recognitionReviewsAdapter{store: fake}
		out, err := a.ListReviews(context.Background(), "collective-1", "partner-1", "", 10, 0)
		if !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
		if out != nil {
			t.Errorf("out = %+v, want nil on error", out)
		}
	})
}
