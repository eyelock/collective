package identityproof

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// codeNotification is the delivery type of the message that carries a code.
const codeNotification = "external_identity_code"

// slackUserID is a Slack member's id. A channel id would send the code to
// everyone in the channel.
var slackUserID = regexp.MustCompile(`^[UW][A-Z0-9]+$`)

// Integration is what a proof needs to know of an integration.
type Integration struct {
	Kind            string
	CollectiveOwned bool
	OwnerPartnerID  string
}

// Integrations reads the collective's integrations.
type Integrations interface {
	Lookup(ctx context.Context, collectiveID, integrationID string) (integration Integration, found bool, err error)
	Credentials(ctx context.Context, integrationID string) (map[string]string, error)
}

// Sender delivers one message over an adapter, as channels.Registry does.
type Sender interface {
	Dispatch(ctx context.Context, adapterType string, creds map[string]string, d channels.DeliveryRequest) (string, error)
}

// Deps holds what the proof endpoints need.
type Deps struct {
	Logger       *slog.Logger
	Collectives  collective.Resolver
	Store        Store
	Integrations Integrations
	Sender       Sender
	// WebURL is where the message carrying a code points.
	WebURL string
}

// refusal is an answer to give the member in place of a code or line.
type refusal struct {
	status int
	reason string
}

func refuse(w http.ResponseWriter, status int, reason string) {
	httpx.RespondJSON(w, status, map[string]string{"status": "denied", "reason": reason})
}

func (d *Deps) fail(w http.ResponseWriter, what string, err error) {
	d.Logger.Error("identity proof: "+what, "err", err)
	httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": what})
}

// ownLink resolves the caller and their link named in the path. ok=false means
// the response is written.
func (d *Deps) ownLink(w http.ResponseWriter, r *http.Request) (collectiveID, partnerID, identityID string, link Link, ok bool) {
	collectiveID = collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	partnerID, identityID = authctx.PartnerID(r.Context()), r.PathValue("id")
	found := false
	if _, err := uuid.Parse(identityID); err == nil && partnerID != "" {
		link, found, err = d.Store.Link(r.Context(), collectiveID, partnerID, identityID)
		if err != nil {
			d.fail(w, "could not read the link", err)
			return
		}
	}
	if !found {
		refuse(w, http.StatusNotFound, "identity not found or not yours")
		return
	}
	if link.Proven {
		refuse(w, http.StatusConflict, "you have already proven this handle")
		return
	}
	ok = true
	return
}

// HandleStartProof gives out a code or a line for one of the caller's links.
//
//	@Summary      Start proving a handle
//	@Description  Slack and email: sends a code to the handle, valid 15 minutes. GitHub and JIRA: returns a line for the member to post as a new comment, valid 60 minutes.
//	@Tags         identity-links
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Identity link UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      400  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Failure      429  {object}  map[string]string
//	@Failure      502  {object}  map[string]string
//	@Router       /v1/identity-links/{id}/proof [post]
func (d *Deps) HandleStartProof(w http.ResponseWriter, r *http.Request) {
	collectiveID, partnerID, identityID, link, ok := d.ownLink(w, r)
	if !ok {
		return
	}
	method, creds, no, err := d.prepare(r.Context(), collectiveID, partnerID, link)
	if err != nil {
		d.fail(w, "could not read the integration", err)
		return
	}
	if no != nil {
		refuse(w, no.status, no.reason)
		return
	}
	code, err := newCode()
	if err != nil {
		d.fail(w, "could not make a code", err)
		return
	}
	challengeID, expires, err := d.Store.Issue(r.Context(), Challenge{
		CollectiveID: collectiveID, PartnerID: partnerID, IdentityID: identityID,
		Adapter: link.Adapter, Address: link.Address, Method: method, Code: code,
	})
	if errors.Is(err, ErrTooMany) {
		refuse(w, http.StatusTooManyRequests, "too many codes or lines asked for in the last hour; try again later")
		return
	}
	if err != nil {
		d.fail(w, "could not record the code", err)
		return
	}
	answer := map[string]string{"status": "ok", "method": method, "expires_at": expires.UTC().Format(time.RFC3339)}
	if method == MethodComment {
		answer["line"] = Line(link.Username, code)
	} else if err := d.send(r.Context(), authctx.CollectiveSlug(r.Context()), link, creds, code); err != nil {
		// What a server says it refused may quote the message.
		d.Logger.Warn("identity proof: code not sent", "adapter", link.Adapter,
			"err", strings.ReplaceAll(err.Error(), code, "[code]"))
		if cerr := d.Store.Cancel(r.Context(), collectiveID, challengeID); cerr != nil {
			d.Logger.Error("identity proof: cancel unsent code", "err", cerr)
		}
		refuse(w, http.StatusBadGateway, "the code could not be sent to this handle")
		return
	}
	httpx.RespondJSON(w, http.StatusOK, answer)
}

// prepare checks that the link can be proven, and returns how, with the
// credentials a code is sent with.
func (d *Deps) prepare(ctx context.Context, collectiveID, partnerID string, link Link) (string, map[string]string, *refusal, error) {
	bad := func(status int, reason string) (string, map[string]string, *refusal, error) {
		return "", nil, &refusal{status, reason}, nil
	}
	integrationID := link.IntegrationID
	switch link.Adapter {
	case "email":
		if a, err := mail.ParseAddress(link.Address); err != nil || a.Address != link.Address {
			return bad(http.StatusBadRequest, "not a plain email address")
		}
		sender, err := d.Store.NotificationSender(ctx, collectiveID)
		if err != nil {
			return "", nil, nil, err
		}
		if sender == "" {
			return bad(http.StatusConflict, "no notification sender is set up, so no code can be sent")
		}
		creds, err := d.Integrations.Credentials(ctx, sender)
		return MethodCode, creds, nil, err
	case "slack":
		if !slackUserID.MatchString(link.Address) {
			return bad(http.StatusBadRequest, "link your Slack member id, which starts with U or W, not a name or a channel")
		}
	case "github", "jira":
	default:
		return bad(http.StatusBadRequest, "this kind of handle cannot be proven")
	}
	if integrationID == "" {
		return bad(http.StatusBadRequest, "this link names no integration; remove it and link the handle again")
	}
	in, found, err := d.Integrations.Lookup(ctx, collectiveID, integrationID)
	if err != nil {
		return "", nil, nil, err
	}
	if !found || in.Kind != link.Adapter || (!in.CollectiveOwned && in.OwnerPartnerID != partnerID) {
		return bad(http.StatusBadRequest, "the integration this link names is not available to you; remove the link and link the handle again")
	}
	creds, err := d.Integrations.Credentials(ctx, integrationID)
	if err != nil {
		return "", nil, nil, err
	}
	if link.Adapter == "slack" {
		return MethodCode, creds, nil, nil
	}
	if creds["webhook_secret"] == "" {
		return bad(http.StatusBadRequest, "the integration has no webhook secret, so a comment cannot be checked")
	}
	return MethodComment, nil, nil, nil
}

// send carries a code to the handle. The message has no reply token or reply
// address.
func (d *Deps) send(ctx context.Context, collectiveSlug string, link Link, creds map[string]string, code string) error {
	system := "email address"
	if link.Adapter == "slack" {
		system = "Slack account"
	}
	status, err := d.Sender.Dispatch(ctx, link.Adapter, creds, channels.DeliveryRequest{
		Address: link.Address,
		Type:    codeNotification,
		Preview: fmt.Sprintf("Member %s asked to prove that this %s is theirs. Code: %s (valid %d minutes). "+
			"If you did not expect this, ignore it and give the code to no one.",
			link.Username, system, code, int(codeTTL.Minutes())),
		RecipientName:  "there",
		CollectiveSlug: collectiveSlug,
		DeepLink:       d.WebURL,
	})
	if err != nil {
		return err
	}
	if status != channels.StatusOK {
		return fmt.Errorf("delivery status %s", status)
	}
	return nil
}

// HandleConfirmProof takes the code sent to the handle.
//
//	@Summary      Confirm a code
//	@Tags         identity-links
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id    path      string             true  "Identity link UUID"
//	@Param        body  body      map[string]string  true  "code"
//	@Success      200   {object}  map[string]string
//	@Failure      400   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Failure      409   {object}  map[string]string
//	@Router       /v1/identity-links/{id}/proof/confirm [post]
func (d *Deps) HandleConfirmProof(w http.ResponseWriter, r *http.Request) {
	collectiveID, partnerID, identityID, link, ok := d.ownLink(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		refuse(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code == "" {
		refuse(w, http.StatusBadRequest, "code is required")
		return
	}
	// The link names no integration for email, so the proof records the sender.
	senderID := ""
	if link.Adapter == "email" {
		var err error
		if senderID, err = d.Store.NotificationSender(r.Context(), collectiveID); err != nil {
			d.fail(w, "could not read the notification sender", err)
			return
		}
		if senderID == "" {
			refuse(w, http.StatusConflict, "no notification sender is set up")
			return
		}
	}
	outcome, err := d.Store.Confirm(r.Context(), collectiveID, partnerID, identityID, code, senderID)
	if err != nil {
		d.fail(w, "could not check the code", err)
		return
	}
	switch outcome {
	case Proven:
		httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case Held:
		refuse(w, http.StatusConflict, "already proven by another member")
	case Wrong:
		refuse(w, http.StatusBadRequest, "wrong code")
	default:
		refuse(w, http.StatusBadRequest, "no code is waiting for this link; ask for a new one")
	}
}
