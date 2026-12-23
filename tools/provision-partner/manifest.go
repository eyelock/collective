package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Manifest is the declared set of collectives a box should have (ADR-0112). It
// lives in SSM as COLLECTIVES_MANIFEST and is applied convergently by `converge`
// on every deploy: each collective is birthed, its realm hardened, and its first
// owner ensured — all idempotent, so a present collective/owner is skipped and a
// missing one is created. Declarative source for tenants, the same way
// render-config.sh is declarative source for config (#241).
type Manifest struct {
	Collectives []CollectiveSpec `json:"collectives"`
}

// CollectiveSpec is one declared tenant. Hostname is optional (converge derives
// <slug>.<INSTALLATION_DOMAIN> when omitted); Owner is optional (a collective can
// be birthed + hardened without its first owner yet); Seed opts a collective into
// the demo seed (c0 only — never a real collective).
type CollectiveSpec struct {
	Slug     string     `json:"slug"`
	Name     string     `json:"name"`
	Hostname string     `json:"hostname"`
	Owner    *OwnerSpec `json:"owner,omitempty"`
	Seed     bool       `json:"seed,omitempty"`
}

// OwnerSpec is the first owner of a collective — identity only. The password is
// NOT here: it lives in SSM as OWNER_<SLUG>_PASSWORD (provision.sh ensures it),
// so the manifest carries no secrets.
type OwnerSpec struct {
	Username    string `json:"username"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
}

// parseManifest decodes + validates the manifest JSON. Strict (unknown fields
// rejected) so a typo'd key fails loud rather than being silently ignored.
func parseManifest(data []byte) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("parse COLLECTIVES_MANIFEST: %w", err)
	}
	if len(m.Collectives) == 0 {
		return Manifest{}, fmt.Errorf("manifest declares no collectives")
	}

	seen := make(map[string]bool, len(m.Collectives))
	for i := range m.Collectives {
		c := &m.Collectives[i]
		c.Slug = strings.TrimSpace(c.Slug)
		c.Name = strings.TrimSpace(c.Name)
		c.Hostname = strings.TrimSpace(c.Hostname)

		if c.Slug == "" {
			return Manifest{}, fmt.Errorf("collective[%d]: slug is required", i)
		}
		if !slugRe.MatchString(c.Slug) {
			return Manifest{}, fmt.Errorf("collective %q: slug must be lowercase alphanumeric with hyphens", c.Slug)
		}
		if seen[c.Slug] {
			return Manifest{}, fmt.Errorf("collective %q: duplicate slug", c.Slug)
		}
		seen[c.Slug] = true
		if c.Name == "" {
			return Manifest{}, fmt.Errorf("collective %q: name is required", c.Slug)
		}
		// Hostname is optional: when omitted, converge derives <slug>.<INSTALLATION_DOMAIN>
		// (resolveHostname), so a manifest can declare slugs only and stay portable.
		if c.Owner != nil {
			c.Owner.Username = strings.TrimSpace(c.Owner.Username)
			c.Owner.Email = strings.TrimSpace(c.Owner.Email)
			c.Owner.DisplayName = strings.TrimSpace(c.Owner.DisplayName)
			if c.Owner.Username == "" || c.Owner.Email == "" {
				return Manifest{}, fmt.Errorf("collective %q: owner needs username + email", c.Slug)
			}
		}
	}
	return m, nil
}
