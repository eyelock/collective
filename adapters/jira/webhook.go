package jira

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

const maxWebhookBodyBytes = 10 << 20 // 10 MiB

// eventPayload is the minimal envelope for JIRA webhook events.
type eventPayload struct {
	WebhookEvent string `json:"webhookEvent"`
	Issue        *struct {
		Key    string `json:"key"`
		Fields struct {
			Summary     string `json:"summary"`
			Description any    `json:"description"`
			Status      struct {
				Name string `json:"name"`
			} `json:"status"`
		} `json:"fields"`
	} `json:"issue"`
	Comment *struct {
		ID           string    `json:"id"`
		Body         any       `json:"body"` // ADF or plain string
		Author       *jiraUser `json:"author"`
		UpdateAuthor *jiraUser `json:"updateAuthor"`
	} `json:"comment"`
	// User is set on issue events. A comment event names its sender on the
	// comment.
	User *jiraUser `json:"user"`
}

type jiraUser struct {
	DisplayName string `json:"displayName"`
	AccountID   string `json:"accountId"`
}

// Webhook is an http.Handler that validates JIRA's HMAC-SHA256 webhook
// signature (X-Hub-Signature) and dispatches verified events to a
// task.SpineWriter.
//
// Supported events:
//   - jira:issue_created, jira:issue_updated, jira:issue_deleted
//   - comment_created, comment_updated, comment_deleted (no "jira:" prefix)
type Webhook struct {
	secret string
	sw     task.SpineWriter
}

// NewWebhook returns a Webhook that validates requests with secret and
// dispatches verified events to sw.
func NewWebhook(secret string, sw task.SpineWriter) *Webhook {
	return &Webhook{secret: secret, sw: sw}
}

// ServeHTTP implements http.Handler.
func (wh *Webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	if err := VerifyRequest(wh.secret, r, body); err != nil {
		http.Error(w, "signature invalid", http.StatusUnauthorized)
		return
	}
	if err := wh.dispatch(r.Context(), body); err != nil {
		http.Error(w, "dispatch error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// VerifyRequest checks a delivery's X-Hub-Signature against secret. An empty
// secret verifies nothing.
func VerifyRequest(secret string, r *http.Request, body []byte) error {
	if secret == "" {
		return fmt.Errorf("no webhook secret set")
	}
	sig := r.Header.Get("X-Hub-Signature")
	if sig == "" {
		return fmt.Errorf("missing X-Hub-Signature")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return fmt.Errorf("signature mismatch")
	}
	return nil
}

func (wh *Webhook) dispatch(ctx context.Context, body []byte) error {
	var p eventPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return err
	}

	switch {
	case strings.HasPrefix(p.WebhookEvent, "jira:issue_"):
		return wh.handleIssueEvent(ctx, p)
	case strings.HasPrefix(p.WebhookEvent, "comment_"):
		return wh.handleCommentEvent(ctx, p)
	}
	return nil
}

func (wh *Webhook) handleIssueEvent(ctx context.Context, p eventPayload) error {
	if p.Issue == nil {
		return nil
	}
	issueKey := p.Issue.Key
	threadRef := issueKey

	switch p.WebhookEvent {
	case "jira:issue_created":
		author := authorFromUser(p.User)
		return wh.sw.AppendTaskStub(ctx, task.TaskStub{
			ExternalRef: contract.ExternalRef{
				Adapter:    "jira",
				ThreadRef:  threadRef,
				MessageRef: issueKey,
			},
			AuthorExternal: author,
			AuthorStatus:   "unmapped",
			Title:          p.Issue.Fields.Summary,
			BodyKind:       "full",
			Body:           extractText(p.Issue.Fields.Description),
			Status:         mapJIRAStatus(p.Issue.Fields.Status.Name),
		})
	case "jira:issue_updated":
		summary := p.Issue.Fields.Summary
		body := extractText(p.Issue.Fields.Description)
		status := mapJIRAStatus(p.Issue.Fields.Status.Name)
		return wh.sw.AmendTaskStub(ctx,
			contract.ExternalRef{Adapter: "jira", ThreadRef: threadRef, MessageRef: issueKey},
			task.UpdateTaskRequest{
				ExternalRef: contract.ExternalRef{Adapter: "jira", ThreadRef: threadRef, MessageRef: issueKey},
				Title:       &summary,
				Body:        &body,
				Status:      &status,
			})
	case "jira:issue_deleted":
		return wh.sw.CloseTaskStub(ctx,
			contract.ExternalRef{Adapter: "jira", ThreadRef: threadRef, MessageRef: issueKey},
			contract.PartnerRef{Username: authorFromUser(p.User)})
	}
	return nil
}

func (wh *Webhook) handleCommentEvent(ctx context.Context, p eventPayload) error {
	if p.Issue == nil || p.Comment == nil {
		return nil
	}
	threadRef := p.Issue.Key
	msgRef := CommentMessageRef(p.Comment.ID)
	ref := contract.ExternalRef{Adapter: "jira", ThreadRef: threadRef, MessageRef: msgRef}

	switch p.WebhookEvent {
	case "comment_created":
		return wh.sw.AppendTaskStub(ctx, task.TaskStub{
			ExternalRef:    ref,
			AuthorExternal: authorFromUser(p.Comment.Author),
			AuthorStatus:   "unmapped",
			BodyKind:       "full",
			Body:           extractText(p.Comment.Body),
		})
	case "comment_updated":
		body := extractText(p.Comment.Body)
		return wh.sw.AmendTaskStub(ctx, ref, task.UpdateTaskRequest{
			ExternalRef: ref,
			Body:        &body,
		})
	case "comment_deleted":
		return wh.sw.CloseTaskStub(ctx, ref,
			contract.PartnerRef{Username: authorFromUser(p.Comment.UpdateAuthor)})
	}
	return nil
}

// extractText pulls plain text from an ADF description/body or returns the
// value directly if it is already a string.
func extractText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	// Best-effort extraction from ADF: re-encode to JSON and use as-is.
	// A proper ADF walker is out of scope for Slice 3.
	b, _ := json.Marshal(v)
	return string(b)
}

// authorFromUser returns the sender's account id. A display name is not
// unique, so it never identifies a sender.
func authorFromUser(u *jiraUser) string {
	if u == nil {
		return ""
	}
	return u.AccountID
}

func mapJIRAStatus(name string) string {
	switch strings.ToLower(name) {
	case "done", "closed", "resolved":
		return "closed"
	case "in progress", "in_progress":
		return "in_progress"
	default:
		return "open"
	}
}
