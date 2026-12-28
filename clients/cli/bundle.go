// bundle.go — NFR12 bundle verification CLI verb.
//
//	collective bundle verify <agent-id>
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func cmdBundle(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: collective bundle verify <agent-id>")
	}
	switch args[0] {
	case "verify":
		return cmdBundleVerify(args[1:])
	default:
		return fmt.Errorf("unknown bundle subcommand %q — try: verify", args[0])
	}
}

func cmdBundleVerify(args []string) error {
	fs := flag.NewFlagSet("bundle verify", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: collective bundle verify <agent-id>")
	}
	agentID := fs.Arg(0)
	base := registryURL()

	// The signature covers what this caller is given, so fetch signed in.
	_, cid, err := cliIdentity()
	if err != nil {
		return fmt.Errorf("not logged in — run: collective login: %w", err)
	}
	token, err := loadToken()
	if err != nil {
		return err
	}

	// 1. Fetch the bundle.
	bundleURL := base + "/v1/agents/" + url.PathEscape(agentID) + "/bundle?collective_id=" + url.QueryEscape(cid)
	bundleResp, err := getWithToken(bundleURL, token)
	if err != nil {
		return fmt.Errorf("fetch bundle: %w", err)
	}
	defer func() { _ = bundleResp.Body.Close() }()
	if bundleResp.StatusCode != http.StatusOK {
		return fmt.Errorf("bundle fetch returned %d (agent not published?)", bundleResp.StatusCode)
	}
	bundleBody, err := io.ReadAll(bundleResp.Body)
	if err != nil {
		return fmt.Errorf("read bundle: %w", err)
	}

	// 2. Extract signature header.
	sigB64 := bundleResp.Header.Get("X-Collective-Signature")
	if sigB64 == "" {
		fmt.Println("UNSIGNED — this registry does not sign bundles (COLLECTIVE_SIGNING_PRIVATE_KEY not configured)")
		return nil
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return fmt.Errorf("decode signature header: %w", err)
	}

	// 3. Fetch the collective's Ed25519 public signing key.
	keyResp, err := http.Get(base + "/git/.well-known/signing-key")
	if err != nil {
		return fmt.Errorf("fetch signing key: %w", err)
	}
	defer func() { _ = keyResp.Body.Close() }()
	if keyResp.StatusCode != http.StatusOK {
		return fmt.Errorf("signing key endpoint returned %d", keyResp.StatusCode)
	}
	keyB64, err := io.ReadAll(keyResp.Body)
	if err != nil {
		return fmt.Errorf("read signing key: %w", err)
	}
	pubKeyBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(keyB64)))
	if err != nil {
		return fmt.Errorf("decode signing key: %w", err)
	}
	if len(pubKeyBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("signing key wrong size: %d bytes (want %d)", len(pubKeyBytes), ed25519.PublicKeySize)
	}

	// 4. Verify.
	if !ed25519.Verify(ed25519.PublicKey(pubKeyBytes), bundleBody, sig) {
		return fmt.Errorf("INVALID — signature does not match bundle body")
	}
	fmt.Printf("OK — bundle for agent %s verified against collective signing key\n", agentID)
	return nil
}
