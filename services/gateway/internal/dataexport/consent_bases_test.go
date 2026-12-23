package dataexport

import (
	"os"
	"strings"
	"testing"
)

// The export describes the training preference in the guide's words.
func TestConsentBasesTrainingMatchesComplianceGuide(t *testing.T) {
	guide, err := os.ReadFile("../../../../docs/guides/compliance.md")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range consentBases(map[string]bool{"training": false}) {
		if b.Basis != "training" {
			continue
		}
		found = true
		if !strings.Contains(string(guide), "| **training** | "+b.Description+" |") {
			t.Errorf("training description %q is not the compliance guide's wording", b.Description)
		}
		if b.Granted {
			t.Error("training granted = true, want the recorded preference false")
		}
	}
	if !found {
		t.Fatal("no training basis in the export")
	}
}
