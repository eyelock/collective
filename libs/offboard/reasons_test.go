package offboard

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestValidDeactivationReason(t *testing.T) {
	for _, r := range deactivationReasons {
		if !ValidDeactivationReason(r) {
			t.Errorf("%q refused", r)
		}
	}
	for _, r := range []string{"", "holiday", "Other", " other"} {
		if ValidDeactivationReason(r) {
			t.Errorf("%q accepted", r)
		}
	}
}

// The list is a copy of a database type, so it must not drift from the migrations.
func TestDeactivationReasonsMatchTheDatabaseType(t *testing.T) {
	files, err := filepath.Glob("../../tools/migrate/migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found: %v", err)
	}
	create := regexp.MustCompile(`CREATE TYPE member_deactivation_reason AS ENUM \(([^)]*)\)`)
	var inDB []string
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(sql), "ALTER TYPE member_deactivation_reason") {
			t.Fatalf("%s alters the type: update the list and this test", f)
		}
		if m := create.FindStringSubmatch(string(sql)); m != nil {
			for _, v := range regexp.MustCompile(`'([^']*)'`).FindAllStringSubmatch(m[1], -1) {
				inDB = append(inDB, v[1])
			}
		}
	}
	if !slices.Equal(inDB, deactivationReasons) {
		t.Errorf("database has %v, code has %v", inDB, deactivationReasons)
	}
}
