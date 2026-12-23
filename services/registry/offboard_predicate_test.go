package main

import (
	"testing"
	"time"
)

func TestIsDeactivated(t *testing.T) {
	if isDeactivated(nil) {
		t.Fatal("nil deactivated_at must be active")
	}
	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if !isDeactivated(&ts) {
		t.Fatal("a set deactivated_at must be deactivated")
	}
}

func TestFilterDeactivated(t *testing.T) {
	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	type row struct {
		name    string
		frozenA *time.Time
	}
	rows := []row{
		{"active-1", nil},
		{"frozen", &ts},
		{"active-2", nil},
	}
	deact := func(r row) *time.Time { return r.frozenA }

	// keepAll (admin) — nothing is stripped, order preserved.
	all := filterDeactivated(rows, deact, true)
	if len(all) != 3 {
		t.Fatalf("keepAll must return every row, got %d", len(all))
	}

	// non-admin — the frozen row is stripped, actives kept in order.
	visible := filterDeactivated(rows, deact, false)
	if len(visible) != 2 {
		t.Fatalf("non-admin must see 2 active rows, got %d", len(visible))
	}
	for _, r := range visible {
		if r.frozenA != nil {
			t.Fatalf("frozen row %q leaked to a non-admin caller", r.name)
		}
	}

	// empty input is safe.
	if got := filterDeactivated([]row{}, deact, false); len(got) != 0 {
		t.Fatalf("empty input must yield empty output, got %d", len(got))
	}
}
