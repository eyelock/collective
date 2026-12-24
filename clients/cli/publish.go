// publish.go — Wave 2 C5 CLI verbs.
//
//	collective publish <agent_id> [-out <dir>]
//	collective unpublish <agent_id>
//	collective marketplace [-partner <username>] [-url <collective-base-url>]
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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
	// A registry reached on one host for every collective needs to be told
	// which, as for bundle verify; on a collective's own host it is ignored.
	_, cid, err := cliIdentity()
	if err != nil {
		return err
	}
	return materialiseBundle(bundleURL+"?collective_id="+url.QueryEscape(cid), *out)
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

// collectiveDataFile holds Collective's own block of a bundle (origin,
// behaviour, ACL contract), beside the manifest: ynh refuses any manifest field
// it does not know.
const collectiveDataFile = "collective-agent.json"

// manifestFields are the bundle's fields that go into ynh's manifest.
var manifestFields = []string{"$schema", "name", "version", "description", "author"}

// ynh's rule for a harness name, and the runs of characters outside letters and
// digits that become one hyphen. The registry names its git bundles the same way.
var (
	harnessNameValid = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	harnessNameGap   = regexp.MustCompile(`[^a-zA-Z0-9]+`)
)

// harnessName is an agent's name as ynh accepts it, which also makes it safe as
// a directory name. A name with no letter or digit takes the agent's id.
func harnessName(name, agentID string) string {
	if harnessNameValid.MatchString(name) {
		return name
	}
	if slug := strings.Trim(strings.ToLower(harnessNameGap.ReplaceAllString(name, "-")), "-"); slug != "" {
		return slug
	}
	id, _, _ := strings.Cut(agentID, "-")
	return "agent-" + harnessNameGap.ReplaceAllString(id, "")
}

// publishedBundle is the part of the bundle response that is read by field. The
// Collective block is kept as received.
type publishedBundle struct {
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	CollectiveAgent json.RawMessage `json:"collective_agent"`
}

type collectiveAgent struct {
	Origin struct {
		AgentID string `json:"agent_id"`
	} `json:"origin"`
	Behaviour struct {
		SystemPrompt string `json:"system_prompt"`
	} `json:"behaviour"`
}

// materialiseBundle fetches the bundle JSON from bundleURL and writes a ynh
// harness under outDir/<name>/: the manifest, the system prompt as AGENTS.md
// (where ynh reads instructions), Collective's data file and a README.
func materialiseBundle(bundleURL, outDir string) error {
	resp, err := http.Get(bundleURL)
	if err != nil {
		return fmt.Errorf("bundle fetch failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("bundle read failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bundle fetch failed (status %d): %s", resp.StatusCode, string(body))
	}

	var bundle publishedBundle
	var fields map[string]json.RawMessage
	var agent collectiveAgent
	if err := json.Unmarshal(body, &bundle); err != nil {
		return fmt.Errorf("bundle not JSON: %w", err)
	}
	if err := json.Unmarshal(body, &fields); err != nil {
		return fmt.Errorf("bundle not JSON: %w", err)
	}
	if bundle.Name == "" {
		return fmt.Errorf("bundle missing name")
	}
	if len(bundle.CollectiveAgent) > 0 {
		if err := json.Unmarshal(bundle.CollectiveAgent, &agent); err != nil {
			return fmt.Errorf("bundle collective_agent block: %w", err)
		}
	}
	name := harnessName(bundle.Name, agent.Origin.AgentID)

	manifest := map[string]any{}
	for _, f := range manifestFields {
		if v, ok := fields[f]; ok {
			manifest[f] = v
		}
	}
	manifest["name"] = name
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode plugin.json failed: %w", err)
	}

	instructions := agent.Behaviour.SystemPrompt
	if instructions == "" {
		instructions = "# " + bundle.Name + "\n\n" + bundle.Description
	}

	root := filepath.Join(outDir, name)
	if err := os.MkdirAll(filepath.Join(root, ".agents", "harness"), 0o755); err != nil {
		return fmt.Errorf("mkdir failed: %w", err)
	}
	files := map[string][]byte{
		filepath.Join(".agents", "harness", "plugin.json"): manifestJSON,
		"AGENTS.md": []byte(strings.TrimRight(instructions, "\n") + "\n"),
		"README.md": fmt.Appendf(nil, "# %s\n\n%s\n\nPublished from a Collective. Install it with `ynh install <this directory>`. The agent's system prompt is in `AGENTS.md`; where it came from and its ACL contract are in `%s`.\n",
			bundle.Name, bundle.Description, collectiveDataFile),
	}
	if len(bundle.CollectiveAgent) > 0 {
		var data bytes.Buffer
		if err := json.Indent(&data, bundle.CollectiveAgent, "", "  "); err != nil {
			return fmt.Errorf("encode %s failed: %w", collectiveDataFile, err)
		}
		files[collectiveDataFile] = data.Bytes()
	}
	for path, content := range files {
		if err := os.WriteFile(filepath.Join(root, path), content, 0o644); err != nil {
			return fmt.Errorf("write %s failed: %w", path, err)
		}
	}

	fmt.Printf("Wrote bundle to %s/\n", root)
	return nil
}
