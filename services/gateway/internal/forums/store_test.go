package forums

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/inbound"

	"github.com/jackc/pgx/v5"
)

// --- fake Store --------------------------------------------------------

type fakeStore struct {
	participant                   bool
	participantErr                error
	forums                        []ForumSummary
	forumsErr                     error
	forum                         ForumSummary
	forumErr                      error
	discussions                   []DiscussionSummary
	discErr                       error
	participating                 []DiscussionSummary
	participateErr                error
	muteErr                       error
	unmuteErr                     error
	muted                         []string
	unmuted                       []string
	getDisc                       DiscussionSummary
	getDiscErr                    error
	postCtx                       DiscussionPostContext
	postCtxErr                    error
	messages                      []MessageView
	messagesErr                   error
	messagesHasOlder              bool
	agents                        []ForumAgentMember
	agentsErr                     error
	summoned                      []ForumAgentMember
	summonedErr                   error
	notify                        []string
	notifyErr                     error
	mentioned                     []string
	drawIns                       []string
	mentionedErr                  error
	addParticipantsErr            error
	startErr                      error
	postErr                       error
	started                       *DiscussionInsert
	posted                        []MessageInsert
	postedPayloads                [][]byte
	lastSince                     string
	lastBefore                    string
	lastLimit                     int
	livePollSeconds               int
	livePollErr                   error
	shells                        int
	shellDiscussionID             string
	shellTopic                    string
	shellStartedBy                string
	shellStartedByExternal        string
	shellStartedByExternalAdapter string
	shellErr                      error
	slackChannel                  string
	slackThread                   string
	slackErr                      error
	setThreadTS                   string
	setThreadTSErr                error
	archivedStatus                string
	motdTargets                   []MotdTarget
	motdTargetsErr                error
	motdTargetsChannel            string
}

func (f *fakeStore) ListForums(context.Context, string) ([]ForumSummary, error) {
	return f.forums, f.forumsErr
}
func (f *fakeStore) GetForum(context.Context, string, string) (ForumSummary, error) {
	return f.forum, f.forumErr
}
func (f *fakeStore) ListDiscussions(context.Context, string, string) ([]DiscussionSummary, error) {
	return f.discussions, f.discErr
}
func (f *fakeStore) GetDiscussion(context.Context, string, string) (DiscussionSummary, error) {
	return f.getDisc, f.getDiscErr
}
func (f *fakeStore) ListParticipatingDiscussions(context.Context, string, string, int) ([]DiscussionSummary, error) {
	return f.participating, f.participateErr
}
func (f *fakeStore) MuteDiscussion(_ context.Context, _, _, discussionID string) error {
	f.muted = append(f.muted, discussionID)
	return f.muteErr
}
func (f *fakeStore) UnmuteDiscussion(_ context.Context, _, discussionID string) error {
	f.unmuted = append(f.unmuted, discussionID)
	return f.unmuteErr
}
func (f *fakeStore) LoadDiscussionForPost(context.Context, string, string) (DiscussionPostContext, error) {
	return f.postCtx, f.postCtxErr
}
func (f *fakeStore) ListMessages(_ context.Context, _, since, before string, limit int) ([]MessageView, bool, error) {
	f.lastSince = since
	f.lastBefore = before
	f.lastLimit = limit
	return f.messages, f.messagesHasOlder, f.messagesErr
}
func (f *fakeStore) LivePollSeconds(context.Context, string) (int, error) {
	if f.livePollSeconds == 0 {
		return 5, nil
	}
	return f.livePollSeconds, f.livePollErr
}
func (f *fakeStore) ListForumAgents(context.Context, string) ([]ForumAgentMember, error) {
	return f.agents, f.agentsErr
}
func (f *fakeStore) LookupAgentsByName(context.Context, string, []string) ([]ForumAgentMember, error) {
	return f.summoned, f.summonedErr
}
func (f *fakeStore) NotifyTargets(context.Context, string, string, string) ([]string, error) {
	return f.notify, f.notifyErr
}
func (f *fakeStore) MentionedPartnerIDs(context.Context, string, []string, string) ([]string, []string, error) {
	return f.mentioned, f.drawIns, f.mentionedErr
}
func (f *fakeStore) AddDiscussionParticipants(context.Context, string, string, []string, string) error {
	return f.addParticipantsErr
}
func (f *fakeStore) IsDiscussionParticipant(context.Context, string, string, string) (bool, error) {
	return f.participant, f.participantErr
}
func (f *fakeStore) SlackTarget(context.Context, string) (string, string, error) {
	return f.slackChannel, f.slackThread, f.slackErr
}
func (f *fakeStore) SetDiscussionSlackThreadTS(_ context.Context, _, ts string) error {
	f.setThreadTS = ts
	return f.setThreadTSErr
}
func (f *fakeStore) SetDiscussionStatus(_ context.Context, _ string, status string) error {
	f.archivedStatus = status
	return nil
}
func (f *fakeStore) MOTDTargets(_ context.Context, channel string) ([]MotdTarget, error) {
	f.motdTargetsChannel = channel
	return f.motdTargets, f.motdTargetsErr
}
func (f *fakeStore) StartDiscussion(_ context.Context, d DiscussionInsert, _ []byte) error {
	f.started = &d
	return f.startErr
}
func (f *fakeStore) CreateDiscussionShell(_ context.Context, _, _, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter string, _ inbound.Origin) error {
	f.shells++
	f.shellDiscussionID = discussionID
	f.shellTopic = topic
	f.shellStartedBy = startedBy
	f.shellStartedByExternal = startedByExternal
	f.shellStartedByExternalAdapter = startedByExternalAdapter
	return f.shellErr
}
func (f *fakeStore) PostMessage(_ context.Context, m MessageInsert, payload []byte) error {
	f.posted = append(f.posted, m)
	f.postedPayloads = append(f.postedPayloads, payload)
	return f.postErr
}

// depsFor builds a *Deps wired to fs with every narrow seam defaulted to a
// harmless fake — the forums-package equivalent of package main's
// forumServer(fs) helper.
func depsFor(fs Store) *Deps {
	return &Deps{
		Store:           fs,
		Collectives:     happyResolver(),
		Discussion:      &Adapter{Store: fs},
		Logger:          discardLogger(),
		Bindings:        &fakeBindings{},
		Registry:        fakeAccessResolver{},
		LLM:             &fakeAgentInvoker{},
		Skills:          fakeSkills{},
		ExternalAuthors: fakeExternalAuthors{},
		Outbox:          &fakeOutbox{},
	}
}

// --- pure helpers -----------------------------------------------------------

func TestParseMentions(t *testing.T) {
	cases := map[string][]string{
		"no mentions here":              {},
		"hey @tell-me-a-joke help":      {"tell-me-a-joke"},
		"@A and @a are the same":        {"a"},
		"@one @two @one again":          {"one", "two"},
		"email foo@bar is not a handle": {"bar"}, // pragmatic: bare @word matches
	}
	for body, want := range cases {
		got := parseMentions(body)
		if len(got) != len(want) {
			t.Errorf("parseMentions(%q) = %v, want %v", body, got, want)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("parseMentions(%q) = %v, want %v", body, got, want)
				break
			}
		}
	}
}

func TestSelectTriggeredAgents(t *testing.T) {
	members := []ForumAgentMember{
		{AgentID: "a1", AgentName: "joke", TriggerMode: "mention"},
		{AgentID: "a2", AgentName: "watcher", TriggerMode: "subscribe"},
		{AgentID: "a3", AgentName: "both-bot", TriggerMode: "both"},
	}

	t.Run("partner mention fires the mentioned plus ambient subscribers", func(t *testing.T) {
		// A Partner post triggers ambient subscribe/both members regardless of
		// mentions; the @mention pulls in mention-mode members on top.
		got := selectTriggeredAgents(members, []string{"joke"}, true)
		if len(got) != 3 {
			t.Fatalf("got %+v, want all 3", got)
		}
		has := map[string]bool{}
		for _, m := range got {
			has[m.AgentID] = true
		}
		if !has["a1"] {
			t.Fatalf("mentioned mention-mode agent a1 must fire: %+v", got)
		}
	})
	t.Run("mention-only member does not fire ambiently on a partner post", func(t *testing.T) {
		// joke is mention-mode: a partner post with no mention must not fire it.
		got := selectTriggeredAgents(members, nil, true)
		for _, m := range got {
			if m.AgentID == "a1" {
				t.Fatalf("mention-only agent fired ambiently: %+v", got)
			}
		}
	})
	t.Run("partner post fires subscribe+both ambiently", func(t *testing.T) {
		got := selectTriggeredAgents(members, nil, true)
		if len(got) != 2 { // watcher + both-bot
			t.Fatalf("got %+v, want 2", got)
		}
	})
	t.Run("agent post: ambient suppressed, only mention fires (loop guard)", func(t *testing.T) {
		got := selectTriggeredAgents(members, []string{"both-bot"}, false)
		if len(got) != 1 || got[0].AgentID != "a3" {
			t.Fatalf("got %+v", got)
		}
		if n := len(selectTriggeredAgents(members, nil, false)); n != 0 {
			t.Fatalf("agent post with no mention should fire nothing, got %d", n)
		}
	})
	t.Run("mention + ambient dedupe by id", func(t *testing.T) {
		got := selectTriggeredAgents(members, []string{"both-bot"}, true)
		seen := map[string]int{}
		for _, m := range got {
			seen[m.AgentID]++
		}
		if seen["a3"] != 1 {
			t.Fatalf("both-bot should appear once, got %d", seen["a3"])
		}
	})
}

// ADR-0095 — agent names are non-unique now (every partner holds a copy of
// the demo agents), so summon-by-mention only resolves names NO triggered
// member already answers; otherwise one @tell-me-a-joke would reply N times.
func TestUnhandledMentions(t *testing.T) {
	targets := []ForumAgentMember{
		{AgentID: "t1", AgentName: "tell-me-a-joke", TriggerMode: "mention"},
		{AgentID: "a2", AgentName: "Watcher", TriggerMode: "subscribe"},
	}
	t.Run("a member-handled name is not summoned", func(t *testing.T) {
		got := unhandledMentions([]string{"tell-me-a-joke"}, targets)
		if len(got) != 0 {
			t.Fatalf("member-handled mention must not be summoned: %v", got)
		}
	})
	t.Run("an unhandled name passes through", func(t *testing.T) {
		got := unhandledMentions([]string{"tell-me-a-joke", "event-planning"}, targets)
		if len(got) != 1 || got[0] != "event-planning" {
			t.Fatalf("got %v, want [event-planning]", got)
		}
	})
	t.Run("matching is case-insensitive like parseMentions", func(t *testing.T) {
		// parseMentions lower-cases its output; member names may be mixed-case.
		if got := unhandledMentions([]string{"watcher"}, targets); len(got) != 0 {
			t.Fatalf("case-insensitive member match failed: %v", got)
		}
	})
	t.Run("no targets → everything is summonable", func(t *testing.T) {
		if got := unhandledMentions([]string{"x"}, nil); len(got) != 1 {
			t.Fatalf("got %v", got)
		}
	})
}

func TestBuildMessageEventPayload(t *testing.T) {
	decode := func(b []byte) map[string]string {
		var p struct {
			Recipients []struct {
				PartnerID string `json:"partner_id"`
				Type      string `json:"type"`
			} `json:"recipients"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatalf("payload not JSON: %v", err)
		}
		m := map[string]string{}
		for _, r := range p.Recipients {
			if _, dup := m[r.PartnerID]; dup {
				t.Errorf("partner %s appears twice in recipients", r.PartnerID)
			}
			m[r.PartnerID] = r.Type
		}
		return m
	}

	t.Run("mention overrides message and unions in non-followers", func(t *testing.T) {
		got := decode(buildMessageEventPayload("o", "c", "d", "m", "body",
			[]string{"p1", "p2"}, []string{"p2", "p3"}))
		want := map[string]string{"p1": "message", "p2": "mention", "p3": "mention"}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("recipient %s = %q, want %q", k, got[k], v)
			}
		}
	})

	t.Run("empty mentioned set leaves plain message recipients", func(t *testing.T) {
		got := decode(buildMessageEventPayload("o", "c", "d", "m", "body", []string{"p1"}, nil))
		if got["p1"] != "message" || len(got) != 1 {
			t.Fatalf("got %v, want {p1:message}", got)
		}
	})
}

func TestExtractResponseText(t *testing.T) {
	if got := extractResponseText(json.RawMessage(`{"joke":"ha"}`), "joke"); got != "ha" {
		t.Errorf("by field: got %q", got)
	}
	if got := extractResponseText(json.RawMessage(`{"answer":"hi"}`), "missing"); got != "hi" {
		t.Errorf("fallback answer: got %q", got)
	}
	if got := extractResponseText(json.RawMessage(`not json`), "x"); got != "" {
		t.Errorf("bad json should be empty, got %q", got)
	}
}

// --- handlers ---------------------------------------------------------------

func TestHandleListForums(t *testing.T) {
	fs := &fakeStore{forums: []ForumSummary{{ID: "f1", Name: "General"}}}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/forums", "", vCaller, vSlug, nil)
	depsFor(fs).HandleListForums(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestHandleGetForum(t *testing.T) {
	t.Run("bad id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/v1/forums/nope", "", vCaller, vSlug, map[string]string{"id": "nope"})
		depsFor(&fakeStore{}).HandleGetForum(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/v1/forums/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
		depsFor(&fakeStore{forumErr: pgx.ErrNoRows}).HandleGetForum(rec, r)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/v1/forums/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
		depsFor(&fakeStore{forum: ForumSummary{ID: vUUID, Name: "General"}}).HandleGetForum(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandleStartDiscussion(t *testing.T) {
	do := func(fs *fakeStore, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/discussions", body, vCaller, vSlug, map[string]string{"id": vUUID})
		depsFor(fs).HandleStartDiscussion(rec, r)
		return rec
	}
	open := &fakeStore{forum: ForumSummary{ID: vUUID}}

	t.Run("missing fields → 400", func(t *testing.T) {
		if rec := do(open, `{"topic":"x"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("forum not found → 404", func(t *testing.T) {
		fs := &fakeStore{forumErr: pgx.ErrNoRows}
		if rec := do(fs, `{"topic":"t","text":"hi"}`); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("private forum → 403", func(t *testing.T) {
		fs := &fakeStore{forum: ForumSummary{ID: vUUID, IsPrivate: true}}
		if rec := do(fs, `{"topic":"t","text":"hi"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("success → 200 + records StartDiscussion", func(t *testing.T) {
		fs := &fakeStore{forum: ForumSummary{ID: vUUID}}
		rec := do(fs, `{"topic":"CSS","text":"take a look"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if fs.started == nil || fs.started.StartedBy != vCaller || fs.started.Topic != "CSS" {
			t.Errorf("StartDiscussion args wrong: %+v", fs.started)
		}
	})
}

func TestHandlePostMessage(t *testing.T) {
	do := func(fs *fakeStore, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/discussions/"+vUUID+"/messages", body, vCaller, vSlug, map[string]string{"id": vUUID})
		depsFor(fs).HandlePostMessage(rec, r)
		return rec
	}

	t.Run("missing text → 400", func(t *testing.T) {
		if rec := do(&fakeStore{}, `{}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("discussion not found → 404", func(t *testing.T) {
		fs := &fakeStore{postCtxErr: pgx.ErrNoRows}
		if rec := do(fs, `{"text":"hi"}`); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("closed discussion → 409", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "resolved"}}
		if rec := do(fs, `{"text":"hi"}`); rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("private → 403", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, IsPrivate: true, Status: "open"}}
		if rec := do(fs, `{"text":"hi"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "open"}, postErr: errors.New("boom")}
		if rec := do(fs, `{"text":"hi"}`); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 + records PostMessage (no agents, no invoke)", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "open"}}
		rec := do(fs, `{"text":"hello @nobody"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if len(fs.posted) != 1 || fs.posted[0].AuthorPartner != vCaller || fs.posted[0].ChainDepth != 0 {
			t.Errorf("PostMessage args wrong: %+v", fs.posted)
		}
	})
}

func TestHandlePostMessage_SummonsNonMember(t *testing.T) {
	// tell-me-a-joke is @mentioned but NOT in discussion_members (agents is empty).
	// LookupAgentsByName should surface it and the handler should post its reply.
	fs := &fakeStore{
		postCtx:  DiscussionPostContext{ForumID: vUUID, Status: "open"},
		summoned: []ForumAgentMember{{AgentID: "a-joke", AgentName: "tell-me-a-joke", OwnerPartner: "p1", TriggerMode: "mention"}},
	}
	d := depsFor(fs)
	d.Registry = fakeAccessResolver{agent: Agent{ID: "a-joke", Name: "tell-me-a-joke"}, allowed: true}
	d.LLM = &fakeAgentInvoker{result: json.RawMessage(`{"answer":"lighten up!"}`), status: "ok"}

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/discussions/"+vUUID+"/messages",
		`{"text":"@tell-me-a-joke lighten the mood?"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandlePostMessage(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// Two posts: the Partner's message + the agent's reply.
	if len(fs.posted) < 2 {
		t.Fatalf("expected agent reply post, got %d messages posted", len(fs.posted))
	}
	if fs.posted[1].AuthorAgent != "a-joke" {
		t.Errorf("second post should be from agent a-joke, got author_partner=%q author_agent=%q",
			fs.posted[1].AuthorPartner, fs.posted[1].AuthorAgent)
	}
}

func TestPostDiscussionReplyCore(t *testing.T) {
	do := func(fs Store) *Deps { return depsFor(fs) }

	t.Run("not found → 404", func(t *testing.T) {
		code, _ := do(&fakeStore{postCtxErr: pgx.ErrNoRows}).postDiscussionReplyCore(context.Background(), "c", vCaller, vUUID, "hi")
		if code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", code)
		}
	})
	t.Run("closed → 409", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "archived"}}
		if code, _ := do(fs).postDiscussionReplyCore(context.Background(), "c", vCaller, vUUID, "hi"); code != http.StatusConflict {
			t.Fatalf("code = %d, want 409", code)
		}
	})
	t.Run("success records a Partner message, no agent reaction", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "open"}}
		code, _ := do(fs).postDiscussionReplyCore(context.Background(), "c", vCaller, vUUID, "an emailed reply")
		if code != 0 {
			t.Fatalf("code = %d, want 0", code)
		}
		if len(fs.posted) != 1 || fs.posted[0].AuthorPartner != vCaller {
			t.Errorf("PostMessage args wrong: %+v", fs.posted)
		}
	})
	t.Run("private forum → 403", func(t *testing.T) {
		fs := &fakeStore{postCtx: DiscussionPostContext{ForumID: vUUID, Status: "open", IsPrivate: true}}
		code, reason := do(fs).postDiscussionReplyCore(context.Background(), "c", vCaller, vUUID, "hi")
		if code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403 (reason: %s)", code, reason)
		}
	})
	t.Run("post message error → 500", func(t *testing.T) {
		fs := &fakeStore{
			postCtx: DiscussionPostContext{ForumID: vUUID, Status: "open"},
			postErr: errors.New("db down"),
		}
		code, _ := do(fs).postDiscussionReplyCore(context.Background(), "c", vCaller, vUUID, "hi")
		if code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", code)
		}
	})
}

func TestReactToMessageDepthCap(t *testing.T) {
	// depth >= forumMentionDepthCap (2) should return immediately without
	// querying agents — exercises the early-return guard (ADR-0051 §3).
	d := depsFor(&fakeStore{agentsErr: errors.New("should not be called")})
	// newDepth = forumMentionDepthCap + 1 triggers the guard; no panic, no store call.
	d.reactToMessage(context.Background(), "c", "slug", vUUID, vUUID, "open", "hello", forumMentionDepthCap, true)
}
