// provision-partner brings a founding-cohort Partner onto a Collective instance.
//
// Modes. Two match the identity paths the platform has; two prepare a
// fresh collective so those paths work:
//
//   - provision-collective — births a collective: the collectives row plus the
//     starter template pair (ADR-0095 — tell-me-a-joke open, tell-me-a-secret
//     denied-by-default) as collective-owned templates with fresh UUIDs, so
//     every partner-birth path has something to copy (#217). Idempotent on the
//     collective slug and the (collective_id, name) template key.
//
//   - realm-init — the post-import correctness step (B4). A freshly-imported
//     hardened realm (infra/prod/keycloak/realm-collective-prod.json) carries
//     every attribute mapper and client, but NOT unmanagedAttributePolicy —
//     that lives on the /users/profile endpoint, not the realm rep, so an
//     import cannot set it. Run this ONCE after first boot, before the first
//     partner, so admin-API attribute writes stick. One tool owns Keycloak
//     correctness; this is that step, not a runbook curl.
//
//   - invite  — the cohort/product path (ADR-0069/0077). Strikes an invitation
//     FROM a contractor card via the registry and prints the self-named
//     activation link. The invitee names themselves on the public showcase; the
//     gateway mints their member session token at activation. No Keycloak user
//     is created — that is the whole point of the lighter invite.
//
//   - direct  — the dev/ops path. Creates a full Keycloak-backed Partner in one
//     shot: a Keycloak user with lastName + the three JWT attributes + a
//     generated password, plus the partners row / workspace / workspace.owner
//     grant the baseline seed creates for kai/noor/sam. This path exists because
//     the platform has NO runtime endpoint that provisions a full Partner from
//     scratch — invitations mint Associates (member tokens), nominations promote
//     existing Associates. Provisioning the priya persona by hand this way took
//     six failures; this mode encodes the fixes (see runbook).
//
//   - check-identities — compares every account's effective partner_id with the
//     partners table and lists differences; --repair corrects them.
//
// Every mode verifies its own result so a failure is impossible to miss.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error
	switch os.Args[1] {
	case "provision-collective":
		err = runProvisionCollective(ctx, os.Args[2:])
	case "invite":
		err = runInvite(ctx, os.Args[2:])
	case "direct":
		err = runDirect(ctx, os.Args[2:])
	case "realm-init":
		err = runRealmInit(ctx, os.Args[2:])
	case "check-identities":
		err = runCheckIdentities(ctx, os.Args[2:])
	case "converge":
		err = runConverge(ctx, os.Args[2:])
	case "seed-fixtures":
		err = runSeedFixtures(ctx, os.Args[2:])
	case "platform-admin":
		err = runPlatformAdmin(ctx, os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		// flag.ErrHelp is the -h path on a sub-command: already printed, exit clean.
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "\nprovision-partner: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `provision-partner — bring a Partner onto a Collective instance

USAGE:
  provision-partner provision-collective [flags]
                                       insert a new collective row (slug, name,
                                       hostname) and birth it with the starter
                                       template agents (ADR-0095); idempotent
  provision-partner realm-init [flags] first-boot step: set unmanagedAttributePolicy
                                       =ADMIN_EDIT on the realm (the one thing a realm
                                       import cannot carry). Run once before partners.
  provision-partner check-identities [flags]
                                       compare every account's partner_id with the
                                       database; report only unless --repair
  provision-partner invite [flags]    cohort/product path: strike an invite from a
                                       contractor card, print the activation link
  provision-partner direct [flags]    dev/ops path: create a full Keycloak Partner +
                                       workspace in one shot; a generated password goes to
                                       --password-file, never to the output
  provision-partner converge [flags]  reconcile ALL tenants to a manifest (ADR-0112):
                                       birth + harden + first-owner for each collective,
                                       idempotently. Drives the modes above; safe to
                                       re-run every deploy. Manifest from --manifest or
                                       the COLLECTIVES_MANIFEST env var.
  provision-partner seed-fixtures [flags]
                                       seed the maintainer's user-facing starter plugin
                                       (plugins/collective-starter) into c0's collective
                                       workspace (__collective__) as collective-owned
                                       skills + agents (ADR-0134). Idempotent by name.
                                       They then ride to new collectives via
                                       provision-collective's copy.
  provision-partner platform-admin --collective-slug <slug> --username <name>
                                       grant the platform model-admin role
                                       (ADR-0150) to one existing Partner in one
                                       collective. No install has one until this
                                       is run. Idempotent.

Run "provision-partner <mode> -h" for the flags of each mode.

Defaults come from the environment (see docs/runbooks/lifecycle/provision-partner.md and
docs/runbooks/lifecycle/secrets-setup.md). The local make-dev values need no flags beyond
the mode-specific identity arguments.
`)
}
