package main

import (
	"net/http"
	"testing"
	"time"
)

// deadlineWriter is a ResponseWriter that records SetWriteDeadline calls, so the
// test can prove the controller reached it through statusWriter's Unwrap.
type deadlineWriter struct {
	http.ResponseWriter
	writeDeadlineSet bool
}

func (d *deadlineWriter) SetWriteDeadline(time.Time) error {
	d.writeDeadlineSet = true
	return nil
}

// statusWriter must expose its wrapped writer via Unwrap so
// http.NewResponseController can walk to the underlying connection and set a
// per-request deadline. Without Unwrap the controller stops at statusWriter and
// SetWriteDeadline returns ErrNotSupported — which silently kept the slow
// concierge ask under the 10s WriteTimeout and blanked answers (the regression
// this guards against).
func TestStatusWriterUnwrapReachesDeadline(t *testing.T) {
	inner := &deadlineWriter{}
	sw := &statusWriter{ResponseWriter: inner, status: 200}

	if err := http.NewResponseController(sw).SetWriteDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("SetWriteDeadline through statusWriter: %v", err)
	}
	if !inner.writeDeadlineSet {
		t.Fatal("controller did not reach the underlying writer — Unwrap chain broken")
	}
}
