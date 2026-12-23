// demo-seed — narrative builder for "c0 at day 60" (ADR-0100).
//
// Drives the real gateway and registry HTTP endpoints to produce a lived-in
// c0 collective. Re-run safe: existing items are detected via the live APIs
// and skipped without any local state file.
//
// Flags:
//
//	-scenario  path to the scenario YAML   (default: scenario.yaml beside the binary)
//	-keycloak  Keycloak base URL override
//	-registry  Registry base URL override
//	-gateway   Gateway base URL override
//	-db        Postgres DSN for the backdating pass (default: env DEMO_SEED_DSN)
//	-wipe      wipe the scenario's collective's narrative content first (requires -db); see wipe.go
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// Default scenario path: beside the binary, or beside the source file when
	// running via `go run .` from the tools/demo-seed directory.
	exe, _ := os.Executable()
	defaultScenario := filepath.Join(filepath.Dir(exe), "scenario.yaml")
	if _, err := os.Stat(defaultScenario); err != nil {
		// Fallback for `go run .` — use working directory.
		defaultScenario = "scenario.yaml"
	}

	var (
		scenarioPath = flag.String("scenario", defaultScenario, "path to scenario YAML")
		keycloak     = flag.String("keycloak", "", "Keycloak base URL (overrides scenario)")
		registry     = flag.String("registry", "", "Registry base URL (overrides scenario)")
		gateway      = flag.String("gateway", "", "Gateway base URL (overrides scenario)")
		dsn          = flag.String("db", os.Getenv("DEMO_SEED_DSN"), "Postgres DSN for the backdating pass")
		wipe         = flag.Bool("wipe", false, "wipe the scenario's collective's narrative content before seeding (requires -db)")
	)
	flag.Parse()

	sc, err := loadScenario(*scenarioPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "demo-seed: load scenario: %v\n", err)
		os.Exit(1)
	}
	if *keycloak != "" {
		sc.Services.Keycloak = *keycloak
	}
	if *registry != "" {
		sc.Services.Registry = *registry
	}
	if *gateway != "" {
		sc.Services.Gateway = *gateway
	}

	// Partner passwords may come from the environment (DEMO_<REF>_PASSWORD),
	// overriding the scenario's placeholder — so the prod image carries the
	// canonical scenario while real secrets stay out of it (ADR-0112 P4).
	applyPasswordEnv(sc, os.Getenv)

	if *wipe {
		if *dsn == "" {
			fmt.Fprintln(os.Stderr, "demo-seed: -wipe requires -db (or DEMO_SEED_DSN)")
			os.Exit(1)
		}
		fmt.Println("── demo-seed: wiping existing narrative content")
		if err := wipeCollective(ctx, *dsn, sc.CollectiveID); err != nil {
			fmt.Fprintf(os.Stderr, "demo-seed: wipe: %v\n", err)
			os.Exit(1)
		}
	}

	r := newRunner(sc)
	if err := r.run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "demo-seed: %v\n", err)
		os.Exit(1)
	}

	if *dsn != "" {
		if err := backdate(ctx, *dsn, sc, r.st); err != nil {
			fmt.Fprintf(os.Stderr, "demo-seed: backdate: %v\n", err)
			os.Exit(1)
		}
	} else {
		fmt.Fprintln(os.Stderr, "demo-seed: warning: -db not set; skipping backdating pass (timestamps will be 'now')")
	}

	fmt.Println("demo-seed: done — c0 is now lived-in")
}

// passwordEnv names the environment variable that carries ref's password.
func passwordEnv(ref string) string {
	return "DEMO_" + strings.ToUpper(ref) + "_PASSWORD"
}

// applyPasswordEnv overrides each partner's password from DEMO_<REF>_PASSWORD
// when that env var is set, leaving the scenario value otherwise. This lets the
// prod image ship the canonical scenario with placeholder passwords while the
// real per-persona secrets are injected at runtime from SSM (ADR-0112 P4).
func applyPasswordEnv(sc *Scenario, getenv func(string) string) {
	for i := range sc.Partners {
		if v := getenv(passwordEnv(sc.Partners[i].Ref)); v != "" {
			sc.Partners[i].Password = v
		}
	}
}
