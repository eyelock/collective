package githubissues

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

// EventPayload is a minimal envelope for GitHub webhook payloads. The Adapter
// reads Action and the embedded Issue/Comment to dispatch to SpineWriter.
type EventPayload struct {
	Action  string          `json:"action"`
	Issue   *WebhookIssue   `json:"issue"`
	Comment *WebhookComment `json:"comment"`
	Sender  struct {
		Login string `json:"login"`
	} `json:"sender"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// WebhookIssue is the issue object embedded in GitHub webhook payloads.
type WebhookIssue struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
}

// WebhookComment is the comment object embedded in GitHub webhook payloads.
type WebhookComment struct {
	ID   int    `json:"id"`
	Body string `json:"body"`
}

// Webhook is an http.Handler that validates GitHub's HMAC-SHA256 webhook
// signature (X-Hub-Signature-256) and dispatches verified events to a
// TaskSpineWriter.
//
// Supported events: issues (opened, edited, closed, reopened),
// issue_comment (created, edited, deleted).
type Webhook struct {
	secret string
	sw     task.SpineWriter
}

// NewWebhook returns a Webhook that validates requests with secret and
// dispatches events to sw.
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
	if err := wh.verifySignature(r, body); err != nil {
		http.Error(w, "signature invalid", http.StatusUnauthorized)
		return
	}

	event := r.Header.Get("X-GitHub-Event")
	if err := wh.dispatch(r.Context(), event, body); err != nil {
		http.Error(w, "dispatch error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (wh *Webhook) verifySignature(r *http.Request, body []byte) error {
	return VerifyRequest(wh.secret, r, body)
}

// VerifyRequest checks a GitHub webhook signature against one secret —
// exported so a multi-instance gateway can pick which registered integration
// a delivery belongs to (ADR-0086) before dispatching.
func VerifyRequest(secret string, r *http.Request, body []byte) error {
	sig := r.Header.Get("X-Hub-Signature-256")
	if sig == "" {
		return fmt.Errorf("missing X-Hub-Signature-256 header")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return fmt.Errorf("signature mismatch")
	}
	return nil
}

func (wh *Webhook) dispatch(ctx context.Context, event string, body []byte) error {
	var p EventPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return err
	}
	repo := p.Repository.FullName

	switch event {
	case "issues":
		if p.Issue == nil {
			return nil
		}
		return wh.handleIssueEvent(ctx, p.Action, repo, p.Issue, p.Sender.Login)
	case "issue_comment":
		if p.Issue == nil || p.Comment == nil {
			return nil
		}
		return wh.handleCommentEvent(ctx, p.Action, repo, p.Issue, p.Comment, p.Sender.Login)
	}
	// Unknown event type — no-op; GitHub sends many event types.
	return nil
}

func (wh *Webhook) handleIssueEvent(ctx context.Context, action, repo string, issue *WebhookIssue, senderLogin string) error {
	threadRef := fmt.Sprintf("%s/%d", repo, issue.Number)

	switch action {
	case "opened":
		status := mapGitHubStatusToNormalised(issue.State)
		return wh.sw.AppendTaskStub(ctx, task.TaskStub{
			ExternalRef:    externalRef(threadRef, fmt.Sprintf("%d", issue.Number)),
			AuthorExternal: senderLogin,
			AuthorStatus:   "unmapped",
			Title:          issue.Title,
			BodyKind:       "full",
			Body:           issue.Body,
			Status:         status,
		})
	case "edited":
		title := issue.Title
		body := issue.Body
		status := mapGitHubStatusToNormalised(issue.State)
		return wh.sw.AmendTaskStub(ctx, externalRef(threadRef, fmt.Sprintf("%d", issue.Number)),
			task.UpdateTaskRequest{
				ExternalRef: externalRef(threadRef, fmt.Sprintf("%d", issue.Number)),
				Title:       &title,
				Body:        &body,
				Status:      &status,
			})
	case "closed", "reopened":
		status := mapGitHubStatusToNormalised(issue.State)
		return wh.sw.AmendTaskStub(ctx, externalRef(threadRef, fmt.Sprintf("%d", issue.Number)),
			task.UpdateTaskRequest{
				ExternalRef: externalRef(threadRef, fmt.Sprintf("%d", issue.Number)),
				Status:      &status,
			})
	}
	return nil
}

func (wh *Webhook) handleCommentEvent(ctx context.Context, action, repo string, issue *WebhookIssue, comment *WebhookComment, senderLogin string) error {
	threadRef := fmt.Sprintf("%s/%d", repo, issue.Number)
	msgRef := CommentMessageRef(comment.ID)

	switch action {
	case "created":
		return wh.sw.AppendTaskStub(ctx, task.TaskStub{
			ExternalRef:    externalRef(threadRef, msgRef),
			AuthorExternal: senderLogin,
			AuthorStatus:   "unmapped",
			BodyKind:       "full",
			Body:           comment.Body,
		})
	case "edited":
		body := comment.Body
		return wh.sw.AmendTaskStub(ctx, externalRef(threadRef, msgRef),
			task.UpdateTaskRequest{
				ExternalRef: externalRef(threadRef, msgRef),
				Body:        &body,
			})
	case "deleted":
		return wh.sw.CloseTaskStub(ctx, externalRef(threadRef, msgRef), contract.PartnerRef{})
	}
	return nil
}

func externalRef(threadRef, messageRef string) contract.ExternalRef {
	return contract.ExternalRef{Adapter: "github-issues", ThreadRef: threadRef, MessageRef: messageRef}
}

func mapGitHubStatusToNormalised(state string) string {
	switch strings.ToLower(state) {
	case "closed":
		return "closed"
	default:
		return "open"
	}
}
