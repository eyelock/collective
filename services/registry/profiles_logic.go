package main

import (
	"fmt"
	"strings"
)

const (
	maxSkills     = 50
	maxSkillLen   = 80
	maxContactLen = 500
	maxBioLen     = 4000
)

// validateAvailability bounds the FR8 availability enum.
func validateAvailability(a string) (string, error) {
	switch strings.TrimSpace(a) {
	case "":
		return "unavailable", nil
	case "available", "limited", "unavailable":
		return strings.TrimSpace(a), nil
	default:
		return "", fmt.Errorf("availability must be available|limited|unavailable, got %q", a)
	}
}

// cleanSkills trims, drops blanks + duplicates (case-insensitive), and bounds
// the count + per-skill length. Order is preserved.
func cleanSkills(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if len(s) > maxSkillLen {
			return nil, fmt.Errorf("skill too long (%d > %d)", len(s), maxSkillLen)
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	if len(out) > maxSkills {
		return nil, fmt.Errorf("too many skills (%d > %d)", len(out), maxSkills)
	}
	return out, nil
}

// validateProfile normalises an FR8 profile update, returning cleaned fields.
func validateProfile(availability string, skills []string, contact, bio string) (cleanAvail string, cleanSk []string, cleanContact, cleanBio string, err error) {
	cleanAvail, err = validateAvailability(availability)
	if err != nil {
		return
	}
	cleanSk, err = cleanSkills(skills)
	if err != nil {
		return
	}
	contact = strings.TrimSpace(contact)
	if len(contact) > maxContactLen {
		err = fmt.Errorf("contact too long (%d > %d)", len(contact), maxContactLen)
		return
	}
	bio = strings.TrimSpace(bio)
	if len(bio) > maxBioLen {
		err = fmt.Errorf("bio too long (%d > %d)", len(bio), maxBioLen)
		return
	}
	return cleanAvail, cleanSk, contact, bio, nil
}
