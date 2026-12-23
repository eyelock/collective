package githubdiscussions

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
)

const maxWebhookBodyBytes = 10 << 20 // 10 MiB

// discussionPayload is the envelope for GitHub Discussion webhook events.
type discussionPayload struct {
	Action     string `json:"action"`
	Discussion struct {
		NodeID   string `json:"node_id"`
		Number   int    `json:"number"`
		Title    string `json:"title"`
		Body     string `json:"body"`
		State    string `json:"state"` // "open" | "closed" | "locked"
		Category struct {
			NodeID string `json:"node_id"`
		} `json:"category"`
	} `json:"discussion"`
	Comment *struct {
		NodeID string `json:"node_id"`
		Body   string `json:"body"`
		// ID and ParentID are GitHub's NUMERIC comment ids — parent_id is how
		// GitHub expresses threaded replies, and it references the parent's
		// numeric id (not its node id). Captured into the stub's metadata so
		// threading is reconstructible; rendering it is a later concern.
		ID       int64  `json:"id"`
		ParentID *int64 `json:"parent_id"`
	} `json:"comment"`
	Sender struct {
		Login string `json:"login"`
	} `json:"sender"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// Webhook is an http.Handler that validates GitHub's HMAC-SHA256 webhook
// signature (X-Hub-Signature-256) and dispatches verified Discussion and
// DiscussionComment events to a SpineWriter.
//
// Supported events:
//   - discussion: created, edited, closed, reopened
//   - discussion_comment: created, edited, deleted
type Webhook struct {
	secret string
	sw     disc.SpineWriter
}

// NewWebhook returns a Webhook that validates requests with secret and
// dispatches verified events to sw.
func NewWebhook(secret string, sw disc.SpineWriter) *Webhook {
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
	sig := r.Header.Get("X-Hub-Signature-256")
	if sig == "" {
		return fmt.Errorf("missing X-Hub-Signature-256")
	}
	mac := hmac.New(sha256.New, []byte(wh.secret))
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return fmt.Errorf("signature mismatch")
	}
	return nil
}

func (wh *Webhook) dispatch(ctx context.Context, event string, body []byte) error {
	var p discussionPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return err
	}
	repo := p.Repository.FullName
	threadRef := fmt.Sprintf("%s/%d", repo, p.Discussion.Number)

	switch event {
	case "discussion":
		return wh.handleDiscussionEvent(ctx, p.Action, threadRef, p)
	case "discussion_comment":
		if p.Comment == nil {
			return nil
		}
		return wh.handleCommentEvent(ctx, p.Action, threadRef, p)
	}
	return nil
}

func (wh *Webhook) handleDiscussionEvent(ctx context.Context, action, threadRef string, p discussionPayload) error {
	msgRef := DiscussionMessageRef(p.Discussion.NodeID)

	switch action {
	case "created":
		// The channel-ingest auto-open path (ADR-0114) needs the CATEGORY ref
		// ("owner/repo#categoryId" — the binding picker's shape, see client.go)
		// to find a forum bound to this category; neither threadRef nor msgRef
		// carries it, so it rides the stub's metadata under an adapter-specific
		// key read only by the github-discussions branch of the writer.
		var meta *contract.Metadata
		if p.Discussion.Category.NodeID != "" {
			meta = &contract.Metadata{Attributes: map[string]string{
				"category_ref": p.Repository.FullName + "#" + p.Discussion.Category.NodeID,
			}}
		}
		return wh.sw.AppendStub(ctx, disc.SpineStub{
			ExternalRef: contract.ExternalRef{
				Adapter:    "github-discussions",
				ThreadRef:  threadRef,
				MessageRef: msgRef,
			},
			AuthorExternal: p.Sender.Login,
			AuthorStatus:   "unmapped",
			BodyKind:       "full",
			Body:           p.Discussion.Body,
			OccurredAt:     time.Now().UTC(),
			Metadata:       meta,
		})
	case "edited":
		return wh.sw.AmendStub(ctx,
			contract.ExternalRef{Adapter: "github-discussions", ThreadRef: threadRef, MessageRef: msgRef},
			p.Discussion.Body, time.Now().UTC(), nil)
	case "closed":
		return wh.sw.ArchiveSpineThread(ctx, threadRef, time.Now().UTC(),
			contract.PartnerRef{Username: p.Sender.Login})
	}
	return nil
}

func (wh *Webhook) handleCommentEvent(ctx context.Context, action, threadRef string, p discussionPayload) error {
	msgRef := CommentMessageRef(p.Comment.NodeID)
	ref := contract.ExternalRef{Adapter: "github-discussions", ThreadRef: threadRef, MessageRef: msgRef}

	switch action {
	case "created":
		// Thread topology rides the stub's metadata (stored as the spine
		// row's attributes) under ADAPTER-NEUTRAL keys with adapter-meaningful
		// values: every message carries its own ids, and a threaded reply
		// names its parent's — a renderer threads ANY adapter by joining
		// external_parent_id to external_message_id, never switching on
		// GitHub. (GitHub's parent_id references the NUMERIC comment id, so
		// that is what external_message_id carries here.)
		attrs := map[string]string{
			"external_message_ref": msgRef,
			"external_message_id":  strconv.FormatInt(p.Comment.ID, 10),
		}
		if p.Comment.ParentID != nil {
			attrs["external_parent_id"] = strconv.FormatInt(*p.Comment.ParentID, 10)
		}
		return wh.sw.AppendStub(ctx, disc.SpineStub{
			ExternalRef:    ref,
			AuthorExternal: p.Sender.Login,
			AuthorStatus:   "unmapped",
			BodyKind:       "full",
			Body:           p.Comment.Body,
			OccurredAt:     time.Now().UTC(),
			Metadata:       &contract.Metadata{Attributes: attrs},
		})
	case "edited":
		return wh.sw.AmendStub(ctx, ref, p.Comment.Body, time.Now().UTC(), nil)
	case "deleted":
		return wh.sw.MarkStubDeleted(ctx, ref, time.Now().UTC(),
			contract.PartnerRef{Username: p.Sender.Login})
	}
	return nil
}
