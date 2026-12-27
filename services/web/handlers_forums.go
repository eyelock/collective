// Discussion forums (FR51) — list forums, view a forum's threads, start a
// discussion, view a thread + post a message. Agents participate server-side
// (gateway), so the web surface is deliberately light: it reads the gateway's
// forum/discussion projections and posts via /v1/forums + /v1/discussions.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type ForumListPage struct {
	basePage
	Forums []map[string]any
	Error  string
}

type ForumDetailPage struct {
	basePage
	ForumID               string
	Forum                 map[string]any
	Discussions           []map[string]any
	Bindings              []map[string]any // external adapter bindings for this forum
	Integrations          []map[string]any // caller's Discuss-domain partner integrations (binding picker)
	CanManage             bool             // server-computed display hint: caller holds channel:manage here
	Owns                  bool             // caller holds it at the forum's own scope (channel.owner)
	DiscussionsRestricted bool             // only the owner may start new threads
	IsAnnouncement        bool             // surfaces in the new-announcements check
	NotificationsEnabled  bool             // this Partner's forum.{id}.notifications toggle (#365)
	Error                 string
	FlashErr              string // why the last action was refused (toast)
}

// ForumNewPage backs the dedicated create page (GET /forums/new). The create
// form posts to POST /forums; on error we re-render this page with Error.
type ForumNewPage struct {
	basePage
	Error string
}

func (s *server) handleForumNew(w http.ResponseWriter, r *http.Request) {
	s.renderForumNew(w, r, sessionFrom(r.Context()), "")
}

// DiscussionNewPage backs the dedicated start-a-discussion page
// (GET /forums/{id}/discussions/new). Posts to POST /forums/{id}/discussions.
type DiscussionNewPage struct {
	basePage
	ForumID string
	Forum   map[string]any
}

func (s *server) handleDiscussionNew(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	forumID := r.PathValue("id")
	page := DiscussionNewPage{basePage: basePage{Title: "New discussion", Me: sess, Section: "forums"}, ForumID: forumID}
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/forums/"+url.PathEscape(forumID)); err == nil {
		page.Forum = resp
	}
	s.render(w, "discussion_new.html", page)
}

func (s *server) renderForumNew(w http.ResponseWriter, r *http.Request, sess *session, errMsg string) {
	s.render(w, "forum_new.html", ForumNewPage{basePage: basePage{Title: "New forum", Me: sess, Section: "forums"}, Error: errMsg})
}

type DiscussionDetailPage struct {
	basePage
	DiscussionID string
	Discussion   map[string]any
	Messages     []map[string]any
	Error        string
	// Live-update fields (ADR-0141) consumed by the live_poller template. OOB is
	// always false on the page render (true only on the poll fragment response).
	OOB         bool
	NextCursor  string
	PollSeconds int
	// HasOlder/OlderCursor (#601) back the "Load older messages" control,
	// consumed by the load_older_control template — independent of the
	// forward live-poll cursor above; see discussionOlderFragment for the
	// manual-click endpoint that advances OlderCursor.
	HasOlder    bool
	OlderCursor string
}

// discussionOlderFragment is the "Load older messages" response (#601): a
// page of older message cards to PREPEND above the current thread, plus a
// new load_older_control pointing at the next-older cursor (or an end
// marker when exhausted). Shares field names with DiscussionDetailPage
// (DiscussionID/HasOlder/OlderCursor) so load_older_control renders either.
type discussionOlderFragment struct {
	DiscussionID string
	HasOlder     bool
	OlderCursor  string
	Messages     []map[string]any
}

// discussionMessagesFragment is the live-update poll response (ADR-0141): new
// message cards plus the out-of-band poller carrying the advanced cursor.
type discussionMessagesFragment struct {
	OOB          bool
	DiscussionID string
	NextCursor   string
	PollSeconds  int
	Messages     []map[string]any
}

// pollSecondsFrom reads the collective's live-update cadence from a gateway
// response (JSON numbers decode as float64), defaulting to 5s (ADR-0141).
func pollSecondsFrom(resp map[string]any) int {
	if v, ok := resp["live_poll_seconds"].(float64); ok && v >= 2 {
		return int(v)
	}
	return 5
}

// ---- GET /forums ----------------------------------------------------------

func (s *server) handleForumList(w http.ResponseWriter, r *http.Request) {
	s.renderForumList(w, r, sessionFrom(r.Context()), "")
}

// renderForumList renders the forums index with an optional inline error so a
// rejected forum-create (the common case: not a forum admin) stays on the styled
// page rather than dumping a raw error.
func (s *server) renderForumList(w http.ResponseWriter, r *http.Request, sess *session, errMsg string) {
	page := ForumListPage{basePage: basePage{Title: "Forums", Me: sess, Section: "forums"}, Error: errMsg}
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/forums"); err == nil {
		page.Forums = listFromMap(resp, "forums")
	} else if errMsg == "" {
		page.Error = "forums fetch failed: " + err.Error()
	}
	s.render(w, "forums_list.html", page)
}

// handleForumCreate proxies a new-forum request to the registry (channel:create,
// collective-scoped — ADR-0037). A non-admin gets a friendly inline error.
func (s *server) handleForumCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	slug := strings.TrimSpace(r.FormValue("slug"))
	name := strings.TrimSpace(r.FormValue("name"))
	if slug == "" || name == "" {
		s.renderForumNew(w, r, sess, "A forum needs both a slug and a name.")
		return
	}
	body, _ := json.Marshal(map[string]any{
		"slug":                   slug,
		"name":                   name,
		"description":            r.FormValue("description"),
		"discussions_restricted": r.FormValue("discussions_restricted") == "true",
		"is_announcement":        r.FormValue("is_announcement") == "true",
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost, "/v1/forums", body)
	if err != nil {
		s.renderForumNew(w, r, sess, "Couldn't reach the collective — the forum wasn't created.")
		return
	}
	if status != http.StatusOK {
		s.renderForumNew(w, r, sess, aclErrorReason(respBody, "Couldn't create the forum."))
		return
	}
	var resp map[string]any
	_ = json.Unmarshal(respBody, &resp)
	if id, _ := resp["forum_id"].(string); id != "" {
		http.Redirect(w, r, "/forums/"+url.PathEscape(id), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/forums", http.StatusSeeOther)
}

// ---- GET /forums/{id} -----------------------------------------------------

func (s *server) handleForumDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	forumID := r.PathValue("id")
	page := ForumDetailPage{
		basePage: basePage{Title: "Forum", Me: sess, Section: "forums"},
		ForumID:  forumID,
		FlashErr: s.pageMessage(w, r, "err"),
	}
	resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/forums/"+url.PathEscape(forumID))
	if err != nil {
		page.Error = "forum fetch failed: " + err.Error()
		s.render(w, "forum_detail.html", page)
		return
	}
	page.Forum = resp
	page.CanManage, _ = resp["can_manage"].(bool)
	page.Owns, _ = resp["owns"].(bool)
	page.DiscussionsRestricted, _ = resp["discussions_restricted"].(bool)
	page.IsAnnouncement, _ = resp["is_announcement"].(bool)
	page.NotificationsEnabled = s.forumNotificationsEnabled(r.Context(), sess, forumID)
	page.Discussions = listFromMap(resp, "discussions")
	if bresp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/forums/"+url.PathEscape(forumID)+"/bindings"); err == nil {
		page.Bindings = listFromMap(bresp, "bindings")
	}
	// ONE picker, two kinds of instance (ADR-0086/0091): the caller's own
	// integrations bind only forums they own; collective-owned instances are
	// bound only by collective admins — on any forum. Both rules are enforced
	// by the gateway (the unified list already omits collective rows from
	// non-admins); the flags here are display hints.
	for _, in := range s.integrationsForSpine(r.Context(), sess, "discuss") {
		if scope, _ := in["owner_scope"].(string); scope == "collective" {
			if sess.IsCollectiveAdmin && page.CanManage {
				if name, _ := in["display_name"].(string); name != "" {
					in["display_name"] = name + " · collective"
				}
				page.Integrations = append(page.Integrations, in)
			}
		} else if page.Owns {
			page.Integrations = append(page.Integrations, in)
		}
	}
	// Visiting an announcement forum marks it as seen for this partner.
	if page.IsAnnouncement {
		s.markAnnouncementsSeen(r.Context(), sess)
	}
	s.render(w, "forum_detail.html", page)
}

// handleAnnouncementsSeen dismisses the announcements banner without navigating
// to the forum — stamps last_seen and redirects back to the referring page.
func (s *server) handleAnnouncementsSeen(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.markAnnouncementsSeen(r.Context(), sess)
	http.Redirect(w, r, refererPath(r), http.StatusSeeOther)
}

// refererPath returns the path and query of the page on this host that sent the
// request, or "/" when the Referer is missing or names any other host.
func refererPath(r *http.Request) string {
	u, err := url.Parse(r.Header.Get("Referer"))
	if err != nil || !strings.EqualFold(u.Host, r.Host) {
		return "/"
	}
	return localPathOr(u.RequestURI(), "/")
}

// ---- POST /forums/{id}/discussions ----------------------------------------

func (s *server) handleStartDiscussion(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	forumID := r.PathValue("id")
	_ = r.ParseForm()
	topic := strings.TrimSpace(r.FormValue("topic"))
	text := strings.TrimSpace(r.FormValue("text"))
	if topic == "" || text == "" {
		http.Redirect(w, r, "/forums/"+url.PathEscape(forumID)+"/discussions/new", http.StatusSeeOther)
		return
	}
	body, _ := json.Marshal(map[string]string{"topic": topic, "text": text})
	respBody, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/forums/"+url.PathEscape(forumID)+"/discussions", body)
	if err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("start discussion failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	var resp map[string]any
	_ = json.Unmarshal(respBody, &resp)
	if id, ok := resp["discussion_id"].(string); ok && id != "" {
		http.Redirect(w, r, "/discussions/"+url.PathEscape(id), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/forums/"+url.PathEscape(forumID), http.StatusSeeOther)
}

// ---- GET /discussions/{id} ------------------------------------------------

func (s *server) handleDiscussionDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	discussionID := r.PathValue("id")
	page := DiscussionDetailPage{
		basePage:     basePage{Title: "Discussion", Me: sess, Section: "forums"},
		DiscussionID: discussionID,
	}
	resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/discussions/"+url.PathEscape(discussionID))
	if err != nil {
		page.Error = "discussion fetch failed: " + err.Error()
		s.render(w, "discussion_detail.html", page)
		return
	}
	page.Discussion = resp
	page.Messages = discussionMessages(resp)
	page.NextCursor, _ = resp["next_cursor"].(string)
	page.PollSeconds = pollSecondsFrom(resp)
	// #601: the initial load is capped server-side (discussionPageSize) —
	// HasOlder/OlderCursor drive the "Load older messages" control.
	page.HasOlder, _ = resp["has_older"].(bool)
	page.OlderCursor, _ = resp["prev_cursor"].(string)
	s.render(w, "discussion_detail.html", page)
}

// discussionMessages reads a discussion response's messages, turning each
// agent reply's safeguards into the shape the ai_safeguards partial renders.
func discussionMessages(resp map[string]any) []map[string]any {
	messages := listFromMap(resp, "messages")
	for _, m := range messages {
		if sg, ok := m["safeguards"].(map[string]any); ok {
			m["safeguards"] = parseAgentSafeguards(sg)
		}
	}
	return messages
}

// ---- GET /discussions/{id}/messages/older?before= -------------------------

// handleDiscussionMessagesOlder is the manual "Load older messages" endpoint
// (#601) — a backward page, fully independent of the live-poll's forward
// cursor above (different query param, different trigger: a click, not a
// timer/SSE ping). Returns older message cards to PREPEND above the current
// thread, plus a new load_older_control pointing further back (or an end
// marker once exhausted).
func (s *server) handleDiscussionMessagesOlder(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	discussionID := r.PathValue("id")
	before := r.URL.Query().Get("before")
	resp, err := s.gatewayGetJSON(r.Context(), sess,
		"/v1/discussions/"+url.PathEscape(discussionID)+"?before="+url.QueryEscape(before))
	if err != nil {
		http.Error(w, "discussion fetch failed", http.StatusBadGateway)
		return
	}
	frag := discussionOlderFragment{
		DiscussionID: discussionID,
		Messages:     discussionMessages(resp),
	}
	frag.HasOlder, _ = resp["has_older"].(bool)
	frag.OlderCursor, _ = resp["prev_cursor"].(string)
	s.renderFragment(w, "discussion_older_fragment", frag)
}

// ---- GET /discussions/{id}/messages?since= --------------------------------

// handleDiscussionMessagesFragment is the live-update poll endpoint (ADR-0141,
// Slice 1a). It returns only messages newer than ?since= as appendable cards
// plus the out-of-band poller with the advanced cursor. A non-200 lets htmx flip
// the reader's indicator to "Offline" rather than silently going stale.
func (s *server) handleDiscussionMessagesFragment(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	discussionID := r.PathValue("id")
	since := r.URL.Query().Get("since")
	resp, err := s.gatewayGetJSON(r.Context(), sess,
		"/v1/discussions/"+url.PathEscape(discussionID)+"?since="+url.QueryEscape(since))
	if err != nil {
		http.Error(w, "discussion fetch failed", http.StatusBadGateway)
		return
	}
	frag := discussionMessagesFragment{
		OOB:          true,
		DiscussionID: discussionID,
		Messages:     discussionMessages(resp),
		PollSeconds:  pollSecondsFrom(resp),
	}
	frag.NextCursor, _ = resp["next_cursor"].(string)
	s.renderFragment(w, "discussion_messages_fragment", frag)
}

// ---- POST /discussions/{id}/messages --------------------------------------

func (s *server) handlePostDiscussionMessage(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	discussionID := r.PathValue("id")
	_ = r.ParseForm()
	text := strings.TrimSpace(r.FormValue("text"))
	if text == "" {
		http.Redirect(w, r, "/discussions/"+url.PathEscape(discussionID), http.StatusSeeOther)
		return
	}
	body, _ := json.Marshal(map[string]string{"text": text})
	if _, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost,
		"/v1/discussions/"+url.PathEscape(discussionID)+"/messages", body); err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("post failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/discussions/"+url.PathEscape(discussionID), http.StatusSeeOther)
}

// ---- POST /forums/{id}/notifications ---------------------------------------

// handleForumNotificationsPref persists this Partner's per-forum notification
// toggle (#365, ADR-0080) — surfaced on the forum's Settings tab. The write is
// through the shared preferences store; the notifier reads the same row
// directly to decide whether to notify this Partner about this forum's
// activity, so there's nothing else to wire on the read side.
//
// POST /forums/{id}/notifications   (form: enabled=true|false)
func (s *server) handleForumNotificationsPref(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	forumID := r.PathValue("id")
	_ = r.ParseForm()
	s.setForumNotifications(r.Context(), sess, forumID, r.FormValue("enabled") == "true")
	http.Redirect(w, r, "/forums/"+url.PathEscape(forumID)+"?flash=Notification+preference+saved.&tab=settings", http.StatusSeeOther)
}

// ---- POST /forums/{id}/archive ----------------------------------------------

// handleForumArchive proxies the registry's soft-archive (creator or collective
// admin — the registry decides, ADR-0037). The forum and its threads disappear
// from every list; the rows stay for audit and the future retention sweep.
func (s *server) handleForumArchive(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	forumID := r.PathValue("id")
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPost, "/v1/forums/"+url.PathEscape(forumID)+"/archive", nil)
	if err != nil || status != http.StatusOK {
		http.Redirect(w, r, "/forums/"+url.PathEscape(forumID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/forums", http.StatusSeeOther)
}
