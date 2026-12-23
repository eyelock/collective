package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeC0Agents models c0's collective-owned set — what SeedCollectiveAgents
// copies into a new collective: the constitutional trio (is_template=false)
// plus the demo template pair (is_template=true).
var fakeC0Agents = []collectiveAgentRow{
	{Name: "agent-builder", IsTemplate: false, ACLs: "open=full"},
	{Name: "concierge", IsTemplate: false, ACLs: "open=full"},
	{Name: "onboarding-guide", IsTemplate: false, ACLs: "open=full"},
	{Name: "tell-me-a-joke", IsTemplate: true, ACLs: "open=full"},
	{Name: "tell-me-a-secret", IsTemplate: true, ACLs: "open=denied"},
	{Name: "scheduling-agent", IsTemplate: true, ACLs: "open=full"},
}

// fakeCollectiveStore implements collectiveStore in memory. Error fields force
// the failure branches; the captured fields record what runProvisionCollective
// actually wrote and against which collective id.
type fakeCollectiveStore struct {
	existingID  string // non-empty = the slug already exists under this id
	insertErr   error
	getErr      error
	seedErr     error
	listErr     error
	seedOmit    string // a name SeedCollectiveAgents omits (simulates c0 lacking it)
	listMissing string // a seeded name to omit from the list (verify-after failure)

	insertedID, insertedSlug, insertedName, insertedHostname, insertedChannel string
	seededFor                                                                 string // collective id SeedCollectiveAgents was called with
	closed                                                                    bool

	// ADR-0134
	provisionWsErr  error
	provisionedWs   string // collective id ProvisionCollectiveWorkspace was called with
	copySkillsErr   error
	copiedSkillsFor string // collective id CopyCollectiveSkills was called with
	copySkillsN     int
	copySkipped     bool

	motdForumCalledFor string // collective id EnsureMOTDForum was called with ("" = not called)

	// #531
	evalRunnerFor    string // collective id SeedEvalRunner was called with
	evalRunnerExists bool
	evalRunnerErr    error
}

func (f *fakeCollectiveStore) SeedEvalRunner(_ context.Context, collectiveID string) (bool, error) {
	if f.evalRunnerErr != nil {
		return false, f.evalRunnerErr
	}
	f.evalRunnerFor = collectiveID
	return !f.evalRunnerExists, nil
}

func (f *fakeCollectiveStore) ProvisionCollectiveWorkspace(_ context.Context, collectiveID string) (string, error) {
	if f.provisionWsErr != nil {
		return "", f.provisionWsErr
	}
	f.provisionedWs = collectiveID
	return "wks-collective-" + collectiveID, nil
}

func (f *fakeCollectiveStore) CopyCollectiveSkills(_ context.Context, collectiveID, _ string) (int, bool, error) {
	if f.copySkillsErr != nil {
		return 0, false, f.copySkillsErr
	}
	f.copiedSkillsFor = collectiveID
	return f.copySkillsN, f.copySkipped, nil
}

func (f *fakeCollectiveStore) UpsertCollective(_ context.Context, id, slug, name, hostname, channel string) (bool, error) {
	if f.insertErr != nil {
		return false, f.insertErr
	}
	// Reconcile semantics: name + hostname + channel are written whether the row
	// is newly inserted or an existing one being updated.
	f.insertedSlug, f.insertedName, f.insertedHostname, f.insertedChannel = slug, name, hostname, channel
	if f.existingID != "" {
		return false, nil // existing row: reconciled (not an insert), id is kept
	}
	f.insertedID = id
	return true, nil
}

func (f *fakeCollectiveStore) GetCollective(_ context.Context, slug string) (collectiveRow, error) {
	if f.getErr != nil {
		return collectiveRow{}, f.getErr
	}
	id := f.insertedID
	if f.existingID != "" {
		id = f.existingID
	}
	hn := f.insertedHostname
	ch := f.insertedChannel
	return collectiveRow{ID: id, Slug: slug, Name: f.insertedName, Hostname: &hn, Channel: &ch}, nil
}

func (f *fakeCollectiveStore) SeedCollectiveAgents(_ context.Context, collectiveID string) ([]string, []string, error) {
	if f.seedErr != nil {
		return nil, nil, f.seedErr
	}
	f.seededFor = collectiveID
	var names []string
	for _, a := range fakeC0Agents {
		if a.Name == f.seedOmit {
			continue
		}
		names = append(names, a.Name)
	}
	return names, nil, nil
}

func (f *fakeCollectiveStore) ListCollectiveAgents(_ context.Context, collectiveID string) ([]collectiveAgentRow, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []collectiveAgentRow
	for i, a := range fakeC0Agents {
		if a.Name == f.listMissing || a.Name == f.seedOmit {
			continue
		}
		row := a
		row.ID = "agt-" + string(rune('1'+i))
		out = append(out, row)
	}
	return out, nil
}

func (f *fakeCollectiveStore) FirstAdminPartner(_ context.Context, _ string) (string, error) {
	return "admin-partner-id", nil
}

func (f *fakeCollectiveStore) EnsureMOTDForum(_ context.Context, collectiveID, _ string) (string, bool, error) {
	f.motdForumCalledFor = collectiveID
	return "motd-forum-id", true, nil
}

func (f *fakeCollectiveStore) Close() { f.closed = true }

// withFakeCollectiveStore swaps the openCollectiveStore seam for the test.
func withFakeCollectiveStore(t *testing.T, fs *fakeCollectiveStore) {
	t.Helper()
	prev := openCollectiveStore
	openCollectiveStore = func(_ context.Context, _ string) (collectiveStore, error) { return fs, nil }
	t.Cleanup(func() { openCollectiveStore = prev })
}

func collectiveArgs(extra ...string) []string {
	return append([]string{
		"-slug", "c1", "-name", "Collective One",
		"-hostname", "c1.collectives.eyelock.net"}, extra...)
}

func TestRunProvisionCollective_HappyPath(t *testing.T) {
	fs := &fakeCollectiveStore{}
	withFakeCollectiveStore(t, fs)

	if err := runProvisionCollective(context.Background(), collectiveArgs()); err != nil {
		t.Fatalf("runProvisionCollective: %v", err)
	}
	if fs.insertedSlug != "c1" || fs.insertedName != "Collective One" ||
		fs.insertedHostname != "c1.collectives.eyelock.net" {
		t.Fatalf("inserted collective wrong: %+v", fs)
	}
	if fs.insertedID == "" {
		t.Fatalf("no id was generated for the collective")
	}
	if fs.insertedID == defaultCollectiveID {
		t.Fatalf("generated id must never be the c0 reserved UUID")
	}
	// The collective agents were seeded against the verified collective id.
	if fs.seededFor != fs.insertedID {
		t.Fatalf("agents seeded for %q, want the verified collective id %q", fs.seededFor, fs.insertedID)
	}
	if !fs.closed {
		t.Fatalf("store was not closed")
	}
}

func TestRunProvisionCollective_ProvisionsWorkspaceAndCopiesSkills(t *testing.T) {
	// ADR-0134: the collective workspace is provisioned (against the verified id)
	// and skills are copied — both keyed off the same verified collective id the
	// agents seed against.
	fs := &fakeCollectiveStore{copySkillsN: 3}
	withFakeCollectiveStore(t, fs)

	if err := runProvisionCollective(context.Background(), collectiveArgs()); err != nil {
		t.Fatalf("runProvisionCollective: %v", err)
	}
	if fs.provisionedWs != fs.insertedID {
		t.Fatalf("collective workspace provisioned for %q, want the verified id %q", fs.provisionedWs, fs.insertedID)
	}
	if fs.copiedSkillsFor != fs.insertedID {
		t.Fatalf("skills copied for %q, want the verified id %q", fs.copiedSkillsFor, fs.insertedID)
	}
}

func TestRunProvisionCollective_SkillCopySkipIsNotFatal(t *testing.T) {
	// COLLECTIVE_ROOT_KEY absent → CopyCollectiveSkills reports skipped; the
	// collective is still provisioned successfully.
	fs := &fakeCollectiveStore{copySkipped: true}
	withFakeCollectiveStore(t, fs)

	if err := runProvisionCollective(context.Background(), collectiveArgs()); err != nil {
		t.Fatalf("runProvisionCollective with skill-copy skip: %v", err)
	}
}

func TestRunProvisionCollective_ExistingCollectiveStillSeedsAgents(t *testing.T) {
	// The c1-today case (#222): the collectives row exists but was born before
	// the platform agents landed. A re-run must seed them against the EXISTING
	// row's id, not the discarded fresh one.
	fs := &fakeCollectiveStore{existingID: "e1e10000-0000-0000-0000-000000000001"}
	withFakeCollectiveStore(t, fs)

	if err := runProvisionCollective(context.Background(), collectiveArgs()); err != nil {
		t.Fatalf("runProvisionCollective: %v", err)
	}
	if fs.seededFor != fs.existingID {
		t.Fatalf("agents seeded for %q, want the existing collective id %q", fs.seededFor, fs.existingID)
	}
}

func TestRunProvisionCollective_ExistingCollectiveReconcilesHostname(t *testing.T) {
	// The c0-404 fix: a collective row exists with a stale/NULL hostname, so once
	// any sibling gets a hostname the resolver stops falling back and 404s it. A
	// converge run must UPDATE the existing row's hostname to the declared value,
	// not leave it unchanged (the old ON CONFLICT DO NOTHING bug).
	fs := &fakeCollectiveStore{existingID: "e1e10000-0000-0000-0000-000000000001"}
	withFakeCollectiveStore(t, fs)

	if err := runProvisionCollective(context.Background(), collectiveArgs()); err != nil {
		t.Fatalf("runProvisionCollective: %v", err)
	}
	if fs.insertedHostname != "c1.collectives.eyelock.net" {
		t.Fatalf("hostname not reconciled on existing collective: got %q, want the declared value", fs.insertedHostname)
	}
}

func TestRunProvisionCollective_VerifyAfterFailsOnMissingAgent(t *testing.T) {
	// An agent was seeded but is absent from the read-back — the collective is
	// left incomplete and provisioning must fail loudly, naming it.
	fs := &fakeCollectiveStore{listMissing: "tell-me-a-secret"}
	withFakeCollectiveStore(t, fs)

	err := runProvisionCollective(context.Background(), collectiveArgs())
	if err == nil || !strings.Contains(err.Error(), "tell-me-a-secret") {
		t.Fatalf("want verify-after error naming the missing agent, got: %v", err)
	}
}

func TestRunProvisionCollective_VerifyAfterFailsWhenC0MissingConstitutional(t *testing.T) {
	// c0 (the seed source) lacks a constitutional agent — every new collective
	// would be born broken, so provisioning must refuse and name the gap.
	fs := &fakeCollectiveStore{seedOmit: "concierge"}
	withFakeCollectiveStore(t, fs)

	err := runProvisionCollective(context.Background(), collectiveArgs())
	if err == nil || !strings.Contains(err.Error(), "concierge") ||
		!strings.Contains(err.Error(), "constitutional") {
		t.Fatalf("want verify-after error about the missing constitutional agent, got: %v", err)
	}
}

func TestRunProvisionCollective_Validation(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing slug", []string{"-name", "X", "-hostname", "x.example.com"}, "--slug is required"},
		{"bad slug", []string{"-slug", "C One", "-name", "X", "-hostname", "x.example.com"}, "lowercase alphanumeric"},
		{"missing name", []string{"-slug", "c1", "-hostname", "x.example.com"}, "--name is required"},
		{"bad uuid", collectiveArgs("-id", "not-a-uuid"), "not a valid UUID"},
		{"c0 reserved uuid", collectiveArgs("-id", defaultCollectiveID), "c0 reserved UUID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The store must never be opened on a validation failure.
			withFakeCollectiveStore(t, nil)
			err := runProvisionCollective(context.Background(), tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got: %v", tc.want, err)
			}
		})
	}
}

// #531: every provisioned collective gets the agent-eval-runner Partner, seeded
// against the VERIFIED id, so a re-run backfills an existing collective too.
func TestRunProvisionCollective_SeedsEvalRunner(t *testing.T) {
	fs := &fakeCollectiveStore{}
	withFakeCollectiveStore(t, fs)
	if err := runProvisionCollective(context.Background(), collectiveArgs()); err != nil {
		t.Fatalf("runProvisionCollective: %v", err)
	}
	if fs.evalRunnerFor != fs.insertedID {
		t.Fatalf("eval runner seeded for %q, want the verified collective id %q", fs.evalRunnerFor, fs.insertedID)
	}
}

func TestRunProvisionCollective_ExistingCollectiveGetsEvalRunner(t *testing.T) {
	fs := &fakeCollectiveStore{existingID: "e1e10000-0000-0000-0000-000000000001", evalRunnerExists: true}
	withFakeCollectiveStore(t, fs)
	if err := runProvisionCollective(context.Background(), collectiveArgs()); err != nil {
		t.Fatalf("runProvisionCollective: %v", err)
	}
	if fs.evalRunnerFor != fs.existingID {
		t.Fatalf("eval runner seeded for %q, want the existing collective id %q", fs.evalRunnerFor, fs.existingID)
	}
}

func TestRunProvisionCollective_EvalRunnerSeedFailureIsFatal(t *testing.T) {
	fs := &fakeCollectiveStore{evalRunnerErr: errors.New("db down")}
	withFakeCollectiveStore(t, fs)
	err := runProvisionCollective(context.Background(), collectiveArgs())
	if err == nil || !strings.Contains(err.Error(), "agent-eval-runner") {
		t.Fatalf("got %v, want a seed agent-eval-runner error", err)
	}
}
