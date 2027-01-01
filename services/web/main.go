// Web — htmx-rendered Partner-facing UI for the Collective platform.
//
// Handler files:
//   - session.go      session store, requireAuth middleware
//   - auth_oidc.go    OIDC login/callback/logout flow
//   - page_types.go   page template data structs
//   - handlers_agents.go   agent detail, ACL, builder wizard
//   - handlers_other.go    inbox, reviews, consultancy, forums, billing, etc.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/env"
	"github.com/eyelock/collective/libs/svcclient"
)

// Build-time version, commit SHA, and branch, injected via -ldflags.
var (
	appVersion = "dev"
	appCommit  = "unknown"
	appBranch  = "unknown"
)

//go:embed templates/*.html templates/partials/*.html static/*
var assets embed.FS

// markdownGoldmark is the one safe (non-unsafe) goldmark converter used
// everywhere markdown is rendered — the "markdown" template func below, and
// diffview.go's markdown-diff renderer. Raw HTML in the source is escaped,
// not passed through (no html.WithUnsafe()) — reusing this single instance
// means the diff card's markdown rendering carries the exact same escaping
// guarantees as an ordinary concierge reply, never a looser one.
var markdownGoldmark = goldmark.New(goldmark.WithExtensions(
	extension.Table,
	extension.Strikethrough,
	extension.TaskList,
))

// renderMarkdownSafe converts markdown to HTML via markdownGoldmark, falling
// back to escaped raw text on a conversion error.
func renderMarkdownSafe(s string) string {
	var buf bytes.Buffer
	if err := markdownGoldmark.Convert([]byte(s), &buf); err != nil {
		return template.HTMLEscapeString(s)
	}
	return buf.String()
}

const (
	defaultPort      = "7500"
	defaultIssuer    = "http://localhost:8080/realms/c0"
	defaultClientID  = "collective-platform"
	defaultAudience  = "collective-platform"
	defaultRegistry  = "http://localhost:7101"
	defaultGateway   = "http://localhost:7100"
	defaultMeter     = "http://localhost:7300"
	defaultConcierge = "http://localhost:7200"
)

type server struct {
	logger             *slog.Logger
	issuer             string // dev-default issuer (OIDC_ISSUER_URL); prod uses collectives map
	clientID           string
	registry           svcclient.Caller
	gateway            svcclient.Caller
	meter              svcclient.Caller
	concierge          svcclient.Caller
	authn              *auth.Authenticator
	publicBaseURL      string
	gitBaseURL         string // public base URL for git bundle endpoints (REGISTRY_GIT_URL)
	gatewayPublicURL   string // public base URL of the gateway, for the inbound webhook URLs shown to admins (GATEWAY_PUBLIC_URL)
	gatewayURL         string // internal gateway base URL (GATEWAY_URL); dev fallback for the Slack manifest event Request URL
	registryURL        string // internal registry base URL, surfaced on /about for admins
	conciergeURL       string // internal concierge base URL, surfaced on /about for admins
	securityScannerURL string // internal security-scanner base URL, surfaced on /about for admins (ADR-0174, #555); empty when SECURITY_SCANNER_URL is unset
	version            string // injected at build time via -ldflags (appVersion)
	commit             string // injected at build time via -ldflags (appCommit)
	branch             string // injected at build time via -ldflags (appBranch)
	versionProbeToken  string // VERSION_PROBE_TOKEN; "" disables the GET /version probe (404)

	// collectives maps hostname → per-collective OIDC config (ADR-0104 Phase 3).
	// Loaded from the collectives table at startup; empty in dev (hostname IS NULL).
	collectives map[string]*collectiveOIDC

	// One template tree per page: base.html + that page's .html merged into
	// a separate *template.Template. This isolates the `{{define "content"}}`
	// blocks so multi-page templates don't shadow each other.
	templates map[string]*template.Template

	mu       sync.Mutex
	sessions map[string]*session
	pkce     map[string]string
}

// parseTemplates builds one template tree per page (base.html + page .html).
func parseTemplates() (map[string]*template.Template, error) {
	// Cache-busting token for the embedded stylesheet: a short content hash of
	// collective.css, recomputed on every build. base.html appends it as
	// ?v={{assetVer}} so a browser fetches the fresh file after each rebuild
	// instead of serving a stale cached copy (a recurring dev papercut).
	// Hash collective.css AND every app JS file under static/js (the scripts were
	// extracted out of base.html into cacheable files), so editing any one of them
	// bumps the token and the browser refetches instead of serving a stale copy.
	assetVer := "dev"
	h := sha256.New()
	wrote := false
	if b, err := assets.ReadFile("static/collective.css"); err == nil {
		h.Write(b)
		wrote = true
	}
	if entries, err := assets.ReadDir("static/js"); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if b, err := assets.ReadFile("static/js/" + e.Name()); err == nil {
				h.Write([]byte(e.Name()))
				h.Write(b)
				wrote = true
			}
		}
	}
	if wrote {
		assetVer = hex.EncodeToString(h.Sum(nil))[:10]
	}

	funcs := template.FuncMap{
		"safe":     func(s string) template.HTML { return template.HTML(s) },
		"assetVer": func() string { return assetVer },
		// conciergeError safely reads the Error field from any page struct.
		// concierge_drawer is rendered from both full-page handlers (which have
		// their own Error fields or none) and the ConciergePage fragment; using
		// .Error directly in the template would crash for structs without the field.
		"conciergeError": func(data any) string {
			v := reflect.ValueOf(data)
			if v.Kind() == reflect.Pointer {
				v = v.Elem()
			}
			if v.Kind() == reflect.Struct {
				if f := v.FieldByName("Error"); f.IsValid() && f.Kind() == reflect.String {
					return f.String()
				}
			}
			return ""
		},
		"currentYear":   func() int { return time.Now().Year() },
		"credentialURL": credentialURL,
		// frontmatterJSON re-serialises a skill's decoded frontmatter map back to
		// a JSON string for form round-tripping (never the raw map[...] literal).
		"frontmatterJSON": frontmatterJSON,
		// storeItemsJSON serialises each bind-picker store's items as a parallel
		// array-of-{value,label} so the item dropdown can repopulate client-side
		// when the store select changes (ADR-0079 reference-an-item control).
		"storeItemsJSON": storeItemsJSON,
		// startChoices builds the "Start something" kind chooser menu, threading
		// the optional counterparty handle through each link (ADR-0073 Pass B).
		"startChoices": startKindChoices,
		// startTitle/startSubhead reflect the chosen kind in the create form head
		// ("New task" / "Ask a question" …) so the user keeps track of WHAT they're
		// creating rather than a generic "Start something".
		"startTitle":   startKindTitle,
		"startSubhead": startKindSubhead,
		"markdown": func(s string) template.HTML {
			return template.HTML(renderMarkdownSafe(s))
		},
		"acls": func(v any) string {
			if v == nil {
				return "(empty)"
			}
			slice, ok := v.([]any)
			if !ok || len(slice) == 0 {
				return "(empty)"
			}
			parts := make([]string, 0, len(slice))
			for _, row := range slice {
				m, ok := row.(map[string]any)
				if !ok {
					continue
				}
				subj, _ := m["subject_label"].(string)
				if subj == "" {
					subj, _ = m["subject"].(string)
				}
				lvl, _ := m["level"].(string)
				parts = append(parts, subj+"="+lvl)
			}
			if len(parts) == 0 {
				return "(empty)"
			}
			return strings.Join(parts, ", ")
		},
		"hasPrefix": strings.HasPrefix,
		"hasLevel": func(levels any, name string) bool {
			switch xs := levels.(type) {
			case []string:
				for _, x := range xs {
					if x == name {
						return true
					}
				}
			case []any:
				for _, x := range xs {
					if s, ok := x.(string); ok && s == name {
						return true
					}
				}
			}
			return false
		},
		"dict": func(args ...any) (map[string]any, error) {
			if len(args)%2 != 0 {
				return nil, fmt.Errorf("dict: odd argument count")
			}
			out := make(map[string]any, len(args)/2)
			for i := 0; i < len(args); i += 2 {
				k, ok := args[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict: keys must be strings")
				}
				out[k] = args[i+1]
			}
			return out, nil
		},
		// cfg reads one non-secret credential field from an integration row's
		// config projection (ADR-0097 edit-form prefill). Nil-safe: the add
		// form passes no row, and rows without config prefill nothing.
		"cfg": func(row any, key string) string {
			m, _ := row.(map[string]any)
			c, _ := m["config"].(map[string]any)
			v, _ := c[key].(string)
			return v
		},
		// credSet says whether a credential KEY holds a saved value
		// (creds_present — names only, never values), so the edit form can
		// mark write-only secrets as "saved" instead of looking unset.
		"credSet": func(row any, key string) bool {
			m, _ := row.(map[string]any)
			keys, _ := m["creds_present"].([]any)
			for _, k := range keys {
				if s, _ := k.(string); s == key {
					return true
				}
			}
			return false
		},
		// spineLabel/spineIcon (ADR-0180) name the four spine domains — the SAME
		// icons the dashboard's spine filter chips use (services/web/templates/
		// home.html), so a credential's "can be used for" chips read as the same
		// concept, not a lookalike.
		"spineLabel": spineLabel,
		"spineIcon":  spineIcon,
		// kindCeiling looks up a kind's spine ceiling from the credential-kind
		// catalog (/v1/integration-kinds) — the add-form's capability checkboxes
		// read this rather than hardcoding their own copy of spinesForKind.
		"kindCeiling": func(kinds []map[string]any, kind string) []any {
			for _, k := range kinds {
				if kk, _ := k["kind"].(string); kk == kind {
					spines, _ := k["spines"].([]any)
					return spines
				}
			}
			return nil
		},
		// spineEnabled says whether a credential row's enabled_spines includes
		// the given spine — drives the Credentials list's "off" vs enabled chip.
		"spineEnabled": func(row any, spine any) bool {
			m, _ := row.(map[string]any)
			s, _ := spine.(string)
			return rowHasSpine(m, s)
		},
		// shortDate trims an ISO/RFC3339 timestamp to its calendar date for the
		// narrow stream date column — absolute and muted, the same convention every
		// other timestamp in the web tier uses (integrations table, conversation
		// turns, notifications), just clipped to fit.
		"shortDate": shortDate,
		// weekdayName renders the schedule spine's 0=Sunday..6=Saturday weekday
		// int (ADR-0162 §5, matches Go's time.Weekday) as its English name, for
		// the availability editor's window list.
		"weekdayName": weekdayName,
		// llmVendors — the single known-vendor list (ADR-0119/0147) shared by
		// the BYOK key form and the catalogue "Add a model" form, so both
		// vendor <select>s always agree with each other and with dispatch.
		"llmVendors": llmVendorOptions,
		// noPriceSet words a cost made only of calls with no price.
		"noPriceSet": noPriceSet,
		// statusPill renders the one canonical status badge — a single source of
		// truth instead of the three inline patterns the binding/ticket/forum
		// templates each grew. The status drives the CSS modifier (col-pill-open,
		// -in_progress, -closed, -public, …) and a humanised label (underscores
		// to spaces). The status comes from a trusted enum; sanitise the class
		// regardless so it can never break out of the attribute.
		"statusPill": func(v any) template.HTML {
			s, _ := v.(string)
			if s == "" {
				return template.HTML(`<small>—</small>`)
			}
			class := strings.Map(func(r rune) rune {
				if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
					return r
				}
				return -1
			}, strings.ToLower(s))
			label := template.HTMLEscapeString(strings.ReplaceAll(s, "_", " "))
			return template.HTML(`<span class="col-pill col-pill-` + class + `">` + label + `</span>`)
		},
		// inviteStatusBadge renders a Partner-invite status as a Basecoat badge —
		// one variant per state so the column reads as one consistent set (not a
		// lone pill floating above plain text): pending stands out (primary),
		// accepted is neutral-done, revoked is destructive, expired is muted.
		"inviteStatusBadge": func(v any) template.HTML {
			s, _ := v.(string)
			if s == "" {
				return template.HTML(`<small>—</small>`)
			}
			cls := "badge-secondary"
			switch s {
			case "pending":
				cls = "badge-primary"
			case "accepted":
				cls = "badge-secondary"
			case "revoked":
				cls = "badge-destructive"
			case "expired":
				cls = "badge-outline"
			}
			return template.HTML(`<span class="` + cls + `">` + template.HTMLEscapeString(s) + `</span>`)
		},
		// tierBadge renders a member's tier as a colour-coded chip so the column is
		// one consistent set (Partner was plain text next to the Associate chip).
		"tierBadge": func(v any) template.HTML {
			switch t, _ := v.(string); t {
			case "partner":
				return template.HTML(`<span class="col-pill col-pill-partner">Partner</span>`)
			case "associate":
				return template.HTML(`<span class="col-pill col-pill-associate">Associate</span>`)
			case "":
				return template.HTML(`<small>—</small>`)
			default:
				return template.HTML(`<span class="col-pill">` + template.HTMLEscapeString(t) + `</span>`)
			}
		},
		// roleBadge renders a collective role name as a chip, colour-coded so an
		// elevated role (admin) stands out from ordinary roles at a glance.
		"roleBadge": func(v any) template.HTML {
			name, _ := v.(string)
			cls := "col-pill"
			if strings.Contains(strings.ToLower(name), "admin") {
				cls = "col-pill col-pill-admin"
			}
			return template.HTML(`<span class="` + cls + `">` + template.HTMLEscapeString(name) + `</span>`)
		},
		// interactionStatusPill renders an interaction status chip — 'ok' reads as
		// resolved (green), anything else as a muted/expired chip. One helper so
		// /me, the agent detail usage table and /costs colour status identically
		// (these hand-rolled the same ok→green / else→grey mapping separately).
		"interactionStatusPill": func(v any) template.HTML {
			s, _ := v.(string)
			if s == "" {
				return template.HTML(`<small>—</small>`)
			}
			cls := "col-pill col-pill-expired"
			if s == "ok" {
				cls = "col-pill col-pill-resolved"
			}
			return template.HTML(`<span class="` + cls + `">` + template.HTMLEscapeString(s) + `</span>`)
		},
		// assigneeLabel renders a task's assignee from its summary row. The
		// handler resolves assignee_name; without one the kind stands alone,
		// never an id (ADR-0073). "—" means unassigned.
		"assigneeLabel": func(row any) template.HTML {
			m, ok := row.(map[string]any)
			if !ok {
				return template.HTML(`<small>—</small>`)
			}
			kind := ""
			if a, _ := m["assignee_agent"].(string); a != "" {
				kind = "agent"
			} else if p, _ := m["assignee_partner"].(string); p != "" {
				kind = "partner"
			} else {
				return template.HTML(`<small>—</small>`)
			}
			name, _ := m["assignee_name"].(string)
			return template.HTML(`<span class="col-pill">` + kind + `</span> ` + template.HTMLEscapeString(name))
		},
		// draftBadge renders the ADR-0072 draft badge for a task whose lifecycle is
		// "draft" (uncommitted quick-capture); committed tickets render nothing.
		"draftBadge": func(lifecycle any) template.HTML {
			if s, _ := lifecycle.(string); s == "draft" {
				return template.HTML(`<span class="col-pill col-pill-draft" title="Uncommitted — promote to make it a ticket">draft</span>`)
			}
			return template.HTML("")
		},
		// adapterLabel is the human name for an adapter type, for deep-link copy
		// ("Continue in Slack →", "View on GitHub →"). The deep-link URL itself
		// is computed server-side by the gateway (it has the binding + the Slack
		// workspace identity) and arrives on the binding as deep_link.
		"adapterLabel": func(adapterType any) string {
			switch a, _ := adapterType.(string); a {
			case "slack":
				return "Slack"
			case "github-issues", "github":
				return "GitHub"
			case "jira":
				return "JIRA"
			case "email":
				return "email"
			case "anthropic":
				return "Anthropic"
			case "openai":
				return "OpenAI"
			default:
				s, _ := adapterType.(string)
				return s
			}
		},
		// adapterIcon returns a scannable glyph for an adapter type. Uses the
		// vendored Font Awesome *solid* set (the brands webfont isn't vendored,
		// so fa-slack/fa-github would render as empty boxes): a channel hash for
		// Slack, the issue dot-circle for GitHub, an envelope for email.
		"adapterIcon": func(adapterType any) template.HTML {
			cls := "fa-plug"
			switch a, _ := adapterType.(string); a {
			case "slack":
				cls = "fa-hashtag"
			case "github-issues":
				cls = "fa-dot-circle"
			case "email":
				cls = "fa-envelope"
			}
			return template.HTML(`<i class="fas ` + cls + ` col-adapter-icon" aria-hidden="true"></i>`)
		},
		// providerConsole maps an adapter type to the external page where its
		// credentials are managed, so a member can jump straight out to (re)issue
		// a token or open the app config. Type-level, not instance-level: the
		// token/app page is the same for every instance of a type. Returns nil for
		// adapters with no stable console (email/SMTP and S3 — providers vary), so
		// the template's {{with}} renders nothing.
		"providerConsole": func(adapterType any) map[string]string {
			switch a, _ := adapterType.(string); a {
			case "slack":
				return map[string]string{"url": "https://api.slack.com/apps/", "label": "Slack apps"}
			case "github-issues", "github-discussions", "github-repo":
				return map[string]string{"url": "https://github.com/settings/tokens", "label": "GitHub tokens"}
			case "jira":
				return map[string]string{"url": "https://id.atlassian.com/manage-profile/security/api-tokens", "label": "Atlassian API tokens"}
			case "anthropic":
				return map[string]string{"url": "https://console.anthropic.com/settings/keys", "label": "Anthropic console"}
			case "openai":
				return map[string]string{"url": "https://platform.openai.com/api-keys", "label": "OpenAI API keys"}
			}
			return nil
		},
		// icon returns an inline lucide SVG by name — ONE source per glyph so a
		// given intent (delete=trash, add=plus, …) looks identical everywhere.
		// Self-hosted FA is a subset (no regen), so button/UI icons use inline SVG.
		// Sized 16px; Basecoat's .btn svg rule resizes it inside buttons.
		"icon": func(name string) template.HTML {
			paths := map[string]string{
				"plus":       `<path d="M5 12h14"/><path d="M12 5v14"/>`,
				"check":      `<path d="M20 6 9 17l-5-5"/>`,
				"trash":      `<path d="M3 6h18"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/><line x1="10" x2="10" y1="11" y2="17"/><line x1="14" x2="14" y1="11" y2="17"/>`,
				"x":          `<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`,
				"pencil":     `<path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"/><path d="m15 5 4 4"/>`,
				"play":       `<polygon points="6 3 20 12 6 21 6 3"/>`,
				"copy":       `<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`,
				"more":       `<circle cx="12" cy="12" r="1"/><circle cx="12" cy="5" r="1"/><circle cx="12" cy="19" r="1"/>`,
				"wand":       `<path d="m21.64 3.64-1.28-1.28a1.21 1.21 0 0 0-1.72 0L2.36 18.64a1.21 1.21 0 0 0 0 1.72l1.28 1.28a1.2 1.2 0 0 0 1.72 0L21.64 5.36a1.2 1.2 0 0 0 0-1.72Z"/><path d="m14 7 3 3"/><path d="M5 6v4"/><path d="M19 14v4"/><path d="M10 2v2"/><path d="M7 8H3"/><path d="M21 16h-4"/><path d="M11 3H9"/>`,
				"download":   `<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" x2="12" y1="15" y2="3"/>`,
				"send":       `<path d="M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11z"/><path d="m21.854 2.147-10.94 10.939"/>`,
				"key":        `<path d="m15.5 7.5 2.3 2.3a1 1 0 0 0 1.4 0l2.1-2.1a1 1 0 0 0 0-1.4L19 4"/><path d="m21 2-9.6 9.6"/><circle cx="7.5" cy="15.5" r="5.5"/>`,
				"eye":        `<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>`,
				"transfer":   `<path d="m16 3 4 4-4 4"/><path d="M20 7H4"/><path d="m8 21-4-4 4-4"/><path d="M4 17h16"/>`,
				"archive":    `<rect width="20" height="5" x="2" y="3" rx="1"/><path d="M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8"/><path d="M10 12h4"/>`,
				"ban":        `<circle cx="12" cy="12" r="10"/><path d="m4.9 4.9 14.2 14.2"/>`,
				"reset":      `<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/>`,
				"userPlus":   `<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><line x1="19" x2="19" y1="8" y2="14"/><line x1="22" x2="16" y1="11" y2="11"/>`,
				"checkBadge": `<path d="M3.85 8.62a4 4 0 0 1 4.78-4.77 4 4 0 0 1 6.74 0 4 4 0 0 1 4.78 4.78 4 4 0 0 1 0 6.74 4 4 0 0 1-4.77 4.78 4 4 0 0 1-6.75 0 4 4 0 0 1-4.78-4.77 4 4 0 0 1 0-6.76Z"/><path d="m9 12 2 2 4-4"/>`,
				// User-menu row icons (ADR-0176-era admin IA pass) — lucide user /
				// shield / settings-gear / dollar-sign / log-out. "dollar" reuses the
				// exact path already inlined for the Costs sidebar link, for visual
				// consistency between the two places Costs now appears.
				"user":     `<path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2"/><circle cx="12" cy="7" r="4"/>`,
				"shield":   `<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/>`,
				"settings": `<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/>`,
				"dollar":   `<line x1="12" x2="12" y1="2" y2="22"/><path d="M17 5H9.5a3.5 3.5 0 0 0 0 7h5a3.5 3.5 0 0 1 0 7H6"/>`,
				"logout":   `<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><polyline points="16 17 21 12 16 7"/><line x1="21" x2="9" y1="12" y2="12"/>`,
				// Alert icons (ADR-0124) — lucide info / triangle-alert / circle-check / circle-x.
				"info":    `<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>`,
				"warning": `<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>`,
				"success": `<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>`,
				"error":   `<circle cx="12" cy="12" r="10"/><path d="m15 9-6 6"/><path d="m9 9 6 6"/>`,
				"bot":     `<path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/>`,
				// "Load older messages" control (#601) — lucide chevron-up.
				"chevronUp": `<path d="m18 15-6-6-6 6"/>`,
				// Booking slot-window Earlier/Later navigation — lucide chevron-left/right.
				"chevronLeft":  `<path d="m15 18-6-6 6-6"/>`,
				"chevronRight": `<path d="m9 18 6-6-6-6"/>`,
			}
			p, ok := paths[name]
			if !ok {
				return ""
			}
			return template.HTML(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` + p + `</svg>`)
		},
		// relTime renders an RFC3339 timestamp as a short relative label ("2h
		// ago", "3d ago") for scannable list tables — the full timestamp still
		// rides the element's title attribute for anyone who needs precision.
		// A malformed/empty input falls back to the raw string rather than
		// erroring the render.
		"relTime": func(iso string) string {
			t, err := time.Parse(time.RFC3339, iso)
			if err != nil {
				return iso
			}
			d := time.Since(t)
			switch {
			case d < time.Minute:
				return "just now"
			case d < time.Hour:
				return fmt.Sprintf("%dm ago", int(d/time.Minute))
			case d < 24*time.Hour:
				return fmt.Sprintf("%dh ago", int(d/time.Hour))
			case d < 30*24*time.Hour:
				return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
			default:
				return t.Format("Jan 2, 2006")
			}
		},
		// initials renders up to two uppercase letters for an avatar chip —
		// first letters of the first two words, or the first two letters of a
		// single word ("Kai" -> "KA"). Parenthetical qualifiers on bot/mask
		// display names ("Kai (Platform)") are stripped first — without this,
		// the "(" of the second field became the second initial ("K(").
		"initials": func(name string) string {
			if i := strings.IndexByte(name, '('); i >= 0 {
				name = name[:i]
			}
			fields := strings.Fields(name)
			switch len(fields) {
			case 0:
				return ""
			case 1:
				r := []rune(fields[0])
				if len(r) < 2 {
					return strings.ToUpper(string(r))
				}
				return strings.ToUpper(string(r[:2]))
			default:
				a := []rune(fields[0])[:1]
				b := []rune(fields[1])[:1]
				return strings.ToUpper(string(a) + string(b))
			}
		},
		// navGroup maps a page's .Section to which sidebar nav group it belongs
		// to, so base.html can carry that group's hue (ADR-0176-era admin IA
		// pass) into the page itself — a page-title color, not a full re-theme.
		// Empty for anything outside the three grouped sections (Associate-only
		// pages, /profile, /about, ...): those render with no hue at all.
		"navGroup": func(section string) string {
			switch section {
			case "home", "schedule", "agents", "skills", "stores":
				return "expertise"
			case "discover", "directory", "forums", "network":
				return "collective"
			case "admin", "nominations":
				return "admin"
			default:
				return ""
			}
		},
	}

	baseBytes, err := assets.ReadFile("templates/base.html")
	if err != nil {
		return nil, fmt.Errorf("base template read: %w", err)
	}
	// Shared partials: feature fragments ({{define}} blocks) factored out of
	// base.html into templates/partials/*.html. Each is parsed into every page's
	// template set — the same shared scope base.html provides — so both full-page
	// renders and the htmx fragment endpoints can reference them by name.
	partialEntries, err := assets.ReadDir("templates/partials")
	if err != nil {
		return nil, fmt.Errorf("partials dir read: %w", err)
	}
	var partials [][]byte
	for _, pe := range partialEntries {
		if pe.IsDir() || !strings.HasSuffix(pe.Name(), ".html") {
			continue
		}
		b, err := assets.ReadFile("templates/partials/" + pe.Name())
		if err != nil {
			return nil, fmt.Errorf("partial read %s: %w", pe.Name(), err)
		}
		partials = append(partials, b)
	}
	entries, err := assets.ReadDir("templates")
	if err != nil {
		return nil, fmt.Errorf("templates dir read: %w", err)
	}
	templates := map[string]*template.Template{}
	for _, e := range entries {
		if e.IsDir() || e.Name() == "base.html" || !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		pageBytes, err := assets.ReadFile("templates/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("page template read %s: %w", e.Name(), err)
		}
		t, err := template.New(e.Name()).Funcs(funcs).Parse(string(baseBytes))
		if err != nil {
			return nil, fmt.Errorf("base parse %s: %w", e.Name(), err)
		}
		for _, pb := range partials {
			if _, err := t.Parse(string(pb)); err != nil {
				return nil, fmt.Errorf("partial parse for %s: %w", e.Name(), err)
			}
		}
		if _, err := t.Parse(string(pageBytes)); err != nil {
			return nil, fmt.Errorf("page parse %s: %w", e.Name(), err)
		}
		templates[e.Name()] = t
	}
	return templates, nil
}

// shortDate trims an ISO/RFC3339 timestamp to its calendar date (2006-01-02) for
// the narrow stream date column. An empty or unparseable value renders nothing
// (not a dash) so a row with no known date stays quiet rather than noisy.
func shortDate(v any) string {
	s, _ := v.(string)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Format("2006-01-02")
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.Format("2006-01-02")
	}
	// Fall back to the leading date portion if it's already date-prefixed.
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return ""
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	port := getenv("WEB_PORT", defaultPort)
	issuer := getenv("OIDC_ISSUER_URL", defaultIssuer)
	issuers := parseIssuerURLs(issuer)
	clientID := getenv("OIDC_CLIENT_ID", defaultClientID)
	audience := getenv("OIDC_AUDIENCE", defaultAudience)
	dbURL := getenv("DATABASE_URL", "postgres://collective:dev@localhost:5432/collective?sslmode=disable")
	registry := getenv("REGISTRY_URL", defaultRegistry)
	gateway := getenv("GATEWAY_URL", defaultGateway)
	meter := getenv("METER_URL", defaultMeter)
	concierge := getenv("CONCIERGE_URL", defaultConcierge)
	publicBaseURL := getenv("WEB_PUBLIC_URL", "http://localhost:"+port)
	gitBaseURL := getenv("REGISTRY_GIT_URL", registry)
	docsDir := getenv("DOCS_DIR", "../../docs")
	// The inbound webhook endpoints live on the gateway — a different service
	// from web, often on a different public host. There's no safe default
	// (guessing the web host shows a URL that 404s), so leave it empty when
	// unset; the admin page renders a clear placeholder until an operator sets
	// GATEWAY_PUBLIC_URL to the gateway's real public base.
	gatewayPublicURL := getenv("GATEWAY_PUBLIC_URL", "")
	// Admin-only mesh URL shown on /about (ADR-0174, #555) — empty (not
	// "http://localhost:7700") when unset, so an unconfigured scanner reads as
	// unconfigured rather than a guessed default that 404s.
	securityScannerURL := getenv("SECURITY_SCANNER_URL", "")
	// Token gate for the GET /version deployed-release probe. Empty (the default)
	// keeps the route 404 — the check is opt-in via an operator-set env value.
	versionProbeToken := getenv("VERSION_PROBE_TOKEN", "")

	ctx := context.Background()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("postgres connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		logger.Error("postgres ping failed", "err", err)
		os.Exit(1)
	}

	templates, err := parseTemplates()
	if err != nil {
		logger.Error("template parse failed", "err", err)
		os.Exit(1)
	}

	authn, err := auth.NewMulti(ctx, issuers, audience)
	if err != nil {
		logger.Error("auth init failed (is Keycloak reachable?)", "err", err)
		os.Exit(1)
	}

	// Derive URL scheme from publicBaseURL for collectiveOIDC.PublicBaseURL.
	scheme := "https"
	if strings.HasPrefix(publicBaseURL, "http://") {
		scheme = "http"
	}
	collectives, err := loadCollectives(ctx, pool, issuers, clientID, audience, scheme)
	if err != nil {
		logger.Error("collective config load failed", "err", err)
		os.Exit(1)
	}
	logger.Info("collective resolver ready", "count", len(collectives))

	srv := &server{
		logger:             logger,
		issuer:             issuer,
		clientID:           clientID,
		registry:           svcclient.New(registry),
		gateway:            svcclient.New(gateway),
		meter:              svcclient.New(meter),
		concierge:          svcclient.New(concierge),
		authn:              authn,
		publicBaseURL:      publicBaseURL,
		gitBaseURL:         gitBaseURL,
		gatewayPublicURL:   gatewayPublicURL,
		gatewayURL:         gateway,
		registryURL:        registry,
		conciergeURL:       concierge,
		securityScannerURL: securityScannerURL,
		version:            appVersion,
		commit:             appCommit,
		branch:             appBranch,
		versionProbeToken:  versionProbeToken,
		collectives:        collectives,
		templates:          templates,
		sessions:           map[string]*session{},
		pkce:               map[string]string{},
	}

	mux := srv.routes(docsDir)

	httpSrv := &http.Server{
		Addr:    ":" + port,
		Handler: withLogging(logger, srv.handler(mux)),
		// Sane global defaults. A request that waits on a model extends its own
		// write deadline (slow_reply.go, the concierge ask) through
		// http.NewResponseController, which statusWriter's Unwrap allows.
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("web service listening", "port", port, "issuers", issuers, "client", clientID)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("listen failed", "err", err)
			os.Exit(1)
		}
	}()

	gcStop := make(chan struct{})
	go srv.sessionGC(gcStop)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	close(gcStop)
	logger.Info("web service shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	_, _ = w.Write([]byte(`{"service":"web","status":"ok"}`))
}

func (s *server) handleStatic(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	f, err := assets.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	switch strings.ToLower(path.Ext(p)) {
	case ".css":
		w.Header().Set("Content-Type", "text/css")
	case ".js":
		w.Header().Set("Content-Type", "application/javascript")
	case ".woff2":
		w.Header().Set("Content-Type", "font/woff2")
	case ".woff":
		w.Header().Set("Content-Type", "font/woff")
	}
	_, _ = io.Copy(w, f)
}

func (s *server) handleWorkspaceOverview(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := WorkspaceOverviewPage{
		basePage: basePage{Title: slug + " — workspace", Me: sess, Section: "overview"},
		Slug:     slug,
	}
	ws, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug))
	if err != nil {
		page.Error = "Workspace fetch failed: " + err.Error()
		s.render(w, "workspace.html", page)
		return
	}
	page.Workspace = ws
	members, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/members")
	if err == nil {
		if m, ok := members["members"].([]any); ok {
			for _, row := range m {
				if mm, ok := row.(map[string]any); ok {
					page.Members = append(page.Members, mm)
				}
			}
		}
	}
	agents, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agents")
	if err == nil {
		if a, ok := agents["agents"].([]any); ok {
			for _, row := range a {
				if aa, ok := row.(map[string]any); ok {
					page.Agents = append(page.Agents, aa)
				}
			}
		}
	}
	s.render(w, "workspace.html", page)
}

func registryIdentity(sess *session) svcclient.Identity {
	return svcclient.Identity{Bearer: sess.AccessToken}
}

// registryGetJSON panics upstream401{} on a 401 — see requireAuth.
func (s *server) registryGetJSON(ctx context.Context, sess *session, urlPath string) (map[string]any, error) {
	m, err := s.registry.GetJSON(ctx, urlPath, registryIdentity(sess))
	var se *svcclient.StatusError
	if errors.As(err, &se) && se.Status == http.StatusUnauthorized {
		panic(upstream401{})
	}
	return m, err
}

func (s *server) render(w http.ResponseWriter, name string, data any) {
	s.renderStatus(w, name, http.StatusOK, data)
}

func (s *server) renderStatus(w http.ResponseWriter, name string, status int, data any) {
	tpl, ok := s.templates[name]
	if !ok {
		s.logger.Error("template not found", "name", name)
		http.Error(w, "template not found: "+name, http.StatusInternalServerError)
		return
	}
	// Central, global injection of the top-bar bell badge. Every full-page render
	// flows through here, and every page-data struct embeds basePage, so this is
	// the single point that keeps the unseen count live and consistent across the
	// whole authenticated UI. Best-effort: a failed read leaves the badge at 0.
	data = s.injectUnseenCount(data)
	data = s.injectFlashes(data)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := tpl.ExecuteTemplate(w, name, data); err != nil {
		s.logger.Error("template execute failed", "name", name, "err", err)
	}
}

// injectUnseenCount populates the embedded basePage.UnseenCount /
// .UnseenCountCapped for an authenticated full-page render, via one cheap
// best-effort gateway read. It works for any page-data struct that embeds
// basePage by value: it copies the struct, locates the embedded basePage, and —
// when a session is present and the count hasn't already been set — fills it in.
// Anything that doesn't fit the shape (fragments, error pages, non-struct data)
// is returned untouched.
func (s *server) injectUnseenCount(data any) any {
	rv := reflect.ValueOf(data)
	if rv.Kind() != reflect.Struct {
		return data
	}
	// Make an addressable copy so the field is settable; templates receive a value
	// anyway, so mutating a copy is the right scope (no shared-state surprises).
	copyPtr := reflect.New(rv.Type())
	copyPtr.Elem().Set(rv)
	bp := copyPtr.Elem().FieldByName("basePage")
	if !bp.IsValid() || bp.Kind() != reflect.Struct {
		return data
	}
	meField := bp.FieldByName("Me")
	countField := bp.FieldByName("UnseenCount")
	cappedField := bp.FieldByName("UnseenCountCapped")
	if !meField.IsValid() || !countField.IsValid() || !countField.CanSet() {
		return data
	}
	sess, _ := meField.Interface().(*session)
	if sess == nil {
		return data
	}
	// Respect a count a handler set explicitly.
	if countField.Int() != 0 {
		return data
	}
	count, capped, _ := s.unseenCount(context.Background(), sess)
	if count == 0 {
		return data
	}
	countField.SetInt(int64(count))
	if cappedField.IsValid() && cappedField.CanSet() && cappedField.Kind() == reflect.Bool {
		cappedField.SetBool(capped)
	}
	return copyPtr.Elem().Interface()
}

// injectFlashes collects a page's after-action feedback into the embedded
// basePage.Flashes, which base.html renders as Basecoat toasts. It mirrors
// injectUnseenCount: copy the struct, locate basePage, fill the field, return
// the copy. Anything that doesn't fit the shape (fragments, non-struct data)
// is returned untouched.
//
// Only the explicit flash fields become toasts: Notice / Flash (success) and
// FlashErr (a sticky error — stays until dismissed). The page-state fields —
// Error (page/load/validation errors, often shown in place of content) and
// Notes (soft page warnings) — deliberately stay inline as Basecoat alerts;
// toasting them would double-render the replace-content pages and let a load
// failure flash away over a broken page.
func (s *server) injectFlashes(data any) any {
	rv := reflect.ValueOf(data)
	if rv.Kind() != reflect.Struct {
		return data
	}
	copyPtr := reflect.New(rv.Type())
	copyPtr.Elem().Set(rv)
	elem := copyPtr.Elem()
	bp := elem.FieldByName("basePage")
	if !bp.IsValid() || bp.Kind() != reflect.Struct {
		return data
	}
	flashes := bp.FieldByName("Flashes")
	if !flashes.IsValid() || !flashes.CanSet() {
		return data
	}

	var out []Flash
	addStr := func(field, category string, sticky bool) {
		f := elem.FieldByName(field)
		if f.IsValid() && f.Kind() == reflect.String {
			if v := f.String(); v != "" {
				out = append(out, Flash{Category: category, Msg: v, Sticky: sticky})
			}
		}
	}
	addStr("Notice", "success", false)
	addStr("Flash", "success", false)
	addStr("FlashErr", "error", true)
	if len(out) == 0 {
		return data
	}
	flashes.Set(reflect.ValueOf(out))
	return copyPtr.Elem().Interface()
}

// isCollectiveAdmin calls the registry directly (not the panicking registryCall
// choke point) — it's evaluated during the OAuth callback, before a session
// cookie exists and before any requireAuth-wrapped route can recover a panic.
func (s *server) isCollectiveAdmin(ctx context.Context, sess *session) bool {
	_, status, err := s.registry.Call(ctx, http.MethodGet, "/v1/admin/members", nil, registryIdentity(sess))
	return err == nil && status == http.StatusOK
}

// isAssociate reports whether the logged-in member has an introducer edge — the
// tier signal (ADR-0120): an Associate does (200 from /v1/me/introducer), a full
// Partner does not (404). Drives the Associate face + /associate home now that
// everyone logs in via real OIDC. Fails safe to Partner on error. Calls the
// registry directly — see isCollectiveAdmin.
func (s *server) isAssociate(ctx context.Context, sess *session) bool {
	_, status, err := s.registry.Call(ctx, http.MethodGet, "/v1/me/introducer", nil, registryIdentity(sess))
	return err == nil && status == http.StatusOK
}

func (s *server) renderFragment(w http.ResponseWriter, fragmentName string, data any) {
	for _, tpl := range s.templates {
		if tpl.Lookup(fragmentName) != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := tpl.ExecuteTemplate(w, fragmentName, data); err != nil {
				s.logger.Error("fragment execute failed", "name", fragmentName, "err", err)
				http.Error(w, "fragment render failed: "+err.Error(), http.StatusInternalServerError)
			}
			return
		}
	}
	http.Error(w, "fragment not found: "+fragmentName, http.StatusInternalServerError)
}

func randomID(byteLen int) string {
	b := make([]byte, byteLen)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// newConversationID mints a UUIDv4 for the ADR-0078 conversation grouping key.
// It must be UUID-shaped: the gateway parses /v1/conversations/{id} with
// uuid.Parse and the notifications subject_id column is a UUID. crypto/rand is
// already this package's randomness source (randomID above); a v4 layout needs
// only the version/variant bits set, so no new dependency is pulled in.
func newConversationID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// isLocalURL reports whether a redirect target taken from a request stays on
// this site: an absolute path with a single leading "/", holding no backslash
// and no control character. Every such target goes through this check.
func isLocalURL(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, `/\`) {
		return false
	}
	return !strings.ContainsFunc(p, func(c rune) bool { return c == '\\' || unicode.IsControl(c) })
}

// localPathOr returns p when isLocalURL accepts it, otherwise fallback.
func localPathOr(p, fallback string) string {
	if isLocalURL(p) {
		return p
	}
	return fallback
}

// signInPath reports whether sign-in may finish at p. It must pass isLocalURL
// and hold no space, which net/http trims off the end of a Location header (tab,
// CR and LF, the other bytes it trims, are control characters isLocalURL
// refuses), and not a stored-item download: that route redirects a link item to its stored URL,
// so a sign-in link naming one would end off-site. Segments are unescaped one at a
// time, as the router matches them, and required anywhere in the value, because
// dot segments and doubled slashes can only remove segments before it gets there.
func signInPath(p string) bool {
	if !isLocalURL(p) || strings.Contains(p, " ") {
		return false
	}
	seen := map[string]bool{}
	// Split at '?' and '#' too: http.Redirect splits at '?' only and cleans what
	// follows a '#' as path, so "/x#/../…" reaches the server as path.
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '?' || r == '#' }) {
		s, err := url.PathUnescape(seg)
		if err != nil {
			return false
		}
		seen[s] = true
	}
	return !seen["stores"] || !seen["items"] || !seen["download"]
}

func withLogging(logger *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		h.ServeHTTP(sw, r)
		logger.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur_ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

// The logging wrapper must stay transparent to streaming (ADR-0141): an SSE
// handler type-asserts http.Flusher and reaches the connection via Unwrap. These
// guards fail the build if either is ever dropped.
var (
	_ http.Flusher                              = (*statusWriter)(nil)
	_ interface{ Unwrap() http.ResponseWriter } = (*statusWriter)(nil)
)

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Flush forwards to the wrapped writer so the SSE relay (ADR-0141) can flush each
// event through this logging middleware — without it the wrapper hides the
// underlying http.Flusher and the relay 500s on its flusher assertion.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the wrapped ResponseWriter so http.NewResponseController can walk
// through to the underlying connection. Used by the SSE relay (ADR-0141) to clear
// the WriteTimeout via SetWriteDeadline, and by the concierge ask — without it the
// controller stops at statusWriter, SetWriteDeadline returns ErrNotSupported, and
// slow replies blanked under the 10s WriteTimeout.
func (s *statusWriter) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func getenv(k, def string) string {
	return env.Get(k, def)
}

// parseIssuerURLs reads OIDC_ISSUER_URLS (comma-separated, ADR-0104) and
// falls back to the provided single-issuer default for backward compatibility.
func parseIssuerURLs(fallback string) []string {
	if v := os.Getenv("OIDC_ISSUER_URLS"); v != "" {
		parts := strings.Split(v, ",")
		for i, p := range parts {
			parts[i] = strings.TrimSpace(p)
		}
		return parts
	}
	return []string{fallback}
}

// routes builds the full ServeMux. Kept out of main so tests can prove every
// pattern registers without conflict (Go 1.22+ ServeMux panics on ambiguous
// patterns at registration time — a boot-only failure unless exercised here).
func (srv *server) routes(docsDir string) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", srv.handleHealth)
	// Token-gated deployed-version probe (no auth). Disabled unless
	// VERSION_PROBE_TOKEN is set; see handlers_version.go.
	mux.HandleFunc("GET /version", srv.handleVersion)
	mux.HandleFunc("GET /static/", srv.handleStatic)
	mux.Handle("GET /help/", http.StripPrefix("/help", helpDocsHandler(docsDir)))
	mux.HandleFunc("GET /login", srv.handleLogin)
	mux.HandleFunc("GET /oauth/callback", srv.handleOAuthCallback)
	mux.HandleFunc("GET /logout", srv.handleLogout)
	mux.HandleFunc("GET /about", srv.requireAuth(srv.handleAbout))
	// NoRefresh: this is a background 30s HTMX poll, not user activity — under
	// plain requireAuth an idle /about tab would slide-refresh the session
	// forever, defeating the idle-expiry model (#619 / session/ping below).
	mux.HandleFunc("GET /about/status", srv.requireAuthNoRefresh(srv.handleAboutStatus))
	// Idle-tab liveness poll (see handleSessionPing) — base.html hits this every
	// 60s on every authenticated page so a session that expires while the tab
	// just sits idle still gets noticed and redirected to /login.
	mux.HandleFunc("GET /session/ping", srv.requireAuthNoRefresh(srv.handleSessionPing))
	// ADR-0073 — the collaboration UI is the front door. The root renders the
	// unified Home stream ("contexts over one stream"); the bare "GET /" pattern
	// is the catch-all for unmatched paths. Both go straight to Home now — the old
	// dashboard was removed in pass C.
	mux.HandleFunc("GET /{$}", srv.requireAuth(srv.handleHome))
	mux.HandleFunc("GET /", srv.requireAuth(srv.handleHome))
	// /home still works — it redirects to the new front door at /.
	mux.HandleFunc("GET /home", srv.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusFound)
	}))
	mux.HandleFunc("GET /me", srv.requireAuth(srv.handleMe))
	// The Associate's face (ADR-0077 §5) — a member-session user's read-only
	// landing: the projects they're on, the agents shared with them, and who
	// brought them on board. Where a freshly-activated member lands.
	mux.HandleFunc("GET /associate", srv.requireAuth(srv.handleAssociateHome))
	// A person you open. Renamed from /c/{handle} (pass A).
	mux.HandleFunc("GET /people/{handle}", srv.requireAuth(srv.handleContextPage))
	// Schedule spine (ADR-0162 S2): booking flow off a person's context, the
	// booking detail page + lifecycle actions, and the availability editor
	// (Profile → Availability tab, wired below with the rest of /profile).
	mux.HandleFunc("GET /people/{handle}/book", srv.requireAuth(srv.handleBookingNew))
	mux.HandleFunc("POST /bookings", srv.requireAuth(srv.handleBookingCreate))
	mux.HandleFunc("GET /bookings/{id}", srv.requireAuth(srv.handleBookingDetail))
	mux.HandleFunc("POST /bookings/{id}/confirm", srv.requireAuth(srv.handleBookingConfirm))
	mux.HandleFunc("POST /bookings/{id}/decline", srv.requireAuth(srv.handleBookingDecline))
	mux.HandleFunc("POST /bookings/{id}/cancel", srv.requireAuth(srv.handleBookingCancel))
	mux.HandleFunc("POST /bookings/{id}/escalate", srv.requireAuth(srv.handleBookingEscalate))
	mux.HandleFunc("POST /bookings/{id}/messages", srv.requireAuth(srv.handleBookingMessageCreate))
	mux.HandleFunc("GET /bookings/{id}/ics", srv.requireAuth(srv.handleBookingICSDownload))
	mux.HandleFunc("POST /schedule/feed-token", srv.requireAuth(srv.handleScheduleFeedTokenCreate))
	mux.HandleFunc("POST /schedule/feed-token/rotate", srv.requireAuth(srv.handleScheduleFeedTokenRotate))
	mux.HandleFunc("POST /schedule/windows", srv.requireAuth(srv.handleScheduleWindowCreate))
	mux.HandleFunc("POST /schedule/windows/{id}/delete", srv.requireAuth(srv.handleScheduleWindowDelete))
	mux.HandleFunc("POST /schedule/exceptions", srv.requireAuth(srv.handleScheduleExceptionCreate))
	mux.HandleFunc("POST /schedule/exceptions/{id}/delete", srv.requireAuth(srv.handleScheduleExceptionDelete))
	mux.HandleFunc("POST /schedule/settings", srv.requireAuth(srv.handleScheduleSettingsUpdate))
	mux.HandleFunc("POST /schedule/agent-policies", srv.requireAuth(srv.handleAgentPolicyUpsert))
	mux.HandleFunc("POST /schedule/agent-policies/{booker_partner_id}/delete", srv.requireAuth(srv.handleAgentPolicyDelete))
	mux.HandleFunc("POST /schedule/agent-grant", srv.requireAuth(srv.handleScheduleAgentGrantSet))
	mux.HandleFunc("POST /schedule/agent-grant/unset", srv.requireAuth(srv.handleScheduleAgentGrantUnset))
	// An agent you open (ADR-0098) — owner-qualified because agent names are
	// only unique per owner; the reserved segment "collective" addresses
	// collective-owned agents (ADR-0094).
	mux.HandleFunc("GET /agents/{owner}/{name}", srv.requireAuth(srv.handleAgentContextPage))
	// The context directory (ADR-0096): one filterable list of every openable
	// context (members + live agents), built from the live registry. Promotes the
	// dashboard's "Open a context →" footer to its own surface.
	mux.HandleFunc("GET /directory", srv.requireAuth(srv.handleDirectory))
	// Readable collaboration URLs: "/collab/{kind}/{id}" with full kind words
	// (task/review/consultancy/project/discussion/question) — no abbreviation in
	// the address bar. The kind ↔ internal source prefix mapping is centralised in
	// collab.go (kindToPrefix / prefixToKind).
	mux.HandleFunc("GET /collab/{kind}/{id}", srv.requireAuth(srv.handleCollabDetail))
	// ADR-0078: the stitched conversation page. A literal "/collab/conversation/"
	// is more specific than "/collab/{kind}/", so the mux routes here without a
	// pattern conflict (TestRoutesRegisterWithoutConflict covers it).
	mux.HandleFunc("GET /collab/conversation/{id}", srv.requireAuth(srv.handleConversation))
	mux.HandleFunc("POST /onboarding/dismiss", srv.requireAuth(srv.handleOnboardingDismiss))
	mux.HandleFunc("POST /onboarding/restore", srv.requireAuth(srv.handleOnboardingRestore))
	mux.HandleFunc("POST /me/list-page-size", srv.requireAuth(srv.handleSetListPageSize))
	mux.HandleFunc("POST /announcements/seen", srv.requireAuth(srv.handleAnnouncementsSeen))
	// "Start something" — context-aware create (ADR-0073 Pass B): the chooser +
	// per-kind create form, then the create dispatcher.
	mux.HandleFunc("GET /start", srv.requireAuth(srv.handleStartForm))
	mux.HandleFunc("POST /start/{kind}", srv.requireAuth(srv.handleStartCreate))
	// Reply + advance/resolve on an opened collaboration (kind-aware by id prefix).
	mux.HandleFunc("POST /collab/{kind}/{id}/reply", srv.requireAuth(srv.handleCollabReply))
	mux.HandleFunc("POST /collab/{kind}/{id}/action", srv.requireAuth(srv.handleCollabAction))
	mux.HandleFunc("POST /collab/{kind}/{id}/task", srv.requireAuth(srv.handleCollabAddTask))
	// ADR-0079 — bind a store / reference an item into this collaboration (owner only).
	mux.HandleFunc("POST /collab/{kind}/{id}/store/bind", srv.requireAuth(srv.handleCollabStoreBind))
	// Agent→human handoff (ADR-0074 slice 2): the asker continues an ask with the
	// human owner — opens a source-linked review and redirects into it.
	mux.HandleFunc("POST /collab/ask/{id}/handoff", srv.requireAuth(srv.handleAskHandoff))
	// Question answer (D1): the target Partner answers a question from its collab
	// detail → gateway /v1/questions/{id}/answers, then back to the question (now showing the
	// answer). Distinct from /collab/{kind}/{id}/reply (the agent doesn't answer a
	// question; the target Partner does).
	mux.HandleFunc("POST /collab/question/{id}/answer", srv.requireAuth(srv.handleQuestionAnswer))
	mux.HandleFunc("GET /workspaces/{slug}", srv.requireAuth(srv.handleWorkspaceOverview))
	mux.HandleFunc("GET /workspaces/{slug}/agents", srv.requireAuth(srv.handleAgentsList))
	mux.HandleFunc("GET /workspaces/{slug}/agents/{id}", srv.requireAuth(srv.handleAgentDetail))
	mux.HandleFunc("PUT /workspaces/{slug}/agents/{id}/acls", srv.requireAuth(srv.handleAgentACLPut))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/runtime", srv.requireAuth(srv.handleAgentRuntimePut))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/system_prompt", srv.requireAuth(srv.handleAgentSystemPromptPatch))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/description", srv.requireAuth(srv.handleAgentDescriptionPatch))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/acls/preview", srv.requireAuth(srv.handleAgentACLPreview))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/access/test", srv.requireAuth(srv.handleAccessTest))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/start_review", srv.requireAuth(srv.handleStartReview))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/consultancy_intent", srv.requireAuth(srv.handleConsultancyIntent))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/ask", srv.requireAuth(srv.handleAskQuestion))
	mux.HandleFunc("POST /workspaces/{slug}/agents/create", srv.requireAuth(srv.handleCreateAgentForm))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/nominate", srv.requireAuth(srv.handleAgentNominate))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/withdraw", srv.requireAuth(srv.handleWithdrawAgent))
	// ADR-0095 — the reversible soft-hide on a partner's own copy (hide ≠ delete).
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/hide", srv.requireAuth(srv.handleHideAgent))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/unhide", srv.requireAuth(srv.handleUnhideAgent))
	// Phase 4 Track D — plugin + skill + token web UI (ADR-0062, Slice 6).
	mux.HandleFunc("GET /workspaces/{slug}/plugins", srv.requireAuth(srv.handlePluginList))
	mux.HandleFunc("POST /workspaces/{slug}/plugins", srv.requireAuth(srv.handlePluginCreate))
	mux.HandleFunc("GET /workspaces/{slug}/plugins/{plugin_id}", srv.requireAuth(srv.handlePluginDetail))
	mux.HandleFunc("POST /workspaces/{slug}/plugins/{plugin_id}", srv.requireAuth(srv.handlePluginUpdate))
	mux.HandleFunc("POST /workspaces/{slug}/plugins/{plugin_id}/primary-agent", srv.requireAuth(srv.handleSetPrimaryAgentWeb))
	mux.HandleFunc("GET /workspaces/{slug}/plugins/{plugin_id}/skills/new", srv.requireAuth(srv.handleSkillEditorNew))
	mux.HandleFunc("POST /workspaces/{slug}/plugins/{plugin_id}/skills", srv.requireAuth(srv.handleSkillCreate))
	mux.HandleFunc("GET /workspaces/{slug}/plugins/{plugin_id}/skills/{skill_id}/edit", srv.requireAuth(srv.handleSkillEditorEdit))
	mux.HandleFunc("POST /workspaces/{slug}/plugins/{plugin_id}/skills/{skill_id}", srv.requireAuth(srv.handleSkillUpdate))
	mux.HandleFunc("POST /workspaces/{slug}/plugins/{plugin_id}/skills/{skill_id}/delete", srv.requireAuth(srv.handleSkillDelete))
	mux.HandleFunc("GET /workspaces/{slug}/tokens", srv.requireAuth(srv.handleTokenList))
	mux.HandleFunc("POST /workspaces/{slug}/tokens", srv.requireAuth(srv.handleTokenCreate))
	mux.HandleFunc("POST /workspaces/{slug}/tokens/{id}/revoke", srv.requireAuth(srv.handleTokenRevoke))
	// Store spine (ADR-0079 slice 2) — the library surfaces. {id}/{item} are store
	// and item UUIDs in the PATH only (never shown to the user); pages pick by name.
	mux.HandleFunc("GET /workspaces/{slug}/stores", srv.requireAuth(srv.handleStoreList))
	mux.HandleFunc("POST /workspaces/{slug}/stores", srv.requireAuth(srv.handleStoreCreate))
	mux.HandleFunc("GET /workspaces/{slug}/stores/{id}", srv.requireAuth(srv.handleStoreDetail))
	mux.HandleFunc("POST /workspaces/{slug}/stores/{id}/rename", srv.requireAuth(srv.handleStoreRename))
	mux.HandleFunc("POST /workspaces/{slug}/stores/{id}/delete", srv.requireAuth(srv.handleStoreDelete))
	mux.HandleFunc("POST /workspaces/{slug}/stores/{id}/items", srv.requireAuth(srv.handleStoreItemCreate))
	mux.HandleFunc("POST /workspaces/{slug}/stores/{id}/items/{item}/delete", srv.requireAuth(srv.handleStoreItemDelete))
	mux.HandleFunc("GET /workspaces/{slug}/stores/{id}/items/{item}/download", srv.requireAuth(srv.handleStoreItemDownload))
	mux.HandleFunc("GET /workspaces/{slug}/skills", srv.requireAuth(srv.handleWorkspaceSkillsList))
	mux.HandleFunc("GET /workspaces/{slug}/skills/new", srv.requireAuth(srv.handleWorkspaceSkillNew))
	mux.HandleFunc("POST /workspaces/{slug}/skills", srv.requireAuth(srv.handleWorkspaceSkillCreate))
	mux.HandleFunc("GET /workspaces/{slug}/skills/import", srv.requireAuth(srv.handleWorkspaceSkillImportNew))
	mux.HandleFunc("POST /workspaces/{slug}/skills/import", srv.requireAuth(srv.handleWorkspaceSkillImport))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/reimport", srv.requireAuth(srv.handleWorkspaceSkillReimport))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/check-update", srv.requireAuth(srv.handleWorkspaceSkillCheckUpdate))
	// Live, save-free validation (S1) — htmx posts a draft here as the user types.
	mux.HandleFunc("POST /workspaces/{slug}/skills/validate", srv.requireAuth(srv.handleSkillValidate))
	// Persist the "auto-check as I type" toggle (ADR-0080 prefs, self-scoped).
	mux.HandleFunc("POST /skills/autocheck", srv.requireAuth(srv.handleSkillsAutocheckPref))
	// Persist the Partner default runtime mode for new skills (ADR-0138).
	mux.HandleFunc("POST /skills/default-mode", srv.requireAuth(srv.handleSkillsDefaultModePref))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/edit", srv.requireAuth(srv.handleWorkspaceSkillEdit))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}", srv.requireAuth(srv.handleWorkspaceSkillUpdate))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/frontmatter", srv.requireAuth(srv.handleWorkspaceSkillUpdateFrontmatter))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/body", srv.requireAuth(srv.handleWorkspaceSkillUpdateBody))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/delete", srv.requireAuth(srv.handleWorkspaceSkillDelete))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/live", srv.requireAuth(srv.handleSkillMakeLive))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/bronze", srv.requireAuth(srv.handleSkillBronzeRun))
	// Silver eval surfaces (ADR-0140) — author, run, poll, history.
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/evals", srv.requireAuth(srv.handleSkillEvalsSave))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/evals/suggest", srv.requireAuth(srv.handleSkillEvalsSuggest))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/silver", srv.requireAuth(srv.handleSilverRunWeb))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/eval-runs/{run_id}", srv.requireAuth(srv.handleSilverPoll))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/eval-history", srv.requireAuth(srv.handleEvalHistory))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/eval-estimate", srv.requireAuth(srv.handleEvalEstimate))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/eval-runs/{run_id}/cost", srv.requireAuth(srv.handleEvalRunCost))
	// Security shield surfaces (ADR-0145, S6) — separate axis, own surface.
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/grade-chip", srv.requireAuth(srv.handleSkillGradeChipPoll))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/security", srv.requireAuth(srv.handleSecurityScanRunWeb))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/security-runs/{scan_id}", srv.requireAuth(srv.handleSecurityPoll))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/security-history", srv.requireAuth(srv.handleSecurityHistory))
	// Gold surfaces (ADR-0149, S7) — continuous regression, own accordion panel.
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/gold/enroll", srv.requireAuth(srv.handleGoldEnrollWeb))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/gold/patch", srv.requireAuth(srv.handleGoldPatchWeb))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/gold/unenroll", srv.requireAuth(srv.handleGoldUnenrollWeb))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/gold/targets", srv.requireAuth(srv.handleGoldAddTargetWeb))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/gold/targets/{target_id}/remove", srv.requireAuth(srv.handleGoldRemoveTargetWeb))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/gold/targets/{target_id}/run", srv.requireAuth(srv.handleGoldRunTargetWeb))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/description/improve", srv.requireAuth(srv.handleImproveDescriptionWeb))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/agents", srv.requireAuth(srv.handleSkillAgentsFragment))
	// Internal collective marketplace (ADR-0133 §4, S8, #349) — browse, request
	// install (copy, owner-approved), review incoming requests.
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/list-toggle", srv.requireAuth(srv.handleSkillListToggle))
	mux.HandleFunc("GET /workspaces/{slug}/marketplace", srv.requireAuth(srv.handleMarketplaceBrowse))
	mux.HandleFunc("POST /workspaces/{slug}/marketplace/skills/{id}/install-requests", srv.requireAuth(srv.handleMarketplaceInstallRequest))
	mux.HandleFunc("GET /workspaces/{slug}/marketplace/requests", srv.requireAuth(srv.handleMarketplaceRequests))
	mux.HandleFunc("POST /workspaces/{slug}/marketplace/requests/{id}/approve", srv.requireAuth(srv.handleMarketplaceRequestApprove))
	mux.HandleFunc("POST /workspaces/{slug}/marketplace/requests/{id}/decline", srv.requireAuth(srv.handleMarketplaceRequestDecline))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/agent-toggle", srv.requireAuth(srv.handleSkillAgentToggle))
	mux.HandleFunc("GET /workspaces/{slug}/skills/{id}/stores", srv.requireAuth(srv.handleSkillStoresFragment))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/stores/bind", srv.requireAuth(srv.handleSkillStoresBind))
	mux.HandleFunc("POST /workspaces/{slug}/skills/{id}/stores/unbind", srv.requireAuth(srv.handleSkillStoresUnbind))
	mux.HandleFunc("GET /workspaces/{slug}/agents/{id}/skills", srv.requireAuth(srv.handleAgentSkillsList))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/skill-toggle", srv.requireAuth(srv.handleAgentSkillToggle))
	mux.HandleFunc("GET /workspaces/{slug}/agents/{id}/bundle", srv.requireAuth(srv.handleAgentBundleFragment))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/bundle/add", srv.requireAuth(srv.handleAgentBundleAdd))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/bundle/remove/{other_id}", srv.requireAuth(srv.handleAgentBundleRemove))
	mux.HandleFunc("GET /workspaces/{slug}/agents/{id}/grounding", srv.requireAuth(srv.handleAgentGroundingFragment))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/grounding/bind", srv.requireAuth(srv.handleAgentGroundingBind))
	mux.HandleFunc("POST /workspaces/{slug}/agents/{id}/grounding/unbind", srv.requireAuth(srv.handleAgentGroundingUnbind))

	// Wave 2 C4 — agent builder wizard
	mux.HandleFunc("GET /workspaces/{slug}/agents/new", srv.requireAuth(srv.handleBuilderStart))
	mux.HandleFunc("GET /workspaces/{slug}/agents/new/{draft_id}/step/{step}", srv.requireAuth(srv.handleBuilderStep))
	mux.HandleFunc("POST /workspaces/{slug}/agents/new/{draft_id}/step/{step}", srv.requireAuth(srv.handleBuilderStepSave))
	mux.HandleFunc("POST /workspaces/{slug}/agents/new/{draft_id}/save", srv.requireAuth(srv.handleBuilderSave))
	mux.HandleFunc("POST /workspaces/{slug}/agents/new/{draft_id}/discard", srv.requireAuth(srv.handleBuilderDiscard))
	mux.HandleFunc("GET /workspaces/{slug}/members", srv.requireAuth(srv.handleMembers))
	mux.HandleFunc("POST /workspaces/{slug}/members", srv.requireAuth(srv.handleMembersAdd))
	mux.HandleFunc("POST /workspaces/{slug}/members/{username}/remove", srv.requireAuth(srv.handleMembersRemove))
	mux.HandleFunc("GET /workspaces/{slug}/settings", srv.requireAuth(srv.handleSettings))
	mux.HandleFunc("POST /workspaces/{slug}/settings", srv.requireAuth(srv.handleSettingsUpdate))
	mux.HandleFunc("POST /workspaces/{slug}/delivery-routes", srv.requireAuth(srv.handleAddRoute))
	mux.HandleFunc("POST /workspaces/{slug}/delivery-routes/{route_id}/delete", srv.requireAuth(srv.handleDeleteRoute))
	mux.HandleFunc("POST /workspaces/{slug}/delivery-routes/{route_id}/test", srv.requireAuth(srv.handleTestRoute))
	mux.HandleFunc("POST /workspaces/{slug}/identity-links", srv.requireAuth(srv.handleAddIdentity))
	mux.HandleFunc("POST /workspaces/{slug}/identity-links/{identity_id}/delete", srv.requireAuth(srv.handleDeleteIdentity))
	mux.HandleFunc("POST /workspaces/{slug}/identity-links/{identity_id}/proof", srv.requireAuth(srv.handleProveIdentity))
	mux.HandleFunc("POST /workspaces/{slug}/identity-links/{identity_id}/proof/confirm", srv.requireAuth(srv.handleConfirmIdentity))
	mux.HandleFunc("POST /workspaces/{slug}/transfer", srv.requireAuth(srv.handleSettingsTransfer))
	mux.HandleFunc("POST /workspaces/{slug}/delete", srv.requireAuth(srv.handleSettingsDelete))
	// /workspace alias — one workspace per partner, slug derived from session.
	// Injects slug so the same handlers serve both /workspaces/{slug}/... and /workspace/...
	withSlug := func(h http.HandlerFunc) http.HandlerFunc {
		return srv.requireAuth(func(w http.ResponseWriter, r *http.Request) {
			sess := sessionFrom(r.Context())
			r.SetPathValue("slug", sess.Username)
			h(w, r)
		})
	}
	// The standalone workspace Overview page was just a second agent list (plus
	// a members table that lives at /workspace/members). Retired in favour of
	// the Dashboard — redirect the bare route there. Per-section pages
	// (/workspace/agents, /skills, …) and the canonical /workspaces/{slug}
	// remain.
	mux.HandleFunc("GET /workspace", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusFound)
	})
	mux.HandleFunc("GET /workspace/agents", withSlug(srv.handleAgentsList))
	mux.HandleFunc("GET /workspace/agents/{id}", withSlug(srv.handleAgentDetail))
	mux.HandleFunc("PUT /workspace/agents/{id}/acls", withSlug(srv.handleAgentACLPut))
	mux.HandleFunc("POST /workspace/agents/{id}/runtime", withSlug(srv.handleAgentRuntimePut))
	mux.HandleFunc("POST /workspace/agents/{id}/system_prompt", withSlug(srv.handleAgentSystemPromptPatch))
	mux.HandleFunc("POST /workspace/agents/{id}/description", withSlug(srv.handleAgentDescriptionPatch))
	mux.HandleFunc("POST /workspace/agents/{id}/model", withSlug(srv.handleAgentModelPatch))
	mux.HandleFunc("POST /workspace/agents/{id}/acls/preview", withSlug(srv.handleAgentACLPreview))
	mux.HandleFunc("POST /workspace/agents/{id}/access/test", withSlug(srv.handleAccessTest))
	mux.HandleFunc("POST /workspace/agents/{id}/start_review", withSlug(srv.handleStartReview))
	mux.HandleFunc("POST /workspace/agents/{id}/consultancy_intent", withSlug(srv.handleConsultancyIntent))
	mux.HandleFunc("POST /workspace/agents/{id}/ask", withSlug(srv.handleAskQuestion))
	mux.HandleFunc("POST /workspace/agents/create", withSlug(srv.handleCreateAgentForm))
	mux.HandleFunc("POST /workspace/agents/{id}/nominate", withSlug(srv.handleAgentNominate))
	mux.HandleFunc("POST /workspace/agents/{id}/withdraw", withSlug(srv.handleWithdrawAgent))
	mux.HandleFunc("POST /workspace/agents/{id}/hide", withSlug(srv.handleHideAgent))
	mux.HandleFunc("POST /workspace/agents/{id}/unhide", withSlug(srv.handleUnhideAgent))
	mux.HandleFunc("POST /workspace/agents/{id}/schedule-grant", withSlug(srv.handleAgentScheduleGrantSet))
	mux.HandleFunc("POST /workspace/agents/{id}/schedule-grant/unset", withSlug(srv.handleAgentScheduleGrantUnset))
	mux.HandleFunc("GET /workspace/agents/new", withSlug(srv.handleBuilderStart))
	mux.HandleFunc("GET /workspace/agents/new/{draft_id}/step/{step}", withSlug(srv.handleBuilderStep))
	mux.HandleFunc("POST /workspace/agents/new/{draft_id}/step/{step}", withSlug(srv.handleBuilderStepSave))
	mux.HandleFunc("POST /workspace/agents/new/{draft_id}/save", withSlug(srv.handleBuilderSave))
	mux.HandleFunc("POST /workspace/agents/new/{draft_id}/discard", withSlug(srv.handleBuilderDiscard))
	mux.HandleFunc("GET /workspace/members", withSlug(srv.handleMembers))
	mux.HandleFunc("POST /workspace/members", withSlug(srv.handleMembersAdd))
	mux.HandleFunc("POST /workspace/members/{username}/remove", withSlug(srv.handleMembersRemove))
	mux.HandleFunc("GET /workspace/settings", withSlug(srv.handleSettings))
	mux.HandleFunc("POST /workspace/settings", withSlug(srv.handleSettingsUpdate))
	mux.HandleFunc("POST /workspace/transfer", withSlug(srv.handleSettingsTransfer))
	mux.HandleFunc("POST /workspace/delete", withSlug(srv.handleSettingsDelete))
	mux.HandleFunc("POST /workspace/delivery-routes", withSlug(srv.handleAddRoute))
	mux.HandleFunc("POST /workspace/delivery-routes/{route_id}/delete", withSlug(srv.handleDeleteRoute))
	mux.HandleFunc("POST /workspace/delivery-routes/{route_id}/test", withSlug(srv.handleTestRoute))
	mux.HandleFunc("POST /workspace/identity-links", withSlug(srv.handleAddIdentity))
	mux.HandleFunc("POST /workspace/identity-links/{identity_id}/delete", withSlug(srv.handleDeleteIdentity))
	mux.HandleFunc("POST /workspace/identity-links/{identity_id}/proof", withSlug(srv.handleProveIdentity))
	mux.HandleFunc("POST /workspace/identity-links/{identity_id}/proof/confirm", withSlug(srv.handleConfirmIdentity))
	mux.HandleFunc("POST /workspace/llm-default", withSlug(srv.handlePartnerLLMDefaultSave))
	mux.HandleFunc("POST /workspace/llm-keys", withSlug(srv.handlePartnerLLMKeyCreate))
	mux.HandleFunc("GET /workspace/plugins", withSlug(srv.handlePluginList))
	mux.HandleFunc("POST /workspace/plugins", withSlug(srv.handlePluginCreate))
	mux.HandleFunc("GET /workspace/plugins/{plugin_id}", withSlug(srv.handlePluginDetail))
	mux.HandleFunc("POST /workspace/plugins/{plugin_id}", withSlug(srv.handlePluginUpdate))
	mux.HandleFunc("POST /workspace/plugins/{plugin_id}/primary-agent", withSlug(srv.handleSetPrimaryAgentWeb))
	mux.HandleFunc("GET /workspace/plugins/{plugin_id}/skills/new", withSlug(srv.handleSkillEditorNew))
	mux.HandleFunc("POST /workspace/plugins/{plugin_id}/skills", withSlug(srv.handleSkillCreate))
	mux.HandleFunc("GET /workspace/plugins/{plugin_id}/skills/{skill_id}/edit", withSlug(srv.handleSkillEditorEdit))
	mux.HandleFunc("POST /workspace/plugins/{plugin_id}/skills/{skill_id}", withSlug(srv.handleSkillUpdate))
	mux.HandleFunc("POST /workspace/plugins/{plugin_id}/skills/{skill_id}/delete", withSlug(srv.handleSkillDelete))
	mux.HandleFunc("GET /workspace/tokens", withSlug(srv.handleTokenList))
	mux.HandleFunc("POST /workspace/tokens", withSlug(srv.handleTokenCreate))
	mux.HandleFunc("POST /workspace/tokens/{id}/revoke", withSlug(srv.handleTokenRevoke))
	// Spines (ADR-0180 S3) replaces the standalone Stores page in "Your
	// expertise" nav — the old bare list route redirects to the Spines page's
	// Store tab; deep links to a specific store are untouched (below).
	mux.HandleFunc("GET /workspace/spines", withSlug(srv.handleSpinesWorkspace))
	mux.HandleFunc("POST /workspace/spines/credentials", withSlug(srv.handleCredentialCreatePartner))
	mux.HandleFunc("POST /workspace/spines/credentials/{id}/edit", srv.requireAuth(srv.handleCredentialEditPartner))
	mux.HandleFunc("POST /workspace/spines/credentials/{id}/delete", srv.requireAuth(srv.handleCredentialDeletePartner))
	mux.HandleFunc("POST /workspace/spines/credentials/{id}/validate", srv.requireAuth(srv.handleCredentialValidate))
	mux.HandleFunc("GET /workspace/stores", srv.handleSpinesStoresRedirect)
	mux.HandleFunc("POST /workspace/stores", withSlug(srv.handleStoreCreate))
	mux.HandleFunc("GET /workspace/stores/{id}", withSlug(srv.handleStoreDetail))
	mux.HandleFunc("POST /workspace/stores/{id}/rename", withSlug(srv.handleStoreRename))
	mux.HandleFunc("POST /workspace/stores/{id}/delete", withSlug(srv.handleStoreDelete))
	mux.HandleFunc("POST /workspace/stores/{id}/items", withSlug(srv.handleStoreItemCreate))
	mux.HandleFunc("POST /workspace/stores/{id}/items/{item}/delete", withSlug(srv.handleStoreItemDelete))
	mux.HandleFunc("GET /workspace/stores/{id}/items/{item}/download", withSlug(srv.handleStoreItemDownload))
	mux.HandleFunc("GET /workspace/skills", withSlug(srv.handleWorkspaceSkillsList))
	mux.HandleFunc("GET /workspace/skills/new", withSlug(srv.handleWorkspaceSkillNew))
	mux.HandleFunc("POST /workspace/skills", withSlug(srv.handleWorkspaceSkillCreate))
	mux.HandleFunc("POST /workspace/skills/validate", withSlug(srv.handleSkillValidate))
	mux.HandleFunc("GET /workspace/skills/{id}/edit", withSlug(srv.handleWorkspaceSkillEdit))
	mux.HandleFunc("POST /workspace/skills/{id}", withSlug(srv.handleWorkspaceSkillUpdate))
	mux.HandleFunc("POST /workspace/skills/{id}/frontmatter", withSlug(srv.handleWorkspaceSkillUpdateFrontmatter))
	mux.HandleFunc("POST /workspace/skills/{id}/body", withSlug(srv.handleWorkspaceSkillUpdateBody))
	mux.HandleFunc("POST /workspace/skills/{id}/delete", withSlug(srv.handleWorkspaceSkillDelete))
	mux.HandleFunc("POST /workspace/skills/{id}/bronze", withSlug(srv.handleSkillBronzeRun))
	mux.HandleFunc("POST /workspace/skills/{id}/evals", withSlug(srv.handleSkillEvalsSave))
	mux.HandleFunc("POST /workspace/skills/{id}/evals/suggest", withSlug(srv.handleSkillEvalsSuggest))
	mux.HandleFunc("POST /workspace/skills/{id}/silver", withSlug(srv.handleSilverRunWeb))
	mux.HandleFunc("GET /workspace/skills/{id}/eval-runs/{run_id}", withSlug(srv.handleSilverPoll))
	mux.HandleFunc("GET /workspace/skills/{id}/eval-history", withSlug(srv.handleEvalHistory))
	mux.HandleFunc("GET /workspace/skills/{id}/eval-estimate", withSlug(srv.handleEvalEstimate))
	mux.HandleFunc("GET /workspace/skills/{id}/eval-runs/{run_id}/cost", withSlug(srv.handleEvalRunCost))
	mux.HandleFunc("POST /workspace/skills/{id}/security", withSlug(srv.handleSecurityScanRunWeb))
	mux.HandleFunc("GET /workspace/skills/{id}/security-runs/{scan_id}", withSlug(srv.handleSecurityPoll))
	mux.HandleFunc("GET /workspace/skills/{id}/security-history", withSlug(srv.handleSecurityHistory))
	mux.HandleFunc("POST /workspace/skills/{id}/gold/enroll", withSlug(srv.handleGoldEnrollWeb))
	mux.HandleFunc("POST /workspace/skills/{id}/gold/patch", withSlug(srv.handleGoldPatchWeb))
	mux.HandleFunc("POST /workspace/skills/{id}/gold/unenroll", withSlug(srv.handleGoldUnenrollWeb))
	mux.HandleFunc("POST /workspace/skills/{id}/gold/targets", withSlug(srv.handleGoldAddTargetWeb))
	mux.HandleFunc("POST /workspace/skills/{id}/gold/targets/{target_id}/remove", withSlug(srv.handleGoldRemoveTargetWeb))
	mux.HandleFunc("POST /workspace/skills/{id}/gold/targets/{target_id}/run", withSlug(srv.handleGoldRunTargetWeb))
	mux.HandleFunc("POST /workspace/skills/{id}/description/improve", withSlug(srv.handleImproveDescriptionWeb))
	mux.HandleFunc("GET /workspace/skills/{id}/agents", withSlug(srv.handleSkillAgentsFragment))
	mux.HandleFunc("POST /workspace/skills/{id}/agent-toggle", withSlug(srv.handleSkillAgentToggle))
	mux.HandleFunc("GET /workspace/skills/{id}/stores", withSlug(srv.handleSkillStoresFragment))
	mux.HandleFunc("POST /workspace/skills/{id}/stores/bind", withSlug(srv.handleSkillStoresBind))
	mux.HandleFunc("POST /workspace/skills/{id}/stores/unbind", withSlug(srv.handleSkillStoresUnbind))
	mux.HandleFunc("GET /workspace/agents/{id}/skills", withSlug(srv.handleAgentSkillsList))
	mux.HandleFunc("POST /workspace/agents/{id}/skill-toggle", withSlug(srv.handleAgentSkillToggle))
	mux.HandleFunc("GET /workspace/agents/{id}/evals", srv.requireAuth(srv.handleAgentEvals))
	mux.HandleFunc("POST /workspace/agents/{id}/evals", srv.requireAuth(srv.handleAgentEvalsSave))
	mux.HandleFunc("GET /workspace/agents/{id}/evals/cases", srv.requireAuth(srv.handleAgentEvalsEditor))
	mux.HandleFunc("GET /workspace/agents/{id}/evals/estimate", srv.requireAuth(srv.handleAgentEvalsEstimate))
	mux.HandleFunc("GET /workspace/agents/{id}/evals/runs", srv.requireAuth(srv.handleAgentEvalsRuns))
	mux.HandleFunc("POST /workspace/agents/{id}/evals/runs", srv.requireAuth(srv.handleAgentEvalsRun))
	mux.HandleFunc("GET /workspace/agents/{id}/evals/runs/{run_id}", srv.requireAuth(srv.handleAgentEvalsRunDetail))
	mux.HandleFunc("GET /workspace/agents/{id}/evals/runs/{run_id}/row", srv.requireAuth(srv.handleAgentEvalsRunRow))
	mux.HandleFunc("GET /workspace/agents/{id}/bundle", withSlug(srv.handleAgentBundleFragment))
	mux.HandleFunc("POST /workspace/agents/{id}/bundle/add", withSlug(srv.handleAgentBundleAdd))
	mux.HandleFunc("POST /workspace/agents/{id}/bundle/remove/{other_id}", withSlug(srv.handleAgentBundleRemove))
	mux.HandleFunc("GET /workspace/agents/{id}/grounding", withSlug(srv.handleAgentGroundingFragment))
	mux.HandleFunc("POST /workspace/agents/{id}/grounding/bind", withSlug(srv.handleAgentGroundingBind))
	mux.HandleFunc("POST /workspace/agents/{id}/grounding/unbind", withSlug(srv.handleAgentGroundingUnbind))
	mux.HandleFunc("GET /forums", srv.requireAuth(srv.partnerPage(srv.handleForumList)))
	mux.HandleFunc("GET /forums/new", srv.requireAuth(srv.partnerPage(srv.handleForumNew)))
	mux.HandleFunc("POST /forums", srv.requireAuth(srv.partnerPage(srv.handleForumCreate)))
	mux.HandleFunc("GET /forums/{id}", srv.requireAuth(srv.partnerPage(srv.handleForumDetail)))
	mux.HandleFunc("POST /forums/{id}/archive", srv.requireAuth(srv.partnerPage(srv.handleForumArchive)))
	mux.HandleFunc("POST /forums/{id}/notifications", srv.requireAuth(srv.partnerPage(srv.handleForumNotificationsPref)))
	mux.HandleFunc("GET /forums/{id}/discussions/new", srv.requireAuth(srv.partnerPage(srv.handleDiscussionNew)))
	mux.HandleFunc("POST /forums/{id}/discussions", srv.requireAuth(srv.partnerPage(srv.handleStartDiscussion)))
	mux.HandleFunc("GET /discussions/{id}", srv.requireAuth(srv.handleDiscussionDetail))
	mux.HandleFunc("GET /discussions/{id}/messages", srv.requireAuth(srv.handleDiscussionMessagesFragment))
	mux.HandleFunc("GET /discussions/{id}/messages/older", srv.requireAuth(srv.handleDiscussionMessagesOlder))
	// requireAuthNoRefresh (see session.go): both stream relays are long-lived
	// SSE connections that browsers reconnect on their own (backgrounding,
	// tab refocus, retry-on-drop) with no real user activity involved. Full
	// requireAuth's proactive refresh would silently renew sess.Expires on
	// every such reconnect, keeping the session alive indefinitely and
	// defeating the realm's idle timeout — the same failure mode the
	// idle-tab liveness ping was built to avoid, just via a different route.
	mux.HandleFunc("GET /discussions/{id}/stream", srv.requireAuthNoRefresh(srv.handleDiscussionStreamRelay))
	mux.HandleFunc("POST /discussions/{id}/messages", srv.requireAuth(srv.handlePostDiscussionMessage))
	mux.HandleFunc("GET /notifications", srv.requireAuth(srv.handleNotifications))
	mux.HandleFunc("GET /notifications/badge", srv.requireAuth(srv.handleNotificationBadge))
	// See the requireAuthNoRefresh comment on /discussions/{id}/stream above —
	// same reasoning, same shared relaySSE helper.
	mux.HandleFunc("GET /notifications/stream", srv.requireAuthNoRefresh(srv.handleNotificationStreamRelay))
	mux.HandleFunc("POST /notifications/seen", srv.requireAuth(srv.handleNotificationsMarkSelected))
	mux.HandleFunc("POST /notifications/mark-all-seen", srv.requireAuth(srv.handleNotificationsMarkAll))
	mux.HandleFunc("POST /notifications/{id}/seen", srv.requireAuth(srv.handleNotificationSeen))
	// /activity folded into the /me self view (Activity tab) — keep the old URL
	// working as a muscle-memory redirect.
	mux.HandleFunc("GET /activity", srv.requireAuth(srv.handleActivityRedirect))
	mux.HandleFunc("GET /welcome", srv.requireAuth(srv.handleWelcome))
	mux.HandleFunc("POST /welcome/ask", srv.requireAuth(srv.handleWelcomeAsk))
	mux.HandleFunc("POST /welcome/track", srv.requireAuth(srv.handleWelcomeTrack))
	mux.HandleFunc("GET /discover", srv.requireAuth(srv.partnerPage(srv.handleDiscover)))
	mux.HandleFunc("POST /concierge/ask", srv.requireAuth(srv.handleConciergeAsk))
	mux.HandleFunc("POST /concierge/clear", srv.requireAuth(srv.handleConciergeClear))
	mux.HandleFunc("POST /concierge/toggle", srv.requireAuth(srv.handleConciergeToggle))
	mux.HandleFunc("POST /concierge/target", srv.requireAuth(srv.handleConciergeTarget))
	// ADR-0168 — discovery consent gate: the requester confirms/declines a
	// pending front-door hand-off to an agent they don't own.
	mux.HandleFunc("POST /concierge/confirmations/{id}/confirm", srv.requireAuth(srv.handleConciergeConfirm))
	mux.HandleFunc("POST /concierge/confirmations/{id}/decline", srv.requireAuth(srv.handleConciergeDecline))
	// #575 — generic diff-card Confirm/Discard, generalising the above beyond
	// hand-offs to any confirm-gated propose tool (update_my_profile today).
	mux.HandleFunc("POST /concierge/tool-confirm", srv.requireAuth(srv.handleConciergeToolConfirm))
	mux.HandleFunc("POST /concierge/tool-discard", srv.requireAuth(srv.handleConciergeToolDiscard))
	// Capture-from-use (ADR-0158, S5) — turn the current concierge transcript into
	// a new skill or an addendum to an existing one.
	mux.HandleFunc("GET /concierge/capture", srv.requireAuth(srv.handleConciergeCapture))
	mux.HandleFunc("POST /concierge/capture", srv.requireAuth(srv.handleConciergeCapturePost))
	mux.HandleFunc("GET /concierge/capture/skills", srv.requireAuth(srv.handleConciergeCaptureSkills))
	// Costs — the single, role-aware cost surface (consolidates the old /billing
	// usage explorer, the /billing/policy editor, and the admin Billing&activity
	// tab). Visible to every authenticated Partner; admin sections gate inside.
	mux.HandleFunc("GET /costs", srv.requireAuth(srv.handleCosts))
	mux.HandleFunc("GET /costs/data", srv.requireAuth(srv.handleCostsData))
	mux.HandleFunc("GET /costs/download", srv.requireAuth(srv.handleCostsDownload))
	mux.HandleFunc("POST /admin/cost-policy", srv.requireAuth(srv.handleCostsPolicyUpdate))
	mux.HandleFunc("POST /admin/eval-payer", srv.requireAuth(srv.handleEvalPayerUpdate))
	mux.HandleFunc("POST /admin/live-updates", srv.requireAuth(srv.handleAdminLiveUpdatesSave))
	mux.HandleFunc("POST /admin/invite-ttl", srv.requireAuth(srv.handleAdminInviteTTLSave))
	mux.HandleFunc("POST /admin/skills-native-mode", srv.requireAuth(srv.handleAdminSkillsNativeMode))
	mux.HandleFunc("POST /admin/llm-models", srv.requireAuth(srv.handleCollectiveLLMDefaultSave))
	mux.HandleFunc("POST /admin/llm-models/platform-default", srv.requireAuth(srv.handlePlatformLLMDefaultSave))
	mux.HandleFunc("POST /admin/llm-models/{id}/action", srv.requireAuth(srv.handleModelAction))
	mux.HandleFunc("POST /admin/llm-models/create", srv.requireAuth(srv.handleCreateLLMModel))
	mux.HandleFunc("POST /admin/platform-model-admins", srv.requireAuth(srv.handleGrantPlatformModelAdmin))
	mux.HandleFunc("POST /admin/platform-model-admins/{collective_id}/{partner_id}/revoke", srv.requireAuth(srv.handleRevokePlatformModelAdmin))
	// Retired surfaces → /costs (remove-don't-deprecate, keep redirects).
	mux.HandleFunc("GET /billing", srv.requireAuth(srv.handleBillingRedirect))
	mux.HandleFunc("GET /billing/policy", srv.requireAuth(srv.handleBillingRedirect))
	mux.HandleFunc("GET /admin", srv.requireAuth(srv.handleAdmin))
	mux.HandleFunc("POST /admin/members/{partner_id}/grant", srv.requireAuth(srv.handleAdminGrant))
	mux.HandleFunc("POST /admin/members/{partner_id}/revoke", srv.requireAuth(srv.handleAdminRevoke))
	mux.HandleFunc("POST /admin/members/{partner_id}/deactivate", srv.requireAuth(srv.handleAdminDeactivateMember))
	mux.HandleFunc("POST /admin/members/{partner_id}/reactivate", srv.requireAuth(srv.handleAdminReactivateMember))
	mux.HandleFunc("POST /admin/members/{partner_id}/remove", srv.requireAuth(srv.handleAdminPurgeMember))
	mux.HandleFunc("POST /admin/handles/{id}/release", srv.requireAuth(srv.handleAdminReleaseHandle))
	mux.HandleFunc("GET /admin/invite", srv.requireAuth(srv.handleAdminInviteNew))
	mux.HandleFunc("POST /admin/invite", srv.requireAuth(srv.handleAdminInvite))
	mux.HandleFunc("POST /admin/invitations/{id}/revoke", srv.requireAuth(srv.handleAdminInviteRevoke))
	// Collective-agent management (ADR-0094 §4) + template seeding (ADR-0095).
	// The ACL endpoints reuse the workspace-page handlers — they key on {id} only.
	mux.HandleFunc("POST /admin/agents/seed", srv.requireAuth(srv.handleAdminSeedTemplates))
	mux.HandleFunc("GET /admin/agents/{id}", srv.requireAuth(srv.handleAdminAgentDetail))
	mux.HandleFunc("POST /admin/agents/{id}/description", srv.requireAuth(srv.handleAdminAgentDescription))
	mux.HandleFunc("POST /admin/agents/{id}/system_prompt", srv.requireAuth(srv.handleAdminAgentSystemPrompt))
	mux.HandleFunc("POST /admin/agents/{id}/runtime", srv.requireAuth(srv.handleAdminAgentRuntime))
	mux.HandleFunc("POST /admin/agents/{id}/withdraw", srv.requireAuth(srv.handleAdminAgentWithdraw))
	mux.HandleFunc("PUT /admin/agents/{id}/acls", srv.requireAuth(srv.handleAgentACLPut))
	mux.HandleFunc("POST /admin/agents/{id}/acls/preview", srv.requireAuth(srv.handleAgentACLPreview))
	// Spines group (ADR-0180 S3) — a 5th admin-console tab-group, same
	// convention as People/Agents/Governance/Comms: one GET /admin route,
	// mutations proxy through and redirect back with ?tab=credentials so
	// tabs-hash.js's ancestorChain reopens the Spines group.
	mux.HandleFunc("POST /admin/spines/credentials", srv.requireAuth(srv.handleCredentialCreateAdmin))
	mux.HandleFunc("POST /admin/spines/credentials/{id}/edit", srv.requireAuth(srv.handleCredentialEditAdmin))
	mux.HandleFunc("POST /admin/spines/credentials/{id}/delete", srv.requireAuth(srv.handleCredentialDeleteAdmin))
	mux.HandleFunc("POST /admin/spines/credentials/{id}/validate", srv.requireAuth(srv.handleCredentialValidate))
	mux.HandleFunc("POST /admin/spines/credentials/{id}/set-notification-sender", srv.requireAuth(srv.handleCredentialSetNotificationSender))
	mux.HandleFunc("POST /forums/{id}/bindings", srv.requireAuth(srv.partnerPage(srv.handleCreateForumBinding)))
	mux.HandleFunc("POST /discussions/{id}/bindings", srv.requireAuth(srv.partnerPage(srv.handleCreateDiscussionBinding)))
	mux.HandleFunc("POST /bindings/discussion/{id}/delete", srv.requireAuth(srv.handleDeleteDiscussionBinding))
	mux.HandleFunc("POST /tickets/{id}/bindings", srv.requireAuth(srv.handleCreateTaskBinding))
	mux.HandleFunc("POST /bindings/task/{id}/delete", srv.requireAuth(srv.handleDeleteTaskBinding))
	mux.HandleFunc("GET /integrations/{id}/containers", srv.requireAuth(srv.handleListIntegrationContainers))
	mux.HandleFunc("GET /mention-candidates", srv.requireAuth(srv.partnerPage(srv.handleMentionCandidates)))
	// Capability gaps now render as Discover's "Opportunities to fill" section;
	// the old /gaps URL redirects there (remove-don't-deprecate).
	mux.HandleFunc("GET /gaps", srv.requireAuth(srv.handleGapsRedirect))
	// /suggestions folded into the /me self view ("Looking for" tab) — redirect.
	mux.HandleFunc("GET /suggestions", srv.requireAuth(srv.handleSuggestionsRedirect))
	// Collective analytics moved to the Admin console's Analytics tab; the old
	// /analytics URL redirects there.
	mux.HandleFunc("GET /analytics", srv.requireAuth(srv.handleAnalyticsRedirect))
	// /recognition folded into the /me self view (Recognition tab) — redirect.
	mux.HandleFunc("GET /recognition", srv.requireAuth(srv.handleRecognitionRedirect))
	// Network — the rolodex (contractor cards), durable Associates, bring-on-board
	// and nominations (ADR-0077). The /assignments surface and its /engagements
	// proxy are gone: a 2-party project covers that, share controls live on the
	// project detail page.
	mux.HandleFunc("GET /network", srv.requireAuth(srv.partnerPage(srv.handleNetwork)))
	mux.HandleFunc("POST /network/cards", srv.requireAuth(srv.partnerPage(srv.handleCardCreate)))
	mux.HandleFunc("POST /network/cards/{id}", srv.requireAuth(srv.partnerPage(srv.handleCardUpdate)))
	mux.HandleFunc("POST /network/cards/{id}/archive", srv.requireAuth(srv.partnerPage(srv.handleCardArchive)))
	mux.HandleFunc("POST /network/cards/{id}/onboard", srv.requireAuth(srv.partnerPage(srv.handleInvitationCreate)))
	mux.HandleFunc("POST /network/nominate", srv.requireAuth(srv.partnerPage(srv.handleNominate)))
	mux.HandleFunc("POST /network/edges/{edge_id}/annotate", srv.requireAuth(srv.partnerPage(srv.handleNetworkAnnotate)))
	mux.HandleFunc("POST /network/edges/{edge_id}/remove", srv.requireAuth(srv.partnerPage(srv.handleNetworkRemove)))
	mux.HandleFunc("GET /network/edges/{edge_id}/messages", srv.requireAuth(srv.partnerPage(srv.handleNetworkMessages)))
	mux.HandleFunc("POST /network/edges/{edge_id}/messages", srv.requireAuth(srv.partnerPage(srv.handleNetworkMessagePost)))
	mux.HandleFunc("GET /profile", srv.requireAuth(srv.handleProfile))
	mux.HandleFunc("POST /profile", srv.requireAuth(srv.handleProfileUpdate))
	mux.HandleFunc("GET /schedule", srv.requireAuth(srv.handleSchedule))
	mux.HandleFunc("POST /profile/concierge-settings", srv.requireAuth(srv.handleConciergeSettingsUpdate))
	mux.HandleFunc("POST /profile/concierge-settings/improve", srv.requireAuth(srv.handleImproveConciergePromptWeb))
	mux.HandleFunc("POST /invitations/{id}/revoke", srv.requireAuth(srv.handleInvitationRevoke))
	mux.HandleFunc("POST /invitations/{id}/resend", srv.requireAuth(srv.handleInvitationResend))
	mux.HandleFunc("GET /nominations", srv.requireAuth(srv.handleNominations))
	mux.HandleFunc("POST /nominations/{id}/approve", srv.requireAuth(srv.handleNominationApprove))
	mux.HandleFunc("POST /nominations/{id}/decline", srv.requireAuth(srv.handleNominationDecline))
	// Agent ownership-transfer nominations share the /nominations page (ADR-0109).
	mux.HandleFunc("POST /agent-nominations/{id}/approve", srv.requireAuth(srv.handleAgentNominationApprove))
	mux.HandleFunc("POST /agent-nominations/{id}/decline", srv.requireAuth(srv.handleAgentNominationDecline))
	// FR71 — unauthenticated public collective capability profile.
	// FR72/ADR-0069 — an invite lands on /public?invite= and activates here.
	mux.HandleFunc("GET /public", srv.handlePublicCollectivePage)
	mux.HandleFunc("POST /public/activate", srv.handlePublicActivate)
	mux.HandleFunc("GET /join", srv.handleJoin)
	mux.HandleFunc("GET /consent", srv.requireAuth(srv.handleConsent))
	mux.HandleFunc("POST /consent", srv.requireAuth(srv.handleConsentUpdate))
	// Project list/new/create/task-create/task-status are removed (pass C): the
	// list + detail viewing move to Home + /collab/project/*; project create lives
	// in /start; task create-into-project + task status have new-IA homes (/start
	// project picker, /collab/task/* status dial). The detail page is KEPT because
	// it is the only home for project member-add and agent-add (FR48/FR49) — those
	// edits have no new-IA equivalent yet (ADR-0073 open thread).
	mux.HandleFunc("GET /projects/{slug}", srv.requireAuth(srv.handleProjectDetail))
	mux.HandleFunc("POST /projects/{slug}/members", srv.requireAuth(srv.handleProjectMemberAdd))
	mux.HandleFunc("POST /projects/{slug}/agents", srv.requireAuth(srv.handleProjectAgentAdd))
	// Per-member agent shares on the project surface (ADR-0077 §3): share one of
	// MY agents with a member, revoke a share. Shares lapse when the project is
	// archived (the registry cascade); these are the manual controls.
	mux.HandleFunc("POST /projects/{slug}/shares", srv.requireAuth(srv.handleProjectShareCreate))
	mux.HandleFunc("POST /projects/{slug}/shares/revoke", srv.requireAuth(srv.handleProjectShareRevoke))
	mux.HandleFunc("GET /privacy", srv.requireAuth(srv.handlePrivacy)) // redirects to /profile#data (#330)
	mux.HandleFunc("POST /privacy/deletion-requests", srv.requireAuth(srv.handlePrivacyDeletionRequest))
	// Data-portability export (#326) — same surface, second data-rights action.
	mux.HandleFunc("POST /privacy/data-export", srv.requireAuth(srv.handlePrivacyDataExport))
	mux.HandleFunc("GET /privacy/data-export/{token}/download", srv.requireAuth(srv.handlePrivacyDataExportDownload))
	return mux
}
