// spine_writers_tickets_adapter.go — composition-root glue between
// internal/spinewriters.TicketsWriter and package main's ticketStore
// (ticket_store.go), whose interface carries every ticket operation, not
// just the four spine_writers needs. UpdateTicket is narrowed to the single
// Status pointer spine_writers ever sets, so the adapter — not the
// interface — is the only place that touches the unexported ticketUpdate
// struct.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

type spineWritersTicketsAdapter struct {
	store ticketStore
}

var _ spinewriters.TicketsWriter = spineWritersTicketsAdapter{}

func (a spineWritersTicketsAdapter) AddComment(ctx context.Context, c spinewriters.CommentInsert, payloadJSON []byte) error {
	return a.store.AddComment(ctx, commentInsert{
		CommentID:      c.CommentID,
		TicketID:       c.TicketID,
		CollectiveID:   c.CollectiveID,
		AuthorPartner:  c.AuthorPartner,
		AuthorExternal: c.AuthorExternal,
		Body:           c.Body,
		OutboxID:       c.OutboxID,
		ExternalRef:    c.ExternalRef,
		InboundAdapter: c.InboundAdapter,
		Origin:         c.Origin,
	}, payloadJSON)
}

func (a spineWritersTicketsAdapter) UpdateCommentByExternalRef(ctx context.Context, sel spinewriters.CommentSelector, newBody string) error {
	return a.store.UpdateCommentByExternalRef(ctx, tickets.CommentSelector(sel), newBody)
}

func (a spineWritersTicketsAdapter) TombstoneCommentByExternalRef(ctx context.Context, sel spinewriters.CommentSelector) error {
	return a.store.TombstoneCommentByExternalRef(ctx, tickets.CommentSelector(sel))
}

func (a spineWritersTicketsAdapter) UpdateTicket(ctx context.Context, collectiveID, ticketID string, status *string, outboxID string, payloadJSON []byte) error {
	return a.store.UpdateTicket(ctx, collectiveID, ticketID, ticketUpdate{Status: status}, outboxID, payloadJSON)
}
