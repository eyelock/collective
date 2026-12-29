package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/identityproof"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/notifications"
)

// Live-Postgres tests of proving a handle: the code Collective sends, and the
// line a member posts, delivered as a signed webhook. Opt-in: needs a migrated
// database in DEMO_SEED_DSN.

type proofKeys struct{}

func (proofKeys) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) {
	return []byte("0123456789abcdef0123456789abcdef"), nil
}

// sentMessages takes the place of the delivery adapters.
type sentMessages struct {
	mu   sync.Mutex
	sent []sentMessage
}

type sentMessage struct {
	adapter string
	creds   map[string]string
	request channels.DeliveryRequest
}

func (s *sentMessages) Dispatch(_ context.Context, adapter string, creds map[string]string, d channels.DeliveryRequest) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, sentMessage{adapter, creds, d})
	return channels.StatusOK, nil
}

var codeInMessage = regexp.MustCompile(`Code: ([A-Z2-9]{8}) `)

type proofFixture struct {
	*handleFixture
	store  integrations.PgxStore
	sent   *sentMessages
	logged *strings.Builder
	proofs *identityproof.Deps
}

func newProofFixture(t *testing.T) *proofFixture {
	t.Helper()
	f := &proofFixture{handleFixture: newHandleFixture(t), sent: &sentMessages{}, logged: &strings.Builder{}}
	f.store = integrations.PgxStore{Pool: f.pool, KeyStore: proofKeys{}}
	f.srv.db = f.pool
	f.srv.partnerIntegrations = f.store
	f.srv.commentProofs = identityproof.PgxStore{Pool: f.pool}
	f.srv.logger = slog.New(slog.NewTextHandler(f.logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.proofs = f.srv.identityProofDeps()
	f.proofs.Sender = f.sent
	return f
}

// member makes one more member, and clears what they leave behind.
func (f *proofFixture) member(name string) member {
	f.t.Helper()
	// The handle fixture already has ann and ben.
	var m member
	switch name {
	case "ann":
		m = f.ann
	case "ben":
		m = f.ben
	default:
		m = f.newMember(name)
	}
	f.cleanup(`DELETE FROM notifications WHERE recipient_id = $1`, m.id)
	f.cleanup(`DELETE FROM external_identity_challenges WHERE partner_id = $1`, m.id)
	return m
}

// integration registers a collective-owned instance with real credentials.
func (f *proofFixture) integration(kind string, creds map[string]string) string {
	f.t.Helper()
	spines := map[string][]string{"github": {"tasks", "discuss"}, "jira": {"tasks"}, "slack": {"discuss"}, "email": {}}[kind]
	id, err := f.store.CreatePartnerIntegration(f.ctx, integrations.CreatePartnerIntegrationParams{
		CollectiveID: f.cid, OwnerScope: integrations.OwnerScopeCollective, Kind: kind, EnabledSpines: spines,
		DisplayName: "proof-" + uuid.NewString(), Credentials: creds, Meta: map[string]any{},
	})
	if err != nil {
		f.t.Fatalf("create integration: %v", err)
	}
	f.cleanup(`DELETE FROM integrations WHERE id = $1`, id)
	f.cleanup(`DELETE FROM integration_moves WHERE integration_id = $1`, id)
	return id
}

func (f *proofFixture) webhookIntegration(kind string) (id, secret string) {
	f.t.Helper()
	secret = "secret-" + uuid.NewString()
	return f.integration(kind, map[string]string{"webhook_secret": secret}), secret
}

// notificationSender makes a collective email integration the sender for the
// test, then gives the flag back to whoever had it.
func (f *proofFixture) notificationSender() string {
	f.t.Helper()
	id := f.integration("email", map[string]string{"smtp_host": "mail.invalid", "smtp_from": "no-reply@example.invalid"})
	var before string
	_ = f.pool.QueryRow(f.ctx, `SELECT id::text FROM integrations WHERE collective_id = $1 AND kind = 'email'
		AND meta->>'is_notification_sender' = 'true' LIMIT 1`, f.cid).Scan(&before)
	if err := f.store.SetNotificationSender(f.ctx, f.cid, id); err != nil {
		f.t.Fatalf("set sender: %v", err)
	}
	if before != "" {
		f.t.Cleanup(func() { _ = f.store.SetNotificationSender(context.Background(), f.cid, before) })
	}
	return id
}

// personalSender gives m an email integration of their own, flagged as a
// notification sender, and leaves the collective with none for the test.
func (f *proofFixture) personalSender(m member) {
	f.t.Helper()
	var before string
	_ = f.pool.QueryRow(f.ctx, `SELECT id::text FROM integrations WHERE collective_id = $1 AND kind = 'email'
		AND owner_scope = 'collective' AND meta->>'is_notification_sender' = 'true' LIMIT 1`, f.cid).Scan(&before)
	if before != "" {
		f.exec(`UPDATE integrations SET meta = meta - 'is_notification_sender' WHERE id = $1`, before)
		f.t.Cleanup(func() { _ = f.store.SetNotificationSender(context.Background(), f.cid, before) })
	}
	var workspace uuid.UUID
	slug := "proof-" + uuid.NewString()
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO workspaces (collective_id, slug, display_name)
		VALUES ($1, $2, $2) RETURNING id`, f.cid, slug).Scan(&workspace); err != nil {
		f.t.Fatalf("create workspace: %v", err)
	}
	f.cleanup(`DELETE FROM workspaces WHERE id = $1`, workspace)
	id, err := f.store.CreatePartnerIntegration(f.ctx, integrations.CreatePartnerIntegrationParams{
		CollectiveID: f.cid, OwnerScope: integrations.OwnerScopePartner, PartnerID: m.id, WorkspaceID: workspace,
		Kind: "email", EnabledSpines: []string{}, DisplayName: slug,
		Credentials: map[string]string{"smtp_host": "personal.invalid", "smtp_from": "me@example.invalid"},
		Meta:        map[string]any{"is_notification_sender": true},
	})
	if err != nil {
		f.t.Fatalf("create integration: %v", err)
	}
	f.cleanup(`DELETE FROM integrations WHERE id = $1`, id)
}

// claim links a handle, not yet proven, and returns the link's id.
func (f *proofFixture) claim(m member, adapter, address, integration string) string {
	f.t.Helper()
	var id string
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id)
		VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid) RETURNING id::text`, f.cid, m.id, adapter, address, integration).Scan(&id); err != nil {
		f.t.Fatalf("link: %v", err)
	}
	return id
}

type proofAnswer struct {
	status    int
	Method    string `json:"method"`
	Line      string `json:"line"`
	Reason    string `json:"reason"`
	ExpiresAt string `json:"expires_at"`
	raw       string
}

func (f *proofFixture) call(handler http.HandlerFunc, m member, id, body string) proofAnswer {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r = r.WithContext(authctx.WithIdentity(r.Context(), m.id, "c0", "", m.username))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	handler(w, r)
	a := proofAnswer{status: w.Code, raw: w.Body.String()}
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		f.t.Fatalf("answer %d %q: %v", w.Code, w.Body.String(), err)
	}
	return a
}

func (f *proofFixture) start(m member, id string) proofAnswer {
	f.t.Helper()
	return f.call(f.proofs.HandleStartProof, m, id, "")
}

func (f *proofFixture) confirm(m member, id, code string) proofAnswer {
	f.t.Helper()
	return f.call(f.proofs.HandleConfirmProof, m, id, `{"code":"`+code+`"}`)
}

// code starts a code proof and returns what was sent to the handle.
func (f *proofFixture) code(m member, id string) string {
	f.t.Helper()
	a := f.start(m, id)
	if a.status != http.StatusOK || a.Method != "code" {
		f.t.Fatalf("start = %d %s", a.status, a.raw)
	}
	got := codeInMessage.FindStringSubmatch(f.sent.sent[len(f.sent.sent)-1].request.Preview)
	if got == nil {
		f.t.Fatalf("no code in %q", f.sent.sent[len(f.sent.sent)-1].request.Preview)
	}
	if strings.Contains(a.raw, got[1]) {
		f.t.Errorf("the answer carries the code: %s", a.raw)
	}
	return got[1]
}

// line starts a comment proof and returns the line to post.
func (f *proofFixture) line(m member, id string) string {
	f.t.Helper()
	a := f.start(m, id)
	if a.status != http.StatusOK || a.Method != "comment" || a.Line == "" {
		f.t.Fatalf("start = %d %s", a.status, a.raw)
	}
	return a.Line
}

func (f *proofFixture) proven(id string) bool {
	f.t.Helper()
	var proven bool
	if err := f.pool.QueryRow(f.ctx, `SELECT proven_at IS NOT NULL AND ended_at IS NULL FROM external_identities WHERE id = $1`, id).Scan(&proven); err != nil {
		f.t.Fatalf("read link: %v", err)
	}
	return proven
}

func wantAnswer(t *testing.T, a proofAnswer, status int, reason string) {
	t.Helper()
	if a.status != status || !strings.Contains(a.Reason, reason) {
		t.Errorf("answer = %d %q, want %d %q", a.status, a.Reason, status, reason)
	}
}

func (f *proofFixture) slackHandle() string {
	return "U" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:10])
}

// other returns a code that is not code.
func other(code string) string {
	if code[0] == 'A' {
		return "B" + code[1:]
	}
	return "A" + code[1:]
}

func TestProveHandle_ByCode(t *testing.T) {
	f := newProofFixture(t)
	ann := f.member("ann")
	slack := f.integration("slack", map[string]string{"bot_token": "xoxb-test"})

	t.Run("the right code proves", func(t *testing.T) {
		handle := f.slackHandle()
		id := f.claim(ann, "slack", handle, slack)
		code := f.code(ann, id)
		msg := f.sent.sent[len(f.sent.sent)-1]
		if msg.adapter != "slack" || msg.request.Address != handle || msg.creds["bot_token"] != "xoxb-test" {
			t.Errorf("sent over %s to %s", msg.adapter, msg.request.Address)
		}
		if msg.request.ReplyToken != "" || msg.request.ReplyTo != "" || msg.request.SubjectID != "" {
			t.Errorf("the message can be replied to: %+v", msg.request)
		}
		if !strings.Contains(msg.request.Preview, ann.username) {
			t.Errorf("the message does not name the member: %q", msg.request.Preview)
		}
		var stored string
		if err := f.pool.QueryRow(f.ctx, `SELECT row_to_json(c)::text FROM external_identity_challenges c WHERE identity_id = $1`, id).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stored, code) {
			t.Errorf("the code is stored: %s", stored)
		}
		if a := f.confirm(ann, id, strings.ToLower(code)); a.status != http.StatusOK || !f.proven(id) {
			t.Fatalf("confirm = %d %s", a.status, a.raw)
		}
		if strings.Contains(f.logged.String(), code) {
			t.Errorf("the code is logged: %s", f.logged)
		}
		wantAnswer(t, f.confirm(ann, id, code), http.StatusConflict, "already proven")
	})

	t.Run("five wrong tries end a code", func(t *testing.T) {
		id := f.claim(ann, "slack", f.slackHandle(), slack)
		code := f.code(ann, id)
		for range 5 {
			wantAnswer(t, f.confirm(ann, id, other(code)), http.StatusBadRequest, "wrong code")
		}
		wantAnswer(t, f.confirm(ann, id, code), http.StatusBadRequest, "no code is waiting")
		if f.proven(id) {
			t.Error("proven after five wrong tries")
		}
	})

	t.Run("an expired or replaced code does not prove", func(t *testing.T) {
		bea := f.member("bea")
		id := f.claim(bea, "slack", f.slackHandle(), slack)
		first := f.code(bea, id)
		second := f.code(bea, id)
		wantAnswer(t, f.confirm(bea, id, first), http.StatusBadRequest, "wrong code")
		f.exec(`UPDATE external_identity_challenges SET expires_at = now() - interval '1 second' WHERE identity_id = $1`, id)
		wantAnswer(t, f.confirm(bea, id, second), http.StatusBadRequest, "no code is waiting")
		if f.proven(id) {
			t.Error("proven")
		}
	})

	t.Run("another member's code does not prove, and nor does theirs for another", func(t *testing.T) {
		cal, dee := f.member("cal"), f.member("dee")
		handle := f.slackHandle()
		mine, theirs := f.claim(cal, "slack", handle, slack), f.claim(dee, "slack", handle, slack)
		calCode := f.code(cal, mine)
		f.code(dee, theirs)
		wantAnswer(t, f.confirm(dee, theirs, calCode), http.StatusBadRequest, "wrong code")
		wantAnswer(t, f.confirm(dee, mine, calCode), http.StatusNotFound, "not yours")
		if f.proven(mine) || f.proven(theirs) {
			t.Error("proven")
		}
	})

	t.Run("a channel id is refused", func(t *testing.T) {
		id := f.claim(ann, "slack", "C0123456789", slack)
		wantAnswer(t, f.start(ann, id), http.StatusBadRequest, "not a name or a channel")
	})

	t.Run("a personal email integration never carries a code", func(t *testing.T) {
		fay := f.member("fay")
		id := f.claim(fay, "email", fay.username+"@example.invalid", "")
		f.personalSender(fay)
		sent := len(f.sent.sent)
		wantAnswer(t, f.start(fay, id), http.StatusConflict, "no notification sender")
		if len(f.sent.sent) != sent {
			t.Errorf("sent with %v", f.sent.sent[sent].creds)
		}
	})

	t.Run("email goes through the notification sender", func(t *testing.T) {
		eve := f.member("eve")
		id := f.claim(eve, "email", eve.username+"@example.invalid", "")
		var had int
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM integrations WHERE collective_id = $1 AND meta->>'is_notification_sender' = 'true'`, f.cid).Scan(&had); err != nil {
			t.Fatal(err)
		}
		if had == 0 {
			wantAnswer(t, f.start(eve, id), http.StatusConflict, "no notification sender")
		}
		sender := f.notificationSender()
		code := f.code(eve, id)
		if msg := f.sent.sent[len(f.sent.sent)-1]; msg.adapter != "email" || msg.creds["smtp_host"] != "mail.invalid" {
			t.Errorf("sent over %s with %v", msg.adapter, msg.creds["smtp_host"])
		}
		if a := f.confirm(eve, id, code); a.status != http.StatusOK {
			t.Fatalf("confirm = %d %s", a.status, a.raw)
		}
		var recorded string
		if err := f.pool.QueryRow(f.ctx, `SELECT integration_id::text FROM external_identities WHERE id = $1`, id).Scan(&recorded); err != nil {
			t.Fatal(err)
		}
		if recorded != sender {
			t.Errorf("proof records %s, want the sender %s", recorded, sender)
		}
	})
}

// A code that could not be sent is cancelled: it proves nothing, and it stays
// on record, so it still counts to the limits.
func TestProveHandle_CancelledCode(t *testing.T) {
	f := newProofFixture(t)
	ann := f.member("ann")
	handle := f.slackHandle()
	id := f.claim(ann, "slack", handle, f.newIntegration("slack"))
	store := identityproof.PgxStore{Pool: f.pool}

	challenge, _, err := store.Issue(f.ctx, identityproof.Challenge{
		CollectiveID: f.cid, PartnerID: ann.id, IdentityID: id, Adapter: "slack",
		Address: handle, Method: identityproof.MethodCode, Code: "ABCDEFGH",
	})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if err := store.Cancel(f.ctx, f.cid, challenge); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	outcome, err := store.Confirm(f.ctx, f.cid, ann.id, id, "ABCDEFGH", "")
	if err != nil || outcome != identityproof.Gone {
		t.Errorf("confirm after cancel = %v, %v, want Gone", outcome, err)
	}
	if f.proven(id) {
		t.Error("a cancelled code proved the handle")
	}
	var kept int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM external_identity_challenges
		WHERE collective_id = $1 AND id = $2::uuid`, f.cid, challenge).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Errorf("cancelled codes on record = %d, want 1", kept)
	}
}

func TestProveHandle_Limits(t *testing.T) {
	f := newProofFixture(t)
	ann, ben, cal := f.member("ann"), f.member("ben"), f.member("cal")
	slack := f.integration("slack", map[string]string{"bot_token": "xoxb-test"})
	handle := f.slackHandle()
	annLink := f.claim(ann, "slack", handle, slack)

	// Five starts a member, whatever the handle.
	for range 5 {
		f.code(ann, annLink)
	}
	wantAnswer(t, f.start(ann, annLink), http.StatusTooManyRequests, "too many")
	wantAnswer(t, f.start(ann, f.claim(ann, "slack", f.slackHandle(), slack)), http.StatusTooManyRequests, "too many")
	// Removing the link and linking again does not reset it.
	f.exec(`DELETE FROM external_identities WHERE id = $1`, annLink)
	wantAnswer(t, f.start(ann, f.claim(ann, "slack", handle, slack)), http.StatusTooManyRequests, "too many")

	// Ten a handle: one member has used five, the owner has the rest.
	benLink := f.claim(ben, "slack", strings.ToLower(handle), slack)
	f.exec(`UPDATE external_identities SET address = $2 WHERE id = $1`, benLink, handle)
	for range 5 {
		f.code(ben, benLink)
	}
	wantAnswer(t, f.start(cal, f.claim(cal, "slack", handle, slack)), http.StatusTooManyRequests, "too many")

	// An hour later they may start again.
	f.exec(`UPDATE external_identity_challenges SET created_at = created_at - interval '61 minutes'
		WHERE collective_id = $1 AND lower(address) = lower($2)`, f.cid, handle)
	f.code(ben, benLink)
}

// delivery is one signed webhook, as GitHub or JIRA sends it.
type delivery struct {
	adapter, secret, sender, body string
	// action is "created" unless the test sends an edit or an issue.
	action string
	// issue makes the body an issue's or discussion's own, not a comment's.
	issue bool
	ref   string // "owner/repo" or a JIRA issue key
	// unsigned sends no signature at all.
	unsigned bool
}

func (f *proofFixture) post(d delivery) {
	f.t.Helper()
	if w := f.send(d); w.Code != http.StatusOK {
		f.t.Fatalf("webhook = %d: %s", w.Code, w.Body.String())
	}
}

// send delivers d and returns the gateway's answer.
func (f *proofFixture) send(d delivery) *httptest.ResponseRecorder {
	f.t.Helper()
	if d.action == "" {
		d.action = "created"
	}
	var payload map[string]any
	header, sigHeader, event := map[string]string{}, "X-Hub-Signature-256", ""
	repo := map[string]any{"full_name": d.ref}
	sender := map[string]any{"login": d.sender}
	switch d.adapter {
	case "github-issues":
		event = "issue_comment"
		payload = map[string]any{"action": d.action, "repository": repo, "sender": sender,
			"issue": map[string]any{"number": 1, "state": "open"}, "comment": map[string]any{"id": 4711, "body": d.body}}
		if d.issue {
			event = "issues"
			payload = map[string]any{"action": "opened", "repository": repo, "sender": sender,
				"issue": map[string]any{"number": 1, "state": "open", "body": d.body}}
		}
	case "github-discussions":
		event = "discussion_comment"
		payload = map[string]any{"action": d.action, "repository": repo, "sender": sender,
			"discussion": map[string]any{"number": 1}, "comment": map[string]any{"node_id": "DC_1", "id": 1, "body": d.body}}
		if d.issue {
			event = "discussion"
			payload = map[string]any{"action": "created", "repository": repo, "sender": sender,
				"discussion": map[string]any{"number": 1, "node_id": "D_1", "body": d.body}}
		}
	case "jira":
		sigHeader = "X-Hub-Signature"
		user := map[string]any{"accountId": d.sender, "displayName": "Someone"}
		payload = map[string]any{"webhookEvent": "comment_" + d.action, "issue": map[string]any{"key": d.ref},
			"comment": map[string]any{"id": "10001", "body": d.body, "author": user, "updateAuthor": user}}
		if d.issue {
			payload = map[string]any{"webhookEvent": "jira:issue_created", "user": user,
				"issue": map[string]any{"key": d.ref, "fields": map[string]any{"description": d.body}}}
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(d.secret))
	mac.Write(raw)
	header[sigHeader] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if event != "" {
		header["X-GitHub-Event"] = event
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/inbound/"+d.adapter+"/events?collective_id=c0", strings.NewReader(string(raw)))
	r.SetPathValue("adapter", d.adapter)
	for k, v := range header {
		r.Header.Set(k, v)
	}
	if d.unsigned {
		r.Header.Del(sigHeader)
	}
	w := httptest.NewRecorder()
	f.srv.webhooksDeps().HandleInboundWebhook(w, r)
	return w
}

func TestProveHandle_ByComment(t *testing.T) {
	for _, tc := range []struct{ kind, adapter string }{
		{"github", "github-issues"},
		{"github", "github-discussions"},
		{"jira", "jira"},
	} {
		t.Run(tc.adapter, func(t *testing.T) {
			f := newProofFixture(t)
			// A username with underscores and hyphens, which JIRA markup also uses.
			ann, ben := f.member("_a_n-"), f.member("ben")
			integration, secret := f.webhookIntegration(tc.kind)
			_, elsewhereSecret := f.webhookIntegration(tc.kind)
			handle := "Handle-" + f.tag
			id := f.claim(ann, tc.kind, handle, integration)
			line := f.line(ann, id)
			// An issue nothing is bound to.
			send := func(change func(*delivery)) {
				d := delivery{adapter: tc.adapter, secret: secret, sender: handle, body: line, ref: "unbound/" + f.tag}
				if tc.adapter == "jira" {
					d.ref = "UNBOUND-1"
				}
				change(&d)
				f.post(d)
			}
			for name, change := range map[string]func(*delivery){
				"an edited comment": func(d *delivery) {
					d.action = "edited"
					if tc.adapter == "jira" {
						d.action = "updated"
					}
				},
				"a quoted line": func(d *delivery) {
					d.body = "> " + line
					if tc.adapter == "jira" {
						d.body = "bq. " + line
					}
				},
				"a longer comment":            func(d *delivery) { d.body = line + "\n\nPlease link me." },
				"an issue or discussion body": func(d *delivery) { d.issue = true },
				"another sender":              func(d *delivery) { d.sender = "someone-else" },
				"another integration":         func(d *delivery) { d.secret = elsewhereSecret },
				"a wrong code": func(d *delivery) {
					code := line[strings.LastIndex(line, " ")+1:]
					d.body = strings.Replace(line, code, other(code), 1)
				},
				"another member's name": func(d *delivery) {
					d.body = strings.Replace(line, ann.username, ben.username, 1)
				},
			} {
				send(change)
				if f.proven(id) {
					t.Fatalf("%s proved the handle", name)
				}
			}
			replaced := line
			line = f.line(ann, id)
			send(func(d *delivery) { d.body = replaced })
			if f.proven(id) {
				t.Fatal("a replaced line proved the handle")
			}
			f.exec(`UPDATE external_identity_challenges SET expires_at = now() - interval '1 second' WHERE identity_id = $1`, id)
			send(func(*delivery) {})
			if f.proven(id) {
				t.Fatal("an expired line proved the handle")
			}
			line = f.line(ann, id)
			f.exec(`UPDATE partners SET deactivated_at = now() WHERE id = $1`, ann.id)
			send(func(*delivery) {})
			if f.proven(id) {
				t.Fatal("a deactivated member's line proved the handle")
			}
			f.exec(`UPDATE partners SET deactivated_at = NULL WHERE id = $1`, ann.id)
			send(func(d *delivery) { d.sender = strings.ToUpper(handle); d.body = "\n  " + line + "  \n" })
			if !f.proven(id) {
				t.Fatalf("the line did not prove the handle: %q", line)
			}
		})
	}
}

func TestProveHandle_LineIsNotPosted(t *testing.T) {
	f := newProofFixture(t)
	ann := f.member("an_n")
	for _, tc := range []struct{ kind, adapter string }{{"github", "github-issues"}, {"jira", "jira"}} {
		integration, secret := f.webhookIntegration(tc.kind)
		ticket, ref := f.bindTask(integration)
		f.exec(`UPDATE task_bindings SET adapter_type = $2 WHERE ticket_id = $1`, ticket, tc.adapter)
		if tc.adapter == "jira" {
			ref = "PROJ-" + strings.ToUpper(f.tag)
			f.exec(`UPDATE task_bindings SET external_ref = $2 WHERE ticket_id = $1`, ticket, ref)
		}
		repo := strings.TrimSuffix(ref, "/1")
		handle := tc.kind + "-" + f.tag
		id := f.claim(ann, tc.kind, handle, integration)
		line := f.line(ann, id)
		comments := func() (n int) {
			if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM ticket_comments WHERE ticket_id = $1`, ticket).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		f.post(delivery{adapter: tc.adapter, secret: secret, sender: handle, body: line, ref: repo})
		if !f.proven(id) || comments() != 0 {
			t.Fatalf("%s: proven %v, %d comments posted", tc.adapter, f.proven(id), comments())
		}
		// The same delivery again is still not posted; another comment is.
		f.post(delivery{adapter: tc.adapter, secret: secret, sender: handle, body: line, ref: repo})
		if comments() != 0 {
			t.Errorf("%s: a line delivered again was posted", tc.adapter)
		}
		f.post(delivery{adapter: tc.adapter, secret: secret, sender: handle, body: "Hello", ref: repo})
		if comments() != 1 {
			t.Errorf("%s: %d comments, want the ordinary one", tc.adapter, comments())
		}
	}
}

func TestProveHandle_HeldByAnother(t *testing.T) {
	f := newProofFixture(t)
	ann, ben := f.member("ann"), f.member("ben")
	slack := f.integration("slack", map[string]string{"bot_token": "xoxb-test"})
	handle := f.slackHandle()
	annLink, benLink := f.claim(ann, "slack", handle, slack), f.claim(ben, "slack", handle, slack)
	if a := f.confirm(ann, annLink, f.code(ann, annLink)); a.status != http.StatusOK {
		t.Fatalf("confirm = %d %s", a.status, a.raw)
	}

	// Ben is told nothing until he has shown he controls the handle.
	code := f.code(ben, benLink)
	wantAnswer(t, f.confirm(ben, benLink, other(code)), http.StatusBadRequest, "wrong code")
	a := f.confirm(ben, benLink, code)
	wantAnswer(t, a, http.StatusConflict, "already proven by another member")
	if strings.Contains(a.raw, ann.username) || f.proven(benLink) || !f.proven(annLink) {
		t.Errorf("answer = %s, ben proven %v", a.raw, f.proven(benLink))
	}

	// An email address is held the same way.
	f.notificationSender()
	address := "shared-" + f.tag + "@example.invalid"
	annMail, benMail := f.claim(ann, "email", address, ""), f.claim(ben, "email", strings.ToUpper(address), "")
	if a := f.confirm(ann, annMail, f.code(ann, annMail)); a.status != http.StatusOK {
		t.Fatalf("confirm = %d %s", a.status, a.raw)
	}
	wantAnswer(t, f.confirm(ben, benMail, f.code(ben, benMail)), http.StatusConflict, "already proven by another member")
	if f.proven(benMail) || !f.proven(annMail) {
		t.Errorf("email: ben proven %v, ann proven %v", f.proven(benMail), f.proven(annMail))
	}

	// By comment the answer shows on the link.
	github, secret := f.webhookIntegration("github")
	login := "login-" + f.tag
	first, second := f.claim(ann, "github", login, github), f.claim(ben, "github", login, github)
	for _, c := range []struct {
		m  member
		id string
	}{{ann, first}, {ben, second}} {
		f.post(delivery{adapter: "github-issues", secret: secret, sender: login, body: f.line(c.m, c.id), ref: "o/r"})
	}
	var outcome string
	if err := f.pool.QueryRow(f.ctx, `SELECT outcome FROM external_identity_challenges WHERE identity_id = $1`, second).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "held" || f.proven(second) || !f.proven(first) {
		t.Errorf("outcome %q, second proven %v", outcome, f.proven(second))
	}
}

func TestProveHandle_TwoAtOnce(t *testing.T) {
	f := newProofFixture(t)
	slack := f.integration("slack", map[string]string{"bot_token": "xoxb-test"})
	for range 10 {
		ann, ben := f.member("a"+uuid.NewString()[:8]), f.member("b"+uuid.NewString()[:8])
		handle := f.slackHandle()
		links := []string{f.claim(ann, "slack", handle, slack), f.claim(ben, "slack", handle, slack)}
		codes := []string{f.code(ann, links[0]), f.code(ben, links[1])}
		answers := make([]proofAnswer, 2)
		var wg sync.WaitGroup
		for i, m := range []member{ann, ben} {
			wg.Go(func() { answers[i] = f.confirm(m, links[i], codes[i]) })
		}
		wg.Wait()
		got := []int{answers[0].status, answers[1].status}
		if got[0]+got[1] != http.StatusOK+http.StatusConflict || f.proven(links[0]) == f.proven(links[1]) {
			t.Fatalf("answers %v, proven %v and %v", got, f.proven(links[0]), f.proven(links[1]))
		}
	}
}

func TestProveHandle_IntegrationChanges(t *testing.T) {
	f := newProofFixture(t)
	prove := func(m member, kind, address, integration string) string {
		id := f.claim(m, kind, address, integration)
		f.exec(`UPDATE external_identities SET proven_at = now() WHERE id = $1`, id)
		return id
	}
	update := func(integration, name string, creds map[string]string) {
		t.Helper()
		if err := f.store.UpdateIntegration(f.ctx, f.cid, integration, name, creds, nil, nil); err != nil {
			t.Fatalf("update: %v", err)
		}
	}
	state := func(m member) (active, ended, unproven, notices int) {
		t.Helper()
		if err := f.pool.QueryRow(f.ctx, `SELECT
			count(*) FILTER (WHERE proven_at IS NOT NULL AND ended_at IS NULL),
			count(*) FILTER (WHERE end_reason = 'integration_changed'),
			count(*) FILTER (WHERE proven_at IS NULL),
			(SELECT count(*) FROM notifications WHERE recipient_id = $1 AND notification_type = 'external_identity_ended')
			FROM external_identities WHERE partner_id = $1`, m.id).Scan(&active, &ended, &unproven, &notices); err != nil {
			t.Fatal(err)
		}
		return
	}

	for _, tc := range []struct {
		name, kind    string
		before, after map[string]string
		ends          bool
	}{
		{"github same address", "github", map[string]string{"token": "a"}, map[string]string{"token": "b", "api_base": "https://api.github.com/"}, false},
		{"github new address", "github", map[string]string{"token": "a"}, map[string]string{"token": "a", "api_base": "https://ghe.example.invalid/api/v3"}, true},
		{"jira new site", "jira", map[string]string{"site_url": "https://one.example.invalid"}, map[string]string{"site_url": "https://two.example.invalid"}, true},
		{"slack same token", "slack", map[string]string{"bot_token": "a", "team_id": "T1"}, map[string]string{"bot_token": "a"}, false},
		{"slack new token same team", "slack", map[string]string{"bot_token": "a", "team_id": "T1"}, map[string]string{"bot_token": "b", "team_id": "T1"}, false},
		{"slack another team", "slack", map[string]string{"bot_token": "a", "team_id": "T1"}, map[string]string{"bot_token": "b", "team_id": "T2"}, true},
		{"slack unconfirmed team", "slack", map[string]string{"bot_token": "a", "team_id": "T1"}, map[string]string{"bot_token": "b"}, true},
		{"slack new address", "slack", map[string]string{"bot_token": "a", "team_id": "T1"}, map[string]string{"bot_token": "a", "team_id": "T1", "api_base": "https://slack.example.invalid/api"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ann := f.member("u" + uuid.NewString()[:8])
			integration := f.integration(tc.kind, tc.before)
			email := prove(ann, "email", ann.username+"@example.invalid", uuid.NewString())
			handle := f.slackHandle()
			prove(ann, tc.kind, handle, integration)
			update(integration, "", tc.after)

			active, ended, unproven, notices := state(ann)
			want := [4]int{2, 0, 0, 0}
			if tc.ends {
				want = [4]int{1, 1, 1, 1}
			}
			if got := [4]int{active, ended, unproven, notices}; got != want {
				t.Errorf("active, ended, unproven, notices = %v, want %v", got, want)
			}
			if !f.proven(email) {
				t.Error("the email proof ended")
			}
		})
	}

	t.Run("a rename keeps proofs", func(t *testing.T) {
		ann := f.member("u" + uuid.NewString()[:8])
		integration := f.integration("slack", map[string]string{"bot_token": "a", "team_id": "T1"})
		prove(ann, "slack", f.slackHandle(), integration)
		update(integration, "renamed-"+uuid.NewString(), map[string]string{"bot_token": "a", "team_id": "T1"})
		if active, _, _, notices := state(ann); active != 1 || notices != 0 {
			t.Errorf("active %d, notices %d", active, notices)
		}
	})

	t.Run("a deactivated member is not told, and a waiting code is cancelled", func(t *testing.T) {
		gone, ben := f.member("u"+uuid.NewString()[:8]), f.member("v"+uuid.NewString()[:8])
		integration := f.integration("slack", map[string]string{"bot_token": "a", "team_id": "T1"})
		prove(gone, "slack", f.slackHandle(), integration)
		f.exec(`UPDATE partners SET deactivated_at = now() WHERE id = $1`, gone.id)
		waiting := f.claim(ben, "slack", f.slackHandle(), integration)
		code := f.code(ben, waiting)
		update(integration, "", map[string]string{"bot_token": "b", "team_id": "T2"})
		if active, ended, unproven, notices := state(gone); active != 0 || ended != 1 || unproven != 1 || notices != 0 {
			t.Errorf("active %d, ended %d, unproven %d, notices %d", active, ended, unproven, notices)
		}
		wantAnswer(t, f.confirm(ben, waiting, code), http.StatusBadRequest, "no code is waiting")
	})
}

// The two notices about handles have no subject row, so the list names them.
func TestNotifications_HandleNoticesAreNamed(t *testing.T) {
	f := newProofFixture(t)
	ann := f.member("w" + uuid.NewString()[:8])
	for _, kind := range []string{"external_identity_unproven", "external_identity_ended"} {
		f.exec(`INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
			VALUES ($1, 'partner', $2, $3, gen_random_uuid(), 'p')`, f.cid, ann.id, kind)
	}
	listed, err := notifications.PgxStore{Pool: f.pool}.ListNotifications(f.ctx, f.cid, ann.id, true, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, n := range listed {
		if n.Title != nil {
			got[n.Type] = *n.Title
		}
	}
	want := map[string]string{
		"external_identity_unproven": "Prove your linked handles",
		"external_identity_ended":    "A handle must be proven again",
	}
	if !maps.Equal(got, want) {
		t.Errorf("titles = %v, want %v", got, want)
	}
}
