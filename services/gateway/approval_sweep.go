// An approval is claimed before its run starts (ADR-0197), so a gateway that
// stops during a run leaves a row approved with no result. Nothing else would
// close it, and the caller would wait for an answer that cannot come.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"github.com/eyelock/collective/services/gateway/internal/pending"
)

const (
	// approvalRunLostAfter is how long after its claim a run with no result is
	// taken to be lost. It is well past modelRunTimeout, so that a run another
	// gateway still holds is left alone.
	approvalRunLostAfter  = modelRunTimeout + 3*time.Minute
	approvalSweepInterval = time.Minute
	approvalSweepBatch    = 100
)

// ApprovalSweepArgs is the River periodic job payload; the sweep reads what is
// due from the database each time.
type ApprovalSweepArgs struct{}

// Kind is River's job-type discriminator.
func (ApprovalSweepArgs) Kind() string { return "approval_sweep" }

// ApprovalSweepWorker records approved runs that were lost.
type ApprovalSweepWorker struct {
	river.WorkerDefaults[ApprovalSweepArgs]
	srv *server
}

// Work runs one sweep.
func (w *ApprovalSweepWorker) Work(ctx context.Context, _ *river.Job[ApprovalSweepArgs]) error {
	return w.srv.sweepLostApprovals(ctx)
}

// sweepLostApprovals records each lost run as cancelled, which tells the caller
// to ask again. Nothing is metered: the run's usage was lost with it.
func (s *server) sweepLostApprovals(ctx context.Context) error {
	lost, err := s.pending.ListUnrecorded(ctx, approvalRunLostAfter, approvalSweepBatch)
	if err != nil {
		return fmt.Errorf("list unrecorded approvals: %w", err)
	}
	var errs []error
	for _, rec := range lost {
		if err := s.recordLostApproval(ctx, rec); err != nil {
			errs = append(errs, fmt.Errorf("record lost approval %s: %w", rec.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *server) recordLostApproval(ctx context.Context, rec pending.Record) error {
	outboxID := uuid.New().String()
	agent := registryAgent{ID: rec.AgentID, Name: rec.AgentName, OwnerPartner: rec.OwnerPartner}
	body, _ := json.Marshal(map[string]any{
		"pending_id": rec.ID,
		"error":      "the run was interrupted before its result was recorded",
	})
	payload := s.gateEvent(outboxID, rec.CollectiveID, rec.CallerPartner, agent, rec.OwnerPartner,
		rec.EngagementLevel, statusCancelled, rec.RequestPayload, body, time.Now().UTC().Format(time.RFC3339Nano))
	affected, err := s.pending.RecordResult(ctx, rec.CollectiveID, rec.ID, outboxID, payload)
	if err != nil {
		return err
	}
	if affected > 0 {
		s.logger.Warn("approved run was lost; recorded as cancelled", "pending_id", rec.ID, "owner", rec.OwnerPartner)
	}
	return nil
}
