// Schedule spine web UI (ADR-0162 S2) — the availability editor (a Profile
// tab), the booking flow off a person's context, the booking detail page, and
// the inbox surface. web stays a thin proxy to the gateway's schedule/booking
// endpoints (ADR-0023); every write here is a straight gatewayCall forward.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// commonIANAZones seeds the timezone picker's <datalist> — a deliberately
// short, high-coverage list, not the full tz database. The browser's own
// Intl.DateTimeFormat().resolvedOptions().timeZone fills a sensible default on
// load; typing anything else still submits as free text, validated
// server-side by the gateway's time.LoadLocation check (ADR-0162 §5).
var commonIANAZones = []string{
	"UTC",
	"Europe/London", "Europe/Dublin", "Europe/Paris", "Europe/Berlin", "Europe/Madrid",
	"Europe/Rome", "Europe/Amsterdam", "Europe/Lisbon", "Europe/Warsaw", "Europe/Athens",
	"Europe/Moscow", "Europe/Istanbul", "Europe/Zurich", "Europe/Stockholm",
	"America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles",
	"America/Anchorage", "America/Sao_Paulo", "America/Mexico_City", "America/Toronto",
	"America/Vancouver", "America/Bogota", "America/Argentina/Buenos_Aires",
	"Africa/Cairo", "Africa/Johannesburg", "Africa/Lagos", "Africa/Nairobi",
	"Asia/Dubai", "Asia/Karachi", "Asia/Kolkata", "Asia/Dhaka", "Asia/Bangkok",
	"Asia/Jakarta", "Asia/Singapore", "Asia/Hong_Kong", "Asia/Shanghai", "Asia/Tokyo",
	"Asia/Seoul", "Asia/Manila", "Asia/Kuala_Lumpur",
	"Australia/Perth", "Australia/Adelaide", "Australia/Sydney", "Australia/Brisbane",
	"Pacific/Auckland", "Pacific/Honolulu", "Pacific/Fiji",
}

// weekdayNames matches the gateway's storage convention: 0=Sunday..6=Saturday
// (same as Go's time.Weekday), so no translation happens anywhere in this seam.
var weekdayNames = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

// ---- Schedule page (top-level, not a Profile tab — windows, exceptions, ----
// ---- booking settings, agent policy by requester) --------------------------

type SchedulePage struct {
	basePage
	Schedule  map[string]any
	IANAZones []string
	// Members backs the S5 agent-policy requester picker (NAME, never a UUID).
	Members []map[string]any
	Error   string
	Notice  string // toasted by injectFlashes; scheduleProxyRedirect sets it
	// Bookings backs the Bookings tab (found missing in the S6 walkthrough —
	// there was no page anywhere to see what you'd booked). Every booking
	// involving the caller, any status, newest first; each row gets a
	// "counterparty"/"role" key added server-side (NAME, never a UUID).
	Bookings []map[string]any
	// NewFeedURL carries the outbound iCal feed's subscribe URL right after
	// create/rotate. The raw token is only ever returned once (ADR-0162 S3),
	// so the session holds it until this page shows it.
	NewFeedURL string
	// FeedHasToken backs the Bookings tab's "Enable"/"Regenerate" toggle.
	FeedHasToken bool
	// MyAgents backs the Agent policy tab's front-desk picker — the caller's
	// own non-withdrawn agents, NAME never a raw id (ADR-0073).
	MyAgents []map[string]any
	// FrontDeskAgentID is the caller's currently-designated scheduling front
	// desk, if any — added so the Agent policy tab can set/see/clear the
	// designation without a trip to that agent's own detail page (found
	// missing during the S6 walkthrough).
	FrontDeskAgentID string
}

// handleSchedule renders the self-service availability editor (ADR-0162 S2)
// as its own top-level page rather than a Profile tab — it grew past
// "profile detail" once S4/S5 added booking-mode settings and the
// agent-policy editor, per the maintainer's 2026-07-12 call.
func (s *server) handleSchedule(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	page := SchedulePage{
		basePage:   basePage{Title: "Schedule", Me: sess, Section: "schedule"},
		Error:      s.pageMessage(w, r, "error"),
		Notice:     s.pageMessage(w, r, "notice"),
		IANAZones:  commonIANAZones,
		NewFeedURL: s.takeSecret(w, &sess.NewFeedURL),
	}
	page.Schedule = s.fetchSchedule(r.Context(), sess)
	handles := map[string]string{}
	if members, err := s.allMembers(r.Context(), sess); err == nil {
		page.Members = members
		for _, m := range page.Members {
			handles[str(m["partner_id"])] = firstNonEmpty(str(m["display_name"]), str(m["username"]))
		}
	}
	if rows, err := s.gatewayListAll(r.Context(), sess, "/v1/bookings"); err == nil {
		myID := ""
		if sess != nil {
			myID = sess.PartnerID
		}
		for _, b := range rows {
			bookerID := str(b["booker_partner_id"])
			bookeeID := str(b["bookee_partner_id"])
			if bookerID == myID {
				b["role"] = "booker"
				b["counterparty"] = firstNonEmpty(handles[bookeeID], bookeeID)
			} else {
				b["role"] = "bookee"
				b["counterparty"] = firstNonEmpty(handles[bookerID], bookerID)
			}
			page.Bookings = append(page.Bookings, b)
		}
		sort.SliceStable(page.Bookings, func(i, j int) bool {
			return firstNonEmpty(str(page.Bookings[i]["updated_at"]), str(page.Bookings[i]["created_at"])) >
				firstNonEmpty(str(page.Bookings[j]["updated_at"]), str(page.Bookings[j]["created_at"]))
		})
	}
	page.FeedHasToken = s.scheduleFeedHasToken(r.Context(), sess)
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(sess.Username)+"/agents"); err == nil {
		for _, a := range listFromMap(resp, "agents") {
			if str(a["withdrawn_at"]) == "" {
				page.MyAgents = append(page.MyAgents, a)
			}
		}
	}
	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/schedule/agent-grant"); err == nil {
		page.FrontDeskAgentID = str(resp["agent_id"])
	}
	s.render(w, "schedule.html", page)
}

// scheduleFeedHasToken reports whether the caller already has an active
// outbound iCal feed token — best-effort, "no" on a failed read (the
// Bookings tab just offers "Enable" again rather than erroring the page).
func (s *server) scheduleFeedHasToken(ctx context.Context, sess *session) bool {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/schedule/feed-token")
	if err != nil {
		return false
	}
	has, _ := resp["has_token"].(bool)
	return has
}

// handleScheduleFeedTokenCreate creates the caller's outbound iCal feed token
// if none is active yet. The raw URL is only ever returned once (ADR-0162
// S3) — the session holds it for the page after the redirect, which shows it
// once. It is never put in an address.
func (s *server) handleScheduleFeedTokenCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.scheduleFeedTokenAction(w, r, sess, "/v1/schedule/feed-token")
}

// handleScheduleFeedTokenRotate revokes the caller's current feed token (if
// any) and issues a new one — the old subscribe URL 404s on its very next
// poll (OQ5: no grace period), so any calendar client subscribed to it needs
// to be re-pointed at the new URL this returns.
func (s *server) handleScheduleFeedTokenRotate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.scheduleFeedTokenAction(w, r, sess, "/v1/schedule/feed-token/rotate")
}

func (s *server) scheduleFeedTokenAction(w http.ResponseWriter, r *http.Request, sess *session, path string) {
	back := "/schedule?tab=bookings"
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, path, nil)
	if err != nil {
		http.Redirect(w, r, back+"&notice=unreachable", http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", aclErrorReason(resp, "the collective refused that change")), http.StatusSeeOther)
		return
	}
	var out struct {
		FeedURL string `json:"feed_url"`
	}
	if json.Unmarshal(resp, &out) == nil && out.FeedURL != "" {
		s.stashSecret(&sess.NewFeedURL, out.FeedURL)
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&notice=saved", http.StatusSeeOther)
}

// handleScheduleAgentGrantSet designates one of the caller's own agents as
// their scheduling front desk, from the Agent policy tab's picker — a
// shortcut alongside the existing per-agent Designate button (found missing
// during the S6 walkthrough: the only way in was a trip to that agent's own
// detail page, even though every other S5 control lives on this page).
func (s *server) handleScheduleAgentGrantSet(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	back := "/schedule?tab=agent-policy"
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "bad form"), http.StatusSeeOther)
		return
	}
	agentID := strings.TrimSpace(r.FormValue("agent_id"))
	if agentID == "" {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "pick an agent first"), http.StatusSeeOther)
		return
	}
	body, _ := json.Marshal(map[string]bool{"granted": true})
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/agents/"+url.PathEscape(agentID)+"/schedule-grant", body)
	if err != nil {
		http.Redirect(w, r, back+"&notice=unreachable", http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", aclErrorReason(resp, "that agent couldn't be designated")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&notice=saved", http.StatusSeeOther)
}

// handleScheduleAgentGrantUnset removes the caller's current front-desk
// designation, whichever agent holds it — the grant endpoint requires a
// specific agent id, so this reads the current grant back first rather than
// asking the Agent policy tab's form to know which agent it's clearing.
func (s *server) handleScheduleAgentGrantUnset(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	back := "/schedule?tab=agent-policy"
	resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/schedule/agent-grant")
	if err != nil {
		http.Redirect(w, r, back+"&notice=unreachable", http.StatusSeeOther)
		return
	}
	agentID := str(resp["agent_id"])
	if agentID == "" {
		http.Redirect(w, r, back+"&notice=saved", http.StatusSeeOther)
		return
	}
	body, _ := json.Marshal(map[string]bool{"granted": false})
	if _, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/agents/"+url.PathEscape(agentID)+"/schedule-grant", body); err != nil || status != http.StatusOK {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "couldn't remove the designation"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&notice=saved", http.StatusSeeOther)
}

func weekdayName(w any) string {
	n := toInt(w)
	if n < 0 || n > 6 {
		return "?"
	}
	return weekdayNames[n]
}

// ---- Availability editor (Profile → Availability tab) ----------------------

// fetchSchedule loads the caller's own windows/exceptions/settings for the
// Profile tab. Best-effort: a failed read renders an empty editor rather than
// erroring the whole profile page. has_calendar drives the auto-confirm
// option's capability-by-exposure gate (ADR-0162 §2) — "auto" is only offered
// once a live iCal/CalDAV integration exists.
func (s *server) fetchSchedule(ctx context.Context, sess *session) map[string]any {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/schedule/availability")
	if err != nil {
		// Keep the degrade contract: an empty map, not a partial one — the
		// template treats any non-empty map as a loaded editor.
		return map[string]any{}
	}
	resp["has_calendar"] = s.hasCalendarIntegration(ctx, sess)
	// agent_policies backs the per-relationship editor (OQ7's settled grain,
	// ADR-0162 S5) — resolved to booker NAMEs here (ADR-0073: never a UUID in
	// the UI), best-effort like everything else on this tab.
	resp["agent_policies"] = s.agentPoliciesWithNames(ctx, sess)
	return resp
}

// agentPoliciesWithNames enriches the caller's explicit relationship
// overrides with the booker's display name, resolved from the member list —
// the same best-effort handle lookup handleBookingDetail uses.
func (s *server) agentPoliciesWithNames(ctx context.Context, sess *session) []map[string]any {
	policies, _, err := s.gatewayGetArray(ctx, sess, "/v1/schedule/agent-policies")
	if err != nil || len(policies) == 0 {
		return nil
	}
	handles := map[string]string{}
	if members, err := s.allMembers(ctx, sess); err == nil {
		for _, m := range members {
			handles[str(m["partner_id"])] = firstNonEmpty(str(m["username"]), str(m["display_name"]))
		}
	}
	out := make([]map[string]any, 0, len(policies))
	for _, p := range policies {
		bookerID := str(p["booker_partner_id"])
		p["booker_handle"] = firstNonEmpty(handles[bookerID], bookerID)
		out = append(out, p)
	}
	return out
}

// hasCalendarIntegration reports whether the caller has at least one
// ical/caldav integration among their own instances. Best-effort: a failed
// list read is treated as "no" — the auto-confirm option simply stays hidden
// rather than the whole profile page erroring.
func (s *server) hasCalendarIntegration(ctx context.Context, sess *session) bool {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/integrations")
	if err != nil {
		return false
	}
	list, _ := resp["integrations"].([]any)
	for _, raw := range list {
		row, _ := raw.(map[string]any)
		kind, _ := row["kind"].(string)
		if kind == "ical" || kind == "caldav" {
			return true
		}
	}
	return false
}

// shortWeekdayAbbr is the compact form used in the card-summary chip
// ("Tue & Thu mornings"), distinct from weekdayName's full form used in the
// editor's own window list.
var shortWeekdayAbbr = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

// cardScheduleSummary renders the FR8 migration seam (ADR-0162 §7): once a
// contractor card is brought on board it has a real partner identity, so the
// card shows the structured weekly windows instead of the freetext enum that
// used to live on contractor_cards.availability. Derived from the bookable
// slots over the next 14 days (the same read the booking flow uses — no new
// backend permission surface needed since it's open to any collective
// member), grouped by weekday and a coarse time-of-day. Empty string when the
// person has configured no availability yet or the read fails.
func (s *server) cardScheduleSummary(ctx context.Context, sess *session, partnerID string) string {
	if partnerID == "" {
		return ""
	}
	slots, _, err := s.gatewayGetArray(ctx, sess, "/v1/schedule/partners/"+url.PathEscape(partnerID)+"/slots")
	if err != nil || len(slots) == 0 {
		return ""
	}
	seenDay := map[int]bool{}
	var days []int
	morning, afternoon, evening := 0, 0, 0
	for _, sl := range slots {
		start := str(sl["starts_at"])
		t, err := time.Parse(time.RFC3339, start)
		if err != nil {
			continue
		}
		wd := int(t.Weekday())
		if !seenDay[wd] {
			seenDay[wd] = true
			days = append(days, wd)
		}
		switch {
		case t.Hour() < 12:
			morning++
		case t.Hour() < 17:
			afternoon++
		default:
			evening++
		}
	}
	if len(days) == 0 {
		return ""
	}
	sort.Ints(days)
	dayLabels := make([]string, 0, len(days))
	for _, d := range days {
		dayLabels = append(dayLabels, shortWeekdayAbbr[d])
	}
	part := "mornings"
	switch {
	case afternoon >= morning && afternoon >= evening:
		part = "afternoons"
	case evening >= morning && evening >= afternoon:
		part = "evenings"
	}
	return strings.Join(dayLabels, " & ") + " " + part
}

func (s *server) handleScheduleWindowCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	body, _ := json.Marshal(map[string]any{
		"weekday":    atoiOrNil(r.FormValue("weekday")),
		"start_time": r.FormValue("start_time"),
		"end_time":   r.FormValue("end_time"),
		"timezone":   strings.TrimSpace(r.FormValue("timezone")),
	})
	s.scheduleProxyRedirect(w, r, sess, http.MethodPost, "/v1/schedule/availability/windows", "windows", body)
}

func (s *server) handleScheduleWindowDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.scheduleProxyRedirect(w, r, sess, http.MethodDelete, "/v1/schedule/availability/windows/"+url.PathEscape(r.PathValue("id")), "windows", nil)
}

func (s *server) handleScheduleExceptionCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	body, _ := json.Marshal(map[string]any{
		"start_date": r.FormValue("start_date"),
		"end_date":   r.FormValue("end_date"),
		"kind":       r.FormValue("kind"),
		"note":       r.FormValue("note"),
	})
	s.scheduleProxyRedirect(w, r, sess, http.MethodPost, "/v1/schedule/availability/exceptions", "exceptions", body)
}

func (s *server) handleScheduleExceptionDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.scheduleProxyRedirect(w, r, sess, http.MethodDelete, "/v1/schedule/availability/exceptions/"+url.PathEscape(r.PathValue("id")), "exceptions", nil)
}

func (s *server) handleScheduleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	confirmationMode := strings.TrimSpace(r.FormValue("confirmation_mode"))
	if confirmationMode == "" {
		confirmationMode = "human"
	}
	body, _ := json.Marshal(map[string]any{
		"slot_duration_minutes": atoiOrZero(r.FormValue("slot_duration_minutes")),
		// The gateway is the enforcement point for "auto requires a live
		// calendar" (capability-by-exposure, ADR-0162 §2) — the form only
		// hides the option; a stale/tampered POST still gets rejected there.
		"confirmation_mode": confirmationMode,
	})
	s.scheduleProxyRedirect(w, r, sess, http.MethodPut, "/v1/schedule/settings", "settings", body)
}

// scheduleProxyRedirect forwards a schedule-editor write to the gateway and
// lands back on the same Schedule page tab either way — a failure surfaces
// as a flash (Error query param), matching the rest of the web tier's
// proxy-and-redirect convention (ADR-0023). section is the tabpanel id the
// caller's form lives on (windows/exceptions/settings/agent-policy), so the
// redirect returns to the tab the Partner was actually working in.
func (s *server) scheduleProxyRedirect(w http.ResponseWriter, r *http.Request, sess *session, method, path, section string, body []byte) {
	resp, status, err := s.gatewayCall(r.Context(), sess, method, path, body)
	back := "/schedule?tab=" + section
	if err != nil {
		http.Redirect(w, r, back+"&notice=unreachable", http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		reason := aclErrorReason(resp, "the collective refused that change")
		http.Redirect(w, r, s.messageURL(w, r, back, "error", reason), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&notice=saved", http.StatusSeeOther)
}

func atoiOrZero(s string) int {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// atoiOrNil lets the weekday field round-trip as JSON null (not 0) when
// blank, matching the gateway's *int weekday requirement (0 is a valid
// weekday — Sunday — so it must be distinguishable from "not sent").
func atoiOrNil(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return atoiOrZero(s)
}

// ---- Booking flow (from a person's context) --------------------------------

// bookingSlotWindowDays matches the gateway's own default 14-day slots
// window (handleListSlots) — the web page pages through the 60-day horizon
// (slotHorizonDays, same constant name on the gateway) 14 days at a time via
// Earlier/Later, plus a jump-to-date field for going straight to a day.
const bookingSlotWindowDays = 14
const bookingHorizonDays = 60

type BookingNewPage struct {
	basePage
	Handle      string
	DisplayName string
	BookeeID    string
	// Days groups the bookee's free slots by calendar date (server-side UTC
	// date of the slot start) for the "pick a day, then a slot" flow.
	Days []bookingDay
	// Links backs the optional "attach to an existing collaboration" picker —
	// review/consultancy/discussion threads the caller is already party to,
	// resolved by NAME (never a UUID), value-encoded "kind|id".
	Links []scheduleLinkOption
	Error string
	// From/PrevFrom/NextFrom back the Earlier/Later window navigation and the
	// jump-to-date field (all YYYY-MM-DD). PrevFrom/NextFrom are "" when that
	// direction would go before today or past the 60-day booking horizon —
	// the template hides the button rather than linking to a rejected range.
	From     string
	PrevFrom string
	NextFrom string
}

type bookingDay struct {
	Date  string // YYYY-MM-DD
	Label string // human weekday + date
	Slots []map[string]any
}

type scheduleLinkOption struct {
	Value string // "review|<id>" etc — split server-side on submit
	Label string
}

// handleBookingNew renders the "book time with X" flow off a person's context
// (ADR-0162 §3/§7): a day/slot picker plus the required purpose and an
// optional collaboration link. ?from=YYYY-MM-DD moves the 14-day slot window
// (Earlier/Later + jump-to-date, capped at today..today+60d — the gateway's
// own booking horizon) — found missing during the S6 manual walkthrough: the
// page only ever showed the gateway's default next-14-days window, with no
// way for a booker to look further ahead.
func (s *server) handleBookingNew(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	handle := r.PathValue("handle")
	bookeeID, displayName := s.partnerForHandle(r.Context(), sess, handle)
	if bookeeID == "" {
		page := BookingNewPage{
			basePage: basePage{Title: "Book time with " + handle, Me: sess, Section: "network"},
			Handle:   handle,
			Error:    "couldn't find that person, or their profile is private",
		}
		s.renderStatus(w, "booking_new.html", http.StatusNotFound, page)
		return
	}
	page := BookingNewPage{
		basePage:    basePage{Title: "Book time with " + displayName, Me: sess, Section: "network"},
		Handle:      handle,
		Error:       s.pageMessage(w, r, "error"),
		BookeeID:    bookeeID,
		DisplayName: displayName,
	}

	today := time.Now().UTC().Truncate(24 * time.Hour)
	from := today
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := time.Parse("2006-01-02", v); err == nil && !t.Before(today) {
			from = t
		}
	}
	page.From = from.Format("2006-01-02")
	if prev := from.AddDate(0, 0, -bookingSlotWindowDays); !prev.Before(today) {
		page.PrevFrom = prev.Format("2006-01-02")
	}
	if next := from.AddDate(0, 0, bookingSlotWindowDays); !next.After(today.AddDate(0, 0, bookingHorizonDays)) {
		page.NextFrom = next.Format("2006-01-02")
	}

	slotsPath := "/v1/schedule/partners/" + url.PathEscape(bookeeID) + "/slots?from=" + page.From
	if slots, _, err := s.gatewayGetArray(r.Context(), sess, slotsPath); err == nil {
		page.Days = groupSlotsByDay(slots)
	} else {
		page.Error = "couldn't load their availability right now"
	}

	page.Links = s.collaborationLinkOptions(r.Context(), sess)
	s.render(w, "booking_new.html", page)
}

// groupSlotsByDay buckets slots by the calendar date of their (UTC) start,
// preserving chronological order within and across days.
func groupSlotsByDay(slots []map[string]any) []bookingDay {
	order := []string{}
	byDate := map[string][]map[string]any{}
	for _, sl := range slots {
		start := str(sl["starts_at"])
		if len(start) < 10 {
			continue
		}
		date := start[:10]
		if _, seen := byDate[date]; !seen {
			order = append(order, date)
		}
		byDate[date] = append(byDate[date], sl)
	}
	out := make([]bookingDay, 0, len(order))
	for _, d := range order {
		out = append(out, bookingDay{Date: d, Label: dayLabel(d), Slots: byDate[d]})
	}
	return out
}

// dayLabel renders a YYYY-MM-DD bucket as a human day heading ("Tuesday, 28
// July 2026") — found repetitive during the S6 walkthrough: every slot button
// used to repeat the day and date the heading already states, just to show a
// single time. Falls back to the raw date string on a malformed input rather
// than erroring the whole page.
func dayLabel(d string) string {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return d
	}
	return t.Format("Monday, 2 January 2006")
}

// collaborationLinkOptions lists the review/consultancy/discussion threads the
// caller is already party to, for the booking form's optional "attach to an
// existing collaboration" picker — a NAME dropdown, never a UUID text box.
// Reuses the same home-stream sources as streamForMe rather than a new read.
func (s *server) collaborationLinkOptions(ctx context.Context, sess *session) []scheduleLinkOption {
	collabs, _ := s.streamForMe(ctx, sess)
	out := []scheduleLinkOption{}
	seen := map[string]bool{} // streamForMe can surface the same thread from more than one feed
	for _, c := range collabs {
		if c.Kind != "review" && c.Kind != "consultancy" && c.Kind != "discussion" {
			continue
		}
		_, rawID, ok := strings.Cut(c.ID, ":")
		if !ok {
			continue
		}
		value := c.Kind + "|" + rawID
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, scheduleLinkOption{
			Value: value,
			Label: c.Title + " (" + c.Kind + ")",
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// handleBookingCreate proxies the hold-create form (ADR-0162 §3): a required
// purpose, the chosen slot, and an optional collaboration link split back out
// of the picker's "kind|id" value.
func (s *server) handleBookingCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	sourceKind, sourceID := "", ""
	if link := r.FormValue("link"); link != "" {
		if k, id, ok := strings.Cut(link, "|"); ok {
			sourceKind, sourceID = k, id
		}
	}
	body, _ := json.Marshal(map[string]string{
		"bookee_partner_id": r.FormValue("bookee_partner_id"),
		"starts_at":         r.FormValue("starts_at"),
		"ends_at":           r.FormValue("ends_at"),
		"purpose":           r.FormValue("purpose"),
		"source_kind":       sourceKind,
		"source_id":         sourceID,
	})
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/bookings", body)
	back := "/people/" + url.PathEscape(r.FormValue("handle")) + "/book"
	if err != nil {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "couldn't reach the collective"), http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", aclErrorReason(resp, "that time couldn't be held")), http.StatusSeeOther)
		return
	}
	var created map[string]any
	_ = json.Unmarshal(resp, &created)
	http.Redirect(w, r, "/bookings/"+url.PathEscape(str(created["booking_id"]))+"?notice=requested", http.StatusSeeOther)
}

// ---- Booking detail ---------------------------------------------------------

type BookingDetailPage struct {
	basePage
	Booking      map[string]any
	BookerHandle string
	BookeeHandle string
	IsBookee     bool
	IsBooker     bool
	CollabHref   string // link to the anchored collaboration, if any
	CollabTitle  string
	BookeeTZ     string // the bookee's schedule timezone, for the "their time is" note
	Error        string
	Notice       string
	// Messages is the hold's Q&A thread (ADR-0162 S5), sender handles resolved
	// server-side. Empty on a booking that never had one, or a failed read.
	Messages []map[string]any
}

// handleBookingDetail renders one booking (ADR-0162 §3): status, both
// timestamps (the viewer's browser converts to local time client-side; the
// bookee's configured zone is noted alongside), purpose, the anchored
// collaboration link if any, and the lifecycle actions the viewer's role
// allows.
func (s *server) handleBookingDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	page := BookingDetailPage{
		basePage: basePage{Title: "Booking", Me: sess, Section: "home"},
		Notice:   s.pageMessage(w, r, "notice"),
		Error:    s.pageMessage(w, r, "error"),
	}
	resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/bookings/"+url.PathEscape(id))
	if err != nil {
		s.renderStatus(w, "booking_detail.html", http.StatusNotFound, BookingDetailPage{
			basePage: basePage{Title: "Booking", Me: sess, Section: "home"},
			Error:    "booking not found",
		})
		return
	}
	page.Booking = resp

	handles := map[string]string{}
	if members, err := s.allMembers(r.Context(), sess); err == nil {
		for _, m := range members {
			handles[str(m["partner_id"])] = firstNonEmpty(str(m["username"]), str(m["display_name"]))
		}
	}
	bookerID := str(resp["booker_partner_id"])
	bookeeID := str(resp["bookee_partner_id"])
	page.BookerHandle = firstNonEmpty(handles[bookerID], bookerID)
	page.BookeeHandle = firstNonEmpty(handles[bookeeID], bookeeID)
	if sess != nil {
		page.IsBookee = sess.PartnerID == bookeeID
		page.IsBooker = sess.PartnerID == bookerID
	}

	// The bookee's configured timezone — best-effort, for the "their time is in
	// <tz>" note (ADR-0162 §5: availability is always IANA-anchored).
	if aresp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/schedule/availability?partner_id="+url.QueryEscape(bookeeID)); err == nil {
		for _, w := range listFromMap(aresp, "windows") {
			if tz := str(w["timezone"]); tz != "" {
				page.BookeeTZ = tz
				break
			}
		}
	}

	if sk := str(resp["source_kind"]); sk != "" {
		page.CollabHref = collabHref(kindToPrefix[sk], str(resp["source_id"]))
		page.CollabTitle = sk
	}

	if msgs, _, err := s.gatewayGetArray(r.Context(), sess, "/v1/bookings/"+url.PathEscape(id)+"/messages"); err == nil {
		for _, m := range msgs {
			senderKind := str(m["sender_kind"])
			label := "them"
			switch {
			case senderKind == "agent":
				label = "their agent"
			case str(m["sender_partner_id"]) == bookerID:
				label = page.BookerHandle
			case str(m["sender_partner_id"]) == bookeeID:
				label = page.BookeeHandle
			}
			m["sender_label"] = label
			page.Messages = append(page.Messages, m)
		}
	}
	s.render(w, "booking_detail.html", page)
}

func (s *server) handleBookingConfirm(w http.ResponseWriter, r *http.Request) {
	s.bookingTransition(w, r, "confirm")
}

func (s *server) handleBookingDecline(w http.ResponseWriter, r *http.Request) {
	s.bookingTransition(w, r, "decline")
}

// handleBookingICSDownload streams the single-booking .ics the gateway
// builds (ADR-0162 S3) — the "add to calendar" day-one export, gated by the
// same booker/bookee visibility as the booking detail page itself.
func (s *server) handleBookingICSDownload(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodGet, "/v1/bookings/"+url.PathEscape(id)+"/ics", nil)
	if err != nil || status != http.StatusOK {
		http.Error(w, "calendar file unavailable", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"booking-"+id+".ics\"")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// handleBookingCancel requires a reason before cancelling (found missing
// during the S6 walkthrough — a cancelled booking gave the other party no
// idea why). Rather than a new schema column, it reuses the hold's existing
// Q&A thread (booking_messages, ADR-0162 S5): the reason is posted as an
// ordinary message — attributed to the canceller, visible to both parties —
// before the cancel transition itself runs. The gateway's write-gate for
// posting a message only checks booker/bookee membership, not booking status,
// so this works whether the cancel comes from a hold or a confirmed booking.
func (s *server) handleBookingCancel(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	back := "/bookings/" + url.PathEscape(id)
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "say a word about why you're cancelling — the other party will see it"), http.StatusSeeOther)
		return
	}
	msgBody, _ := json.Marshal(map[string]string{"body": reason})
	if resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/bookings/"+url.PathEscape(id)+"/messages", msgBody); err != nil || status != http.StatusOK {
		if err != nil {
			http.Redirect(w, r, s.messageURL(w, r, back, "error", "couldn't reach the collective — the booking wasn't cancelled"), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, s.messageURL(w, r, back, "error", aclErrorReason(resp, "your reason couldn't be posted — the booking wasn't cancelled")), http.StatusSeeOther)
		return
	}
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/bookings/"+url.PathEscape(id)+"/cancel", nil)
	if err != nil {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "couldn't reach the collective"), http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", aclErrorReason(resp, "that action was refused")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"?notice=cancelled", http.StatusSeeOther)
}

func (s *server) bookingTransition(w http.ResponseWriter, r *http.Request, verb string) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/bookings/"+url.PathEscape(id)+"/"+verb, nil)
	back := "/bookings/" + url.PathEscape(id)
	if err != nil {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "couldn't reach the collective"), http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", aclErrorReason(resp, "that action was refused")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"?notice="+verb+"ed", http.StatusSeeOther)
}

// handleBookingEscalate is the requester's (or bookee's) always-available
// "ask for a human" (ADR-0162 §2 S5 fail-open invariant) — a thin proxy, the
// gateway owns the one-way semantics.
func (s *server) handleBookingEscalate(w http.ResponseWriter, r *http.Request) {
	s.bookingTransition(w, r, "escalate")
}

// handleBookingMessageCreate posts one turn on a hold's Q&A thread.
func (s *server) handleBookingMessageCreate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")
	_ = r.ParseForm()
	body, _ := json.Marshal(map[string]string{"body": r.FormValue("body")})
	back := "/bookings/" + url.PathEscape(id)
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/bookings/"+url.PathEscape(id)+"/messages", body)
	if err != nil {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", "couldn't reach the collective"), http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		http.Redirect(w, r, s.messageURL(w, r, back, "error", aclErrorReason(resp, "that message wasn't sent")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"?notice=messaged", http.StatusSeeOther)
}

// handleAgentPolicyUpsert / handleAgentPolicyDelete proxy the per-relationship
// agent policy editor (OQ7's settled grain) on the Profile Availability tab.
func (s *server) handleAgentPolicyUpsert(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	body, _ := json.Marshal(map[string]string{
		"booker_partner_id": r.FormValue("booker_partner_id"),
		"level":             r.FormValue("level"),
	})
	s.scheduleProxyRedirect(w, r, sess, http.MethodPut, "/v1/schedule/agent-policies", "agent-policy", body)
}

func (s *server) handleAgentPolicyDelete(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	bookerID := r.PathValue("booker_partner_id")
	s.scheduleProxyRedirect(w, r, sess, http.MethodDelete, "/v1/schedule/agent-policies/"+url.PathEscape(bookerID), "agent-policy", nil)
}
