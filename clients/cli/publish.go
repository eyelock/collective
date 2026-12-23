// publish.go — Wave 2 C5 CLI verbs.
//
//	collective publish <agent_id> [-out <dir>]
//	collective unpublish <agent_id>
//	collective marketplace [-partner <username>] [-url <collective-base-url>]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func cmdPublish(args []string) error {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	out := fs.String("out", "", "if set, materialise the bundle as a YNH plugin directory under this path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) != 1 {
		return fmt.Errorf("usage: collective publish <agent_id> [-out <dir>]")
	}
	agentID := rest[0]

	body, status, err := regCall(http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/publish", nil, nil)
	if err != nil {
		return fmt.Errorf("publish call failed: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("publish failed (status %d): %s", status, string(body))
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	bundleURL, _ := resp["bundle_url"].(string)
	fmt.Printf("Published %s.\n  Marketplace entry visible at /v1/marketplace.json\n  Bundle: %s\n", agentID, bundleURL)

	if *out == "" {
		return nil
	}
	return materialiseBundle(bundleURL, *out)
}

func cmdUnpublish(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: collective unpublish <agent_id>")
	}
	body, status, err := regCall(http.MethodPost, "/v1/agents/"+url.PathEscape(args[0])+"/unpublish", nil, nil)
	if err != nil {
		return fmt.Errorf("unpublish call failed: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("unpublish failed (status %d): %s", status, string(body))
	}
	fmt.Printf("Unpublished %s.\n", args[0])
	return nil
}

func cmdMarketplace(args []string) error {
	fs := flag.NewFlagSet("marketplace", flag.ContinueOnError)
	partner := fs.String("partner", "", "filter to one Partner's published agents")
	urlFlag := fs.String("url", "", "tap an external collective's marketplace (base URL, e.g. https://collective.example.com)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	base := strings.TrimRight(env("REGISTRY_URL", defaultRegistry), "/")
	if *urlFlag != "" {
		base = strings.TrimRight(*urlFlag, "/")
	}
	path := "/v1/marketplace.json"
	if *partner != "" {
		path = "/v1/partners/" + url.PathEscape(*partner) + "/marketplace.json"
	}

	// Marketplace endpoints are unauthenticated; still pass collective_id when
	// hitting our own registry so the cache resolves. External taps pass
	// nothing — the remote collective owns its own scoping.
	full := base + path
	if *urlFlag == "" {
		_, cid, err := cliIdentity()
		if err != nil {
			return err
		}
		full += "?collective_id=" + url.QueryEscape(cid)
	}

	resp, err := http.Get(full)
	if err != nil {
		return fmt.Errorf("fetch failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("marketplace fetch failed (status %d): %s", resp.StatusCode, string(body))
	}

	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return fmt.Errorf("marketplace response not JSON: %w", err)
	}
	plugins, _ := m["plugins"].([]any)
	name, _ := m["name"].(string)
	fmt.Printf("Marketplace: %s (%d plugins)\n", name, len(plugins))
	for _, p := range plugins {
		row, _ := p.(map[string]any)
		fmt.Printf("  - %s\n    %s\n    %s\n",
			row["name"], row["description"], row["source"])
	}
	return nil
}

// materialiseBundle fetches the bundle JSON from bundleURL and writes a
// YNH-plugin directory layout under outDir/<agent-slug>/.
func materialiseBundle(bundleURL, outDir string) error {
	resp, err := http.Get(bundleURL)
	if err != nil {
		return fmt.Errorf("bundle fetch failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bundle fetch failed (status %d): %s", resp.StatusCode, string(body))
	}

	var bundle map[string]any
	if err := json.Unmarshal(body, &bundle); err != nil {
		return fmt.Errorf("bundle not JSON: %w", err)
	}
	slug, _ := bundle["name"].(string)
	if slug == "" {
		return fmt.Errorf("bundle missing name")
	}

	dir := filepath.Join(outDir, slug, ".agents", "harness")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir failed: %w", err)
	}
	pretty, _ := json.MarshalIndent(bundle, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), pretty, 0o644); err != nil {
		return fmt.Errorf("write plugin.json failed: %w", err)
	}

	// Also drop a README with the publish metadata
	desc, _ := bundle["description"].(string)
	readme := fmt.Sprintf("# %s\n\n%s\n\nPublished as a YNH plugin from a Collective. See `.agents/harness/plugin.json` for the manifest including the original ACL contract.\n", slug, desc)
	_ = os.WriteFile(filepath.Join(outDir, slug, "README.md"), []byte(readme), 0o644)

	fmt.Printf("Wrote bundle to %s/\n", filepath.Join(outDir, slug))
	return nil
}
