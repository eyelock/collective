package main

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// The notifications table is table-layout:fixed and its title column has no
// width, so it gets what the others leave of the table. Without a min-width
// above their total that is nothing on a narrow screen (#303).
func TestNotificationsTableLeavesRoomForTheTitle(t *testing.T) {
	css, err := os.ReadFile("static/collective.css")
	if err != nil {
		t.Fatal(err)
	}
	rem := func(pattern string) float64 {
		t.Helper()
		m := regexp.MustCompile(pattern).FindSubmatch(css)
		if m == nil {
			t.Fatalf("collective.css: no match for %s", pattern)
		}
		v, err := strconv.ParseFloat(string(m[1]), 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	width := func(selector string) float64 {
		t.Helper()
		return rem(`(?m)^` + regexp.QuoteMeta(selector) + ` \{\s*width: ([0-9.]+)rem;`)
	}
	fixed := width(".col-notif-col-check") + width(".col-notif-col-type") +
		width(".col-notif-col-from") + 2*width(".col-notif-col-seen") + // created and seen share a rule
		width(".col-notif-col-action")
	minWidth := rem(`(?m)^\.col-notif-table \{[^}]*min-width: ([0-9.]+)rem;`)

	if title := minWidth - fixed; title < 9 {
		t.Errorf("title column can shrink to %grem, want at least 9rem", title)
	}
	// The table's box is 982px (61.375rem) at a 1280px window with the sidebar.
	if minWidth > 61 {
		t.Errorf("min-width %grem scrolls the table at 1280px, want at most 61rem", minWidth)
	}
}
