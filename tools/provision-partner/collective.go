package main

import (
	"context"
	"flag"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// collectiveStore is the slice of store that provision-collective consumes —
// the seam that lets tests fake the DB side (the partnerStore pattern).
type collectiveStore interface {
	UpsertCollective(ctx context.Context, id, slug, name, hostname, channel string) (bool, error)
	GetCollective(ctx context.Context, slug string) (collectiveRow, error)
	// ProvisionCollectiveWorkspace creates the collective's own workspace
	// (ADR-0134) and returns its id; idempotent. Runs BEFORE SeedCollectiveAgents
	// so the seeded agents can be homed in it.
	ProvisionCollectiveWorkspace(ctx context.Context, collectiveID string) (string, error)
	SeedCollectiveAgents(ctx context.Context, collectiveID string) (seeded, kept []string, err error)
	// SeedEvalRunner ensures the collective's agent-eval-runner Partner exists
	// (ADR-0177, #531); created=false when it already did.
	SeedEvalRunner(ctx context.Context, collectiveID string) (created bool, err error)
	// CopyCollectiveSkills copies c0's collective-workspace skills into this
	// collective's, re-keyed (ADR-0134). skipped=true when COLLECTIVE_ROOT_KEY is
	// absent. Runs AFTER SeedCollectiveAgents so the agent_skills links resolve.
	CopyCollectiveSkills(ctx context.Context, collectiveID, destWsID string) (copied int, skipped bool, err error)
	ListCollectiveAgents(ctx context.Context, collectiveID string) ([]collectiveAgentRow, error)
	// FirstAdminPartner returns the partner_id of the first collective.admin in
	// the collective, or ("", nil) if none exists yet. Used by convergeMOTDForum
	// to resolve the forum author without opening a raw DB connection.
	FirstAdminPartner(ctx context.Context, collectiveID string) (string, error)
	// EnsureMOTDForum creates the collective's MOTD forum if motd_forum_id is not
	// yet set, then writes the pointer back. Idempotent: a non-nil motd_forum_id
	// is returned unchanged. adminPartnerID is used as created_by.
	EnsureMOTDForum(ctx context.Context, collectiveID, adminPartnerID string) (forumID string, created bool, err error)
	Close()
}

// openCollectiveStore is swapped by tests to inject a fake collectiveStore.
var openCollectiveStore = func(ctx context.Context, databaseURL string) (collectiveStore, error) {
	return newStore(ctx, databaseURL)
}

// runProvisionCollective inserts a new collective row into the database and
// births it with the starter template pair (ADR-0095, #217): tell-me-a-joke
// (open) and tell-me-a-secret (denied-by-default) as collective-owned
// templates, so every partner-birth path has something to copy and the
// first-five-minutes experience is never a blank page. Both steps are
// idempotent — ON CONFLICT upserts name + hostname on the collectives slug, and
// DO NOTHING on the (collective_id, name) template key — and a verify-after
// SELECT confirms the final state whether the rows were just inserted or already
// existed.
func runProvisionCollective(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("provision-collective", flag.ContinueOnError)
	var (
		slugFlag     = fs.String("slug", "", "collective slug, e.g. c1 (alphanumeric + hyphens)")
		nameFlag     = fs.String("name", "", "collective display name, e.g. \"Collective One\"")
		hostnameFlag = fs.String("hostname", "", "fully-qualified hostname, e.g. c1.collectives.eyelock.net")
		channelFlag  = fs.String("channel", cfg.channel, "release channel this box owns: prod|edge (ADR-0163/0169)")
		idFlag       = fs.String("id", "", "UUID to use (generated if omitted)")
		dbFlag       = fs.String("database-url", cfg.databaseURL, "Postgres DATABASE_URL")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}

	slug := strings.TrimSpace(*slugFlag)
	if slug == "" {
		return fmt.Errorf("--slug is required")
	}
	if !slugRe.MatchString(slug) {
		return fmt.Errorf("--slug %q must be lowercase alphanumeric with hyphens (no spaces, no uppercase)", slug)
	}
	name := strings.TrimSpace(*nameFlag)
	if name == "" {
		return fmt.Errorf("--name is required")
	}
	hostname := strings.TrimSpace(*hostnameFlag)
	channel := strings.TrimSpace(*channelFlag)

	collectiveID := strings.TrimSpace(*idFlag)
	if collectiveID == "" {
		collectiveID = uuid.New().String()
	} else {
		if _, err := uuid.Parse(collectiveID); err != nil {
			return fmt.Errorf("--id %q is not a valid UUID: %w", collectiveID, err)
		}
		if collectiveID == defaultCollectiveID {
			return fmt.Errorf("--id must not be the c0 reserved UUID %s", defaultCollectiveID)
		}
	}

	st, err := openCollectiveStore(ctx, *dbFlag)
	if err != nil {
		return err
	}
	defer st.Close()

	inserted, err := st.UpsertCollective(ctx, collectiveID, slug, name, hostname, channel)
	if err != nil {
		return err
	}

	row, err := st.GetCollective(ctx, slug)
	if err != nil {
		return fmt.Errorf("verify-after: %w", err)
	}

	if inserted {
		fmt.Printf("• inserted collective %q (id %s)\n", slug, row.ID)
	} else {
		fmt.Printf("• collective %q already existed — name + hostname + channel reconciled to the declared values\n", slug)
	}
	hn := "(null)"
	if row.Hostname != nil {
		hn = *row.Hostname
	}
	ch := "(null)"
	if row.Channel != nil {
		ch = *row.Channel
	}
	fmt.Printf("  id       : %s\n", row.ID)
	fmt.Printf("  slug     : %s\n", row.Slug)
	fmt.Printf("  name     : %s\n", row.Name)
	fmt.Printf("  hostname : %s\n", hn)
	fmt.Printf("  channel  : %s\n", ch)

	// ADR-0134: the collective owns a workspace where its fixtures (agents + the
	// skills they compose) live. Create it BEFORE seeding agents so they can be
	// homed in it (the relaxed ownership CHECK requires a workspace_id).
	collectiveWsID, err := st.ProvisionCollectiveWorkspace(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("provision collective workspace: %w", err)
	}
	fmt.Printf("• collective workspace ready (id %s, slug %q)\n", collectiveWsID, reservedCollectiveSlug)

	// Collective agents seed against the VERIFIED id, so an already-existing
	// collective (where the generated/passed id was discarded) still gets them.
	// The whole c0 set is copied: the constitutional trio (one shared instance
	// each) and the demo templates (copied per partner at birth).
	seeded, kept, err := st.SeedCollectiveAgents(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("seed collective agents: %w", err)
	}
	for _, n := range seeded {
		fmt.Printf("• seeded collective agent %q (collective-owned, fresh UUID)\n", n)
	}
	for _, n := range kept {
		fmt.Printf("• collective agent %q already existed — existing row kept unchanged\n", n)
	}

	// The agent-eval-runner Partner (ADR-0177, #531). An eval run no longer asks as
	// it (§4 asks as whoever started the run), but it is still seeded: c0's comes
	// from its migration, every other collective's from here (idempotent).
	created, err := st.SeedEvalRunner(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("seed agent-eval-runner: %w", err)
	}
	if created {
		fmt.Printf("• seeded the agent-eval-runner Partner (agent evals no longer ask as it)\n")
	} else {
		fmt.Printf("• agent-eval-runner Partner already existed — kept unchanged\n")
	}

	// ADR-0134: copy c0's collective-workspace skills into this collective's,
	// re-keyed under its own workspace key, and recreate the agent_skills links by
	// matching agent name. Runs AFTER seeding so the collective agents exist to
	// link to. Skipped (not failed) when COLLECTIVE_ROOT_KEY is absent — the
	// collective is still whole, just without inherited skills until a later run
	// with the key present.
	copied, skipped, err := st.CopyCollectiveSkills(ctx, row.ID, collectiveWsID)
	if err != nil {
		return fmt.Errorf("copy collective skills: %w", err)
	}
	switch {
	case skipped:
		fmt.Printf("• collective skills NOT copied — COLLECTIVE_ROOT_KEY not set; re-run with it to inherit c0's collective skills\n")
	case copied > 0:
		fmt.Printf("• copied %d collective skill(s) from c0, re-keyed under this collective's workspace key\n", copied)
	default:
		fmt.Printf("• no collective skills to copy from c0\n")
	}

	// Verify-after: read the collective-owned set back and assert (a) c0 defines
	// the constitutional trio — else the source is broken and no collective can
	// be made whole — and (b) every agent c0 defines now exists here. seeded ∪
	// kept is exactly c0's set as this run saw it.
	agents, err := st.ListCollectiveAgents(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("verify-after: %w", err)
	}
	byName := make(map[string]collectiveAgentRow, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
	}
	expected := make(map[string]bool, len(seeded)+len(kept))
	for _, n := range seeded {
		expected[n] = true
	}
	for _, n := range kept {
		expected[n] = true
	}
	for _, name := range constitutionalAgentNames {
		if !expected[name] {
			return fmt.Errorf("verify-after: c0 is missing constitutional agent %q — cannot seed it into %q", name, slug)
		}
	}
	for name := range expected {
		if _, ok := byName[name]; !ok {
			return fmt.Errorf("verify-after: collective agent %q not found after seeding", name)
		}
	}

	templateCount := 0
	for _, a := range agents {
		kind := "constitutional"
		if a.IsTemplate {
			kind = "template"
			templateCount++
		}
		fmt.Printf("  agent : %s (%s, id %s, acl %s)\n", a.Name, kind, a.ID, a.ACLs)
	}

	fmt.Printf("\n✓ Collective %q is ready — %d collective agent(s); partner-birth paths will copy its %d template(s).\n", slug, len(agents), templateCount)
	return nil
}
