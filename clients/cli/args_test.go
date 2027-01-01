package main

import (
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseArgs(t *testing.T) {
	type want struct {
		role string
		on   bool
		pos  []string
	}
	cases := []struct {
		name    string
		args    []string
		want    want
		wantErr string
	}{
		{"flags first", []string{"-role", "r", "-on", "a", "b"}, want{"r", true, []string{"a", "b"}}, ""},
		{"flags last", []string{"a", "b", "-role", "r", "-on"}, want{"r", true, []string{"a", "b"}}, ""},
		{"flags between", []string{"a", "--role=r", "b"}, want{"r", false, []string{"a", "b"}}, ""},
		{"value starts with a dash", []string{"a", "-role", "-x"}, want{"-x", false, []string{"a"}}, ""},
		{"after -- is positional", []string{"--", "-on", "b"}, want{"", false, []string{"-on", "b"}}, ""},
		{"a bool takes no word", []string{"-on", "false", "a", "b"}, want{}, `unexpected argument "b"`},
		{"too many", []string{"a", "b", "c"}, want{}, `unexpected argument "c"`},
		{"too few", nil, want{}, "the usage"},
		{"given twice", []string{"a", "-role", "x", "-role", "y"}, want{}, "more than once"},
		{"unknown flag", []string{"a", "-rol", "x"}, want{}, "not defined"},
		{"no value", []string{"a", "-role"}, want{}, "needs an argument"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("t", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			role := fs.String("role", "", "")
			on := fs.Bool("on", false, "")
			pos, err := parseArgs(fs, tc.args, 1, 2, "the usage")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs: %v", err)
			}
			if got := (want{*role, *on, pos}); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// recordingServer answers every service and records each request.
func recordingServer(t *testing.T) *[]string {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"agents":[{"agent_id":"a1","name":"helper"}],"acls":[],"project":{"project_id":"p1"}}`))
	}))
	t.Cleanup(srv.Close)
	for _, k := range []string{"REGISTRY_URL", "GATEWAY_URL", "CONCIERGE_URL", "METER_URL", "KEYCLOAK_URL"} {
		t.Setenv(k, srv.URL)
	}
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0", "preferred_username": "sam"})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	return &got
}

// A role or workspace flag means the same before and after the names.
func TestRoleAndWorkspaceFlagsInBothOrders(t *testing.T) {
	cases := []struct {
		name          string
		cmd           func([]string) error
		verb          []string
		flags, names  []string
		wantSubstring []string
	}{
		{"workspace member add", cmdWorkspace, []string{"member", "add"},
			[]string{"-role", "workspace.member", "-workspace", "other"}, []string{"noor"},
			[]string{"POST /v1/workspaces/other/members ", `"role_slug":"workspace.member"`}},
		{"workspace member remove", cmdWorkspace, []string{"member", "remove"},
			[]string{"-workspace", "other"}, []string{"noor"},
			[]string{"DELETE /v1/workspaces/other/members/noor"}},
		{"project member add", cmdProject, []string{"member", "add"},
			[]string{"-role", "project.owner"}, []string{"demo", "noor"},
			[]string{"POST /v1/projects/demo/members ", `"role_slug":"project.owner"`}},
	}
	for _, tc := range cases {
		for order, args := range map[string][]string{
			"flags first": append(append(append([]string{}, tc.verb...), tc.flags...), tc.names...),
			"flags last":  append(append(append([]string{}, tc.verb...), tc.names...), tc.flags...),
		} {
			t.Run(tc.name+" "+order, func(t *testing.T) {
				got := recordingServer(t)
				if err := tc.cmd(args); err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				if len(*got) != 1 {
					t.Fatalf("requests = %q, want one", *got)
				}
				for _, s := range tc.wantSubstring {
					if !strings.Contains((*got)[0], s) {
						t.Errorf("request %q lacks %q", (*got)[0], s)
					}
				}
			})
		}
	}
}

// Every verb refuses, before any request, an argument it cannot use.
func TestUnusableArgumentsAreRefused(t *testing.T) {
	verbs := map[string]func([]string) error{
		"agent-nomination": cmdAgentNomination, "answer": cmdAnswer, "ask": cmdAsk, "billing": cmdBilling,
		"bundle": cmdBundle, "card": cmdCard, "channels": cmdChannels, "consultancy": cmdConsultancy,
		"discussion": cmdDiscussion, "forum": cmdForum, "interact": cmdInteract, "interaction": cmdInteraction,
		"interactions": cmdInteractions, "invite": cmdInvite, "mark-seen": cmdMarkSeen, "member": cmdMember,
		"network": cmdNetwork, "nomination": cmdNomination, "profile": cmdProfile, "project": cmdProject,
		"publish": cmdPublish, "question": cmdReadQuestion, "review": cmdReview, "store": cmdStore,
		"unpublish": cmdUnpublish, "workspace": cmdWorkspace,
	}
	lines := []string{
		"agent-nomination list x", "agent-nomination approve i x", "agent-nomination approve i -template=false", "agent-nomination decline i x",
		"answer q extra -text t", "ask a -text two words", "billing policy x", "billing distribution x",
		"bundle verify a x", "card list x", "card add x -name n", "card edit c x -name n", "card remove c x",
		"channels list x", "channels identities x", "channels remove r x", "channels test r x", "channels enable r x",
		"channels unlink i x", "channels carriers -adapter email x", "consultancy accept e x", "consultancy show e x",
		"consultancy list x", "discussion show d x", "discussion post d x -text t", "forum list x", "forum show f x",
		"forum start f x -topic t -text t", "interact a x", "interaction approve i x", "interactions pending x",
		"invite list x", "invite revoke i x", "mark-seen n -all", "mark-seen n x", "member handles x",
		"member release-handle i x", "member remove u -workspace w", "member reactivate u x", "network list x",
		"network annotate e two words", "network remove e x", "network message e two words", "nomination list x",
		"nomination approve i x", "nomination decline i x", "profile show u x", "project list x", "project suggest x",
		"project show s x", "project share list s x", "project share remove s -agent a -member m -level full",
		"project member remove s u -role project.owner", "project agent add s a x", "project agent remove s a x",
		"project task status s t done x", "project task add s -title t", "publish a x", "question q x",
		"review show t x", "review resolve t x", "review list x", "store list x",
		"store create -name n -repo o/r", "store create -name n -backend s3 -integration i -repo o/r",
		"store create -name n -backend s3 -integration i -prefix p", "unpublish a x", "workspace list x",
		"workspace show w x", "workspace member list x", "workspace member add u x", "workspace member add u -role a -role b",
		"workspace member remove u x", "workspace update -public=false -name n", "workspace agent list x",
		"workspace agent acl helper show x", "workspace agent acl helper show -reason r",
		"workspace agent acl helper set s l -reson r", "workspace agent access test helper x -caller c",
		"workspace agent update helper x -requires-approval", "workspace agent nominate helper x",
	}
	for _, line := range lines {
		t.Run(line, func(t *testing.T) {
			got := recordingServer(t)
			words := strings.Fields(line)
			if err := verbs[words[0]](words[1:]); err == nil {
				t.Error("expected an error")
			}
			if len(*got) != 0 {
				t.Errorf("requests sent: %q", *got)
			}
		})
	}
}

// whoami and inbox take no argument; main refuses one through noArgs.
func TestNoArgs(t *testing.T) {
	if err := noArgs("inbox", nil); err != nil {
		t.Errorf("noArgs: %v", err)
	}
	if err := noArgs("inbox", []string{"x"}); err == nil {
		t.Error("expected an error")
	}
}

// Flags after the positional argument, on verbs that used to take them only there
// or only before it.
func TestFlagsEitherSideOfTheID(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f.json")
	if err := os.WriteFile(out, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		cmd  func([]string) error
		args []string
		want string
	}{
		{"ask", cmdAsk, []string{"-text", "hi", "a1"}, `"agent_id":"a1"`},
		{"acl set", cmdWorkspace, []string{"agent", "acl", "-reason", "why", "helper", "set", "s", "full"}, `"reason":"why"`},
		{"acl preview", cmdWorkspace, []string{"agent", "acl", "helper", "preview", out}, "/acls/preview"},
		{"discussion", cmdDiscussion, []string{"post", "-text", "hi", "d1"}, "/v1/discussions/d1/messages"},
		{"card edit", cmdCard, []string{"edit", "-name", "n", "c1"}, "PATCH /v1/cards/c1 "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := recordingServer(t)
			if err := tc.cmd(tc.args); err != nil {
				t.Fatalf("%v: %v", tc.args, err)
			}
			if len(*got) == 0 || !strings.Contains((*got)[len(*got)-1], tc.want) {
				t.Errorf("requests = %q, want the last to contain %q", *got, tc.want)
			}
		})
	}
}

// An empty workspace, such as from an unset shell variable, is refused before
// any request instead of acting on the caller's own workspace.
func TestEmptyWorkspaceIsRefused(t *testing.T) {
	cases := map[string]struct {
		cmd  func([]string) error
		args []string
	}{
		"member add":             {cmdWorkspace, []string{"member", "add", "noor", "-workspace", ""}},
		"member add, equals":     {cmdWorkspace, []string{"member", "add", "noor", "-workspace="}},
		"member remove":          {cmdWorkspace, []string{"member", "remove", "noor", "-workspace", ""}},
		"member list":            {cmdWorkspace, []string{"member", "list", "--workspace="}},
		"transfer":               {cmdWorkspace, []string{"transfer", "-to", "noor", "-slug", ""}},
		"update":                 {cmdWorkspace, []string{"update", "-public", "-slug", ""}},
		"show":                   {cmdWorkspace, []string{"show", ""}},
		"token create":           {cmdWorkspace, []string{"token", "create", "-name", "n", "-workspace", ""}},
		"token revoke":           {cmdWorkspace, []string{"token", "revoke", "-id", "i", "-workspace", ""}},
		"store create":           {cmdStore, []string{"create", "-name", "n", "-workspace", ""}},
		"workspace agent create": {cmdWorkspace, []string{"agent", "create", "-name", "n", "-workspace", ""}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := recordingServer(t)
			err := tc.cmd(tc.args)
			if err == nil || !strings.Contains(err.Error(), "is empty") {
				t.Errorf("err = %v, want an empty-value refusal", err)
			}
			if len(*got) != 0 {
				t.Errorf("requests sent: %q", *got)
			}
		})
	}
}
