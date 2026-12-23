// Contractor-card pure logic (ADR-0077). A card is a Partner's rolodex entry —
// the FR8 profile material (skills/contact) + the FR6 private annotation. It
// carries no identity, no ACLs; validation only, kept free of HTTP and SQL so
// the branches are unit-testable. Availability is not a card field — see
// ADR-0162 §7 (the FR8 migration seam moved it to the schedule spine, which
// only applies once a card is brought on board and has a real partner id).
package main

import (
	"fmt"
	"strings"
)

const (
	maxCardNameLen       = 200
	maxCardAnnotationLen = 2000
)

// card status values. A card is active until brought on board (converted) or
// archived by the Partner.
const (
	cardStatusActive    = "active"
	cardStatusConverted = "converted"
	cardStatusArchived  = "archived"
)

// cardInput is the validated, normalised shape of a card create/update request.
type cardInput struct {
	Name       string
	Skills     []string
	Contact    string
	Annotation string
}

// validateCard normalises a card's free-form fields (FR6/FR8). Name is required;
// skills reuse the FR8 profile rules; annotation is the FR6 note. Availability
// is not a card field — a card only gains a schedule once brought on board,
// at which point the schedule spine (ADR-0162) is the source of truth.
func validateCard(name string, skills []string, contact, annotation string) (cardInput, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return cardInput{}, fmt.Errorf("card name required")
	}
	if len(name) > maxCardNameLen {
		return cardInput{}, fmt.Errorf("card name too long (%d > %d)", len(name), maxCardNameLen)
	}
	cleanSk, err := cleanSkills(skills)
	if err != nil {
		return cardInput{}, err
	}
	contact = strings.TrimSpace(contact)
	if len(contact) > maxContactLen {
		return cardInput{}, fmt.Errorf("contact too long (%d > %d)", len(contact), maxContactLen)
	}
	annotation = strings.TrimSpace(annotation)
	if len(annotation) > maxCardAnnotationLen {
		return cardInput{}, fmt.Errorf("annotation too long (%d > %d)", len(annotation), maxCardAnnotationLen)
	}
	return cardInput{Name: name, Skills: cleanSk, Contact: contact, Annotation: annotation}, nil
}

// canBringOnBoard guards the bring-on-board crossing: only an active card (not
// already converted/archived) may be turned into an Associate.
func canBringOnBoard(status string) (bool, string) {
	if status != cardStatusActive {
		return false, "card is not active (already brought on board or archived)"
	}
	return true, ""
}
