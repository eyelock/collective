package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type scriptSearch struct {
	Input string `json:"input"`
	Rows  string `json:"rows"`
	Query string `json:"query"`
	want  []string
}

type scriptPage struct {
	Path   string         `json:"path"`
	Ready  string         `json:"ready"` // selector that proves the whole page rendered
	Search []scriptSearch `json:"search,omitempty"`
	Run    string         `json:"run,omitempty"` // script run once the page has loaded; a rejection is an error
	Shot   string         `json:"shot,omitempty"`
	landed string
}

type scriptResult struct {
	Path     string   `json:"path"`
	URL      string   `json:"url"`
	Ready    bool     `json:"ready"`
	Errors   []string `json:"errors"`
	Searches []struct {
		Input   string   `json:"input"`
		Visible []string `json:"visible"`
	} `json:"searches"`
}

// findChrome returns a Chrome or Chromium binary, preferring $CHROME_BIN.
func findChrome() string {
	for _, name := range []string{
		os.Getenv("CHROME_BIN"),
		"google-chrome", "chromium", "chromium-browser",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	} {
		if p, err := exec.LookPath(name); name != "" && err == nil {
			return p
		}
	}
	return ""
}

// The pages are loaded in a real browser, because the faults this guards
// against only show when the page's scripts run. CI must run it; a machine
// without Node or Chrome skips it.
func TestPagesLoadWithoutScriptErrors(t *testing.T) {
	chrome := findChrome()
	node, nodeErr := exec.LookPath("node")
	if chrome == "" || nodeErr != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("CI needs Node and Chrome: chrome=%q node error=%v", chrome, nodeErr)
		}
		t.Skip("needs Node and Chrome (set CHROME_BIN)")
	}

	agents := `[{"agent_id":"a1","name":"tomatoes","description":"","owner_scope":"partner","classification":"assistant"},` +
		`{"agent_id":"a2","name":"jokes","description":"","owner_scope":"partner","classification":"assistant"}]`
	collective := `{"agent_id":"c1","name":"greeter","description":"","owner_scope":"collective","classification":"assistant"},` +
		`{"agent_id":"c2","name":"librarian","description":"","owner_scope":"collective","classification":"assistant"}`
	reg := fullAdminReg().
		on(http.MethodGet, "/v1/workspaces/"+tUser+"/agents", http.StatusOK, `{"agents":`+agents+`}`).
		on(http.MethodGet, "/v1/agents", http.StatusOK, `[`+collective+`,`+agents[1:])
	s := newTestServer(t, reg, nil, nil)
	sess := testSession()
	sess.IsCollectiveAdmin = true
	sess.Expires = time.Now().Add(time.Hour)
	sess.TokenExpiry = sess.Expires
	s.sessions["page-scripts"] = sess
	routes := withSecurityHeaders(s.routes("../../docs"))
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A healthy, quiet live-update stream: the fake gateway's would close at
		// once, which the page rightly logs as an error.
		if r.URL.Path == "/notifications/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.URL.Query().Get("flash") == detailCode {
			r.AddCookie(&http.Cookie{Name: messageCookie, Value: base64.RawURLEncoding.EncodeToString([]byte("<b>plain</b> words"))})
		}
		routes.ServeHTTP(w, r)
	}))
	defer web.Close()

	search := func(label, table, query string, want ...string) scriptSearch {
		return scriptSearch{
			Input: `input[aria-label="` + label + `"]`,
			Rows:  table + " tbody tr",
			Query: query,
			want:  want,
		}
	}
	// The last script of the layout: a page cut short by a template error has
	// none of the scripts this test is about.
	const whole = `script[src*="/static/js/tooltip.js"]`
	// Attaches an image to a concierge turn and waits for its preview to load.
	const attach = `(async () => {
		const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGBgAAAABQABpfZFQAAAAABJRU5ErkJggg==";
		const files = new DataTransfer();
		files.items.add(new File([Uint8Array.from(atob(png), (c) => c.charCodeAt(0))], "dot.png", { type: "image/png" }));
		const form = document.createElement("form");
		form.innerHTML = '<textarea name="question"></textarea><input type="file">';
		form.querySelector("input").files = files.files;
		conciergeOnSubmit(form);
		const img = document.querySelector("img.col-concierge-thumb");
		await new Promise((resolve, reject) => {
			img.onload = resolve;
			img.onerror = () => reject(new Error("the preview did not load"));
			setTimeout(() => reject(new Error("the preview got no picture")), 5000);
		});
		if (img.naturalWidth !== 1 || img.alt !== "dot.png") throw new Error("wrong preview: " + img.alt);
	})()`
	pages := []scriptPage{
		{
			Path: "/workspace/agents", landed: "/workspace/agents", Ready: whole,
			Search: []scriptSearch{search("Search agents", "#agents-table", "tomat", "tomatoes")},
		},
		{Path: "/analytics", landed: "/admin#analytics", Ready: whole},
		{Path: "/admin", landed: "/admin", Ready: whole},
		// Each admin agent table has its own tab; a hidden box cannot be typed in.
		{
			Path: "/admin#agents-collective", landed: "/admin#agents-collective", Ready: whole,
			Search: []scriptSearch{search("Search collective agents", "#collective-agents-table", "libra", "librarian")},
		},
		{
			Path: "/admin#agents-user", landed: "/admin#agents-user", Ready: whole,
			Search: []scriptSearch{search("Search user agents", "#user-agents-table", "joke", "jokes")},
		},
		{Path: "/profile", landed: "/profile", Ready: whole, Run: attach},
		// A message is shown as text, so its paragraph holds no elements.
		{Path: "/consent?flash=detail", landed: "/consent", Ready: "#toaster .toast p:not(:has(*))"},
		// Ready once docsify has rendered the home page.
		{Path: "/help/", landed: "/help/#/", Ready: ".markdown-section h1"},
	}
	if dir := os.Getenv("PAGE_SHOTS_DIR"); dir != "" {
		for i, name := range []string{"agents", "analytics", "admin", "admin-collective", "admin-user", "attach", "message", "help"} {
			pages[i].Shot = filepath.Join(dir, name+".png")
		}
	}

	spec, err := json.Marshal(map[string]any{
		"chrome": chrome,
		// Hosted runners do not allow Chrome's sandbox.
		"noSandbox": os.Getenv("CI") != "",
		"base":      web.URL,
		"cookie":    map[string]string{"name": sessionCookieName, "value": "page-scripts"},
		"pages":     pages,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "testdata/page-scripts.mjs")
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(spec), &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("page-scripts.mjs: %v\n%s", err, stderr.String())
	}
	var results []scriptResult
	if err := json.Unmarshal(stdout.Bytes(), &results); err != nil || len(results) != len(pages) {
		t.Fatalf("bad result: %v\n%s", err, stdout.String())
	}

	for i, got := range results {
		want := pages[i]
		t.Run(want.Path, func(t *testing.T) {
			if got.URL != want.landed || !got.Ready {
				t.Errorf("landed on %q (ready=%v), want %q with %q", got.URL, got.Ready, want.landed, want.Ready)
			}
			for _, e := range got.Errors {
				t.Errorf("script error: %s", e)
			}
			for j, q := range got.Searches {
				if !slices.Equal(q.Visible, want.Search[j].want) {
					t.Errorf("%s: after typing %q the rows shown are %q, want %q",
						q.Input, want.Search[j].Query, q.Visible, want.Search[j].want)
				}
			}
		})
	}
}
