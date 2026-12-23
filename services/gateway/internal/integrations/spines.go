// spines.go — the credential→spine capability model (ADR-0180).
// A credential's `kind` names the external system it authenticates to;
// `enabled_spines` is the user-narrowed subset of what that kind CAN back
// (spinesForKind is the ceiling — a fine-grained token may carry fewer grants
// than its kind theoretically allows, so the row records what was actually
// granted, never what's merely possible).
package integrations

import (
	"errors"
	"sort"
)

var (
	errUnknownKind    = errors.New("unknown credential kind")
	errUnknownSpine   = errors.New("unknown spine")
	errSpineNotInKind = errors.New("spine not available for this credential kind")
)

// Spine names the four spine domains a credential's grants may back.
const (
	spineDiscuss  = "discuss"
	spineTasks    = "tasks"
	spineStore    = "store"
	spineSchedule = "schedule"
)

// allSpines mirrors the DB CHECK on integrations.enabled_spines.
var allSpines = map[string]bool{
	spineDiscuss:  true,
	spineTasks:    true,
	spineStore:    true,
	spineSchedule: true,
}

// spinesForKind is the authoritative ceiling of which spines a credential
// kind can EVER back. email is a notification carrier, not spine-backing;
// anthropic/openai are BYOK LLM keys (ADR-0119) — neither has a spine.
var spinesForKind = map[string][]string{
	"slack":     {spineDiscuss},
	"github":    {spineDiscuss, spineTasks, spineStore},
	"jira":      {spineTasks},
	"s3":        {spineStore},
	"ical":      {spineSchedule},
	"caldav":    {spineSchedule},
	"email":     {},
	"anthropic": {},
	"openai":    {},
}

// spineAdapterType maps (kind, spine) onto the legacy adapter_type that
// actually dispatches the probe/container-list/inbound-secret logic for that
// pairing — the bridge that lets /validate (ADR-0180 S2) reuse every
// existing adapter-type-keyed code path per spine instead of per row.
var spineAdapterType = map[string]map[string]string{
	"github": {
		spineDiscuss: "github-discussions",
		spineTasks:   "github-issues",
		spineStore:   "github-repo",
	},
	"slack":  {spineDiscuss: "slack"},
	"jira":   {spineTasks: "jira"},
	"s3":     {spineStore: "s3"},
	"ical":   {spineSchedule: "ical"},
	"caldav": {spineSchedule: "caldav"},
}

// AdapterTypeForSpine returns the legacy adapter_type that dispatches the
// given (kind, spine) pairing's probe. ok is false when the kind has no
// adapter registered for that spine (shouldn't happen for a row that passed
// validateEnabledSpines, but callers must not assume it can't). Exported —
// package main's containers_integrations_adapter.go (containers moved in
// slice 3) calls this directly.
func AdapterTypeForSpine(kind, spine string) (adapterType string, ok bool) {
	m, found := spineAdapterType[kind]
	if !found {
		return "", false
	}
	at, found := m[spine]
	return at, found
}

// representativeAdapterType picks one legacy adapter_type to dispatch a
// spine-agnostic probe (the legacy /test endpoint) for a credential: the
// first enabled spine's adapter when one exists, otherwise kind itself — true
// for every kind without a spine ceiling (email, anthropic, openai) and every
// kind whose spines share one adapter type 1:1 (slack, jira, s3, ical, caldav).
func representativeAdapterType(kind string, enabledSpines []string) string {
	for _, spine := range enabledSpines {
		if at, ok := AdapterTypeForSpine(kind, spine); ok {
			return at
		}
	}
	return kind
}

// validateEnabledSpines checks that every requested spine is both a real
// spine and within the kind's ceiling, and returns a deduped, sorted copy —
// callers store the return value, never the raw request slice.
func validateEnabledSpines(kind string, requested []string) ([]string, error) {
	ceiling, knownKind := spinesForKind[kind]
	if !knownKind {
		return nil, errUnknownKind
	}
	allowed := make(map[string]bool, len(ceiling))
	for _, s := range ceiling {
		allowed[s] = true
	}
	seen := make(map[string]bool, len(requested))
	for _, s := range requested {
		if !allSpines[s] {
			return nil, errUnknownSpine
		}
		if !allowed[s] {
			return nil, errSpineNotInKind
		}
		seen[s] = true
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}
