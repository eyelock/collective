// adapter.go — DiscussionAdapter wraps the Tickets domain as the
// domain/task.TaskAdapter implementation (ADR-0066 slice 4).
//
// Tickets IS the spine — every write goes to the tickets tables; StartIngress is
// a no-op because writes arrive through the gateway HTTP layer.
package tickets

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

// AdapterStore is the minimal subset of Store the adapter needs.
// PgxStore satisfies it; tests use a stub.
type AdapterStore interface {
	ListProjects(ctx context.Context, collectiveID string) ([]TicketProjectSummary, error)
	CreateTicket(ctx context.Context, t TicketInsert, payloadJSON []byte) error
	GetTicket(ctx context.Context, collectiveID, ticketID string) (TicketSummary, error)
	AddComment(ctx context.Context, c CommentInsert, payloadJSON []byte) error
	CloseTicket(ctx context.Context, collectiveID, ticketID, resolution, outboxID string, payloadJSON []byte) error
	UpdateTicket(ctx context.Context, collectiveID, ticketID string, fields TicketUpdate, outboxID string, payloadJSON []byte) error
}

// DiscussionAdapter implements domain/task.TaskAdapter for the internal
// Tickets domain.
type DiscussionAdapter struct {
	Store AdapterStore
}

func (a *DiscussionAdapter) Type() string { return "tickets" }

// BuildTicketEventPayload assembles a minimal outbox payload for ticket events.
func BuildTicketEventPayload(outboxID, collectiveID, ticketID string) []byte {
	payload, _ := json.Marshal(map[string]any{
		"outbox_id":     outboxID,
		"collective_id": collectiveID,
		"ticket_id":     ticketID,
		"occurred_at":   time.Now().UTC().Format(time.RFC3339Nano),
	})
	return payload
}

// ListContainers returns the collective's active projects as Containers.
func (a *DiscussionAdapter) ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	projects, err := a.Store.ListProjects(ctx, req.CollectiveID)
	if err != nil {
		return contract.ListContainersResponse{}, err
	}
	out := make([]contract.Container, 0, len(projects))
	for _, p := range projects {
		out = append(out, contract.Container{
			Adapter:    "tickets",
			Ref:        p.ID,
			Name:       p.DisplayName,
			Visibility: "public",
			Topic:      p.Description,
		})
	}
	return contract.ListContainersResponse{Containers: out}, nil
}

// OpenTask creates a new ticket. ContainerRef.Ref must be the projectID.
func (a *DiscussionAdapter) OpenTask(ctx context.Context, req task.OpenTaskRequest) (contract.ExternalRef, error) {
	// ADR-0072 §2: a Task is project-optional. ContainerRef.Ref == "" is a valid
	// standalone (no-project) task — the store maps "" → NULL project_id. (External
	// adapters like github-issues still require a container; the native spine does not.)
	ticketID := uuid.New().String()
	outboxID := uuid.New().String()
	payload := BuildTicketEventPayload(outboxID, req.CollectiveID, ticketID)

	if err := a.Store.CreateTicket(ctx, TicketInsert{
		TicketID:        ticketID,
		CollectiveID:    req.CollectiveID,
		ProjectID:       req.ContainerRef.Ref, // "" → standalone task (ADR-0072 §2)
		Title:           req.Title,
		Body:            req.Body,
		CreatedBy:       req.Author.PartnerID,
		AssigneePartner: req.AssigneePartner,
		AssigneeAgent:   req.AssigneeAgent,
		Lifecycle:       "draft",        // new tickets are drafts (ADR-0072 §1)
		SourceKind:      req.SourceKind, // collaboration this task was spawned from (ADR-0073)
		SourceID:        req.SourceID,   // "" for standalone/project tasks
		OutboxID:        outboxID,
	}, payload); err != nil {
		return contract.ExternalRef{}, err
	}
	return contract.ExternalRef{Adapter: "tickets", ThreadRef: ticketID, MessageRef: ticketID}, nil
}

// UpdateTask applies optional-field semantics to a ticket.
func (a *DiscussionAdapter) UpdateTask(ctx context.Context, req task.UpdateTaskRequest) (contract.ExternalRef, error) {
	ticketID := req.ExternalRef.ThreadRef
	outboxID := uuid.New().String()
	payload := BuildTicketEventPayload(outboxID, req.CollectiveID, ticketID)

	if err := a.Store.UpdateTicket(ctx, req.CollectiveID, ticketID, TicketUpdate{
		Title:           req.Title,
		Body:            req.Body,
		Status:          req.Status,
		AssigneePartner: req.AssigneePartner,
		AssigneeAgent:   req.AssigneeAgent,
	}, outboxID, payload); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// CommentOnTask appends a comment to a ticket.
func (a *DiscussionAdapter) CommentOnTask(ctx context.Context, req task.CommentRequest) (contract.ExternalRef, error) {
	ticketID := req.ExternalRef.ThreadRef
	commentID := uuid.New().String()
	outboxID := uuid.New().String()
	payload := BuildTicketEventPayload(outboxID, req.CollectiveID, ticketID)

	if err := a.Store.AddComment(ctx, CommentInsert{
		CommentID:     commentID,
		TicketID:      ticketID,
		CollectiveID:  req.CollectiveID,
		AuthorPartner: req.Author.PartnerID,
		Body:          req.Body,
		OutboxID:      outboxID,
	}, payload); err != nil {
		return contract.ExternalRef{}, err
	}
	return contract.ExternalRef{Adapter: "tickets", ThreadRef: ticketID, MessageRef: commentID}, nil
}

// EditComment is not supported — comments are immutable once posted in slice 4.
func (a *DiscussionAdapter) EditComment(_ context.Context, _ task.EditCommentRequest) (contract.ExternalRef, error) {
	return contract.ExternalRef{}, task.ErrUnsupported
}

// DeleteComment is not supported — soft-delete via gateway handler only for now.
func (a *DiscussionAdapter) DeleteComment(_ context.Context, _ task.DeleteCommentRequest) error {
	return task.ErrUnsupported
}

// CloseTask marks a ticket closed with an optional resolution string.
func (a *DiscussionAdapter) CloseTask(ctx context.Context, req task.CloseTaskRequest) (contract.ExternalRef, error) {
	ticketID := req.ExternalRef.ThreadRef
	outboxID := uuid.New().String()
	payload := BuildTicketEventPayload(outboxID, req.CollectiveID, ticketID)

	if err := a.Store.CloseTicket(ctx, req.CollectiveID, ticketID, req.Resolution, outboxID, payload); err != nil {
		return contract.ExternalRef{}, err
	}
	return req.ExternalRef, nil
}

// StartIngress is a no-op — all writes arrive through the gateway HTTP layer.
func (a *DiscussionAdapter) StartIngress(_ context.Context, _ task.SpineWriter) error {
	return nil
}
