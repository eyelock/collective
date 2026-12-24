package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	emailadapter "github.com/eyelock/collective/adapters/email"
)

func TestDrainIMAPInbound_NotConfigured(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Zero Config → PollIMAP returns nil, nil → 0 processed, no error.
	n, err := drainIMAPInbound(context.Background(), logger, nil, emailadapter.Config{}, "", nil, inboundMailbox{})
	if err != nil || n != 0 {
		t.Errorf("drainIMAPInbound(zero) = %d, %v; want 0, nil", n, err)
	}
}
