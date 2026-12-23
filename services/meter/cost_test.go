package main

import (
	"testing"
	"time"
)

func TestSummariseCost(t *testing.T) {
	t.Run("sums calls and cost, carries currency", func(t *testing.T) {
		out := summariseCost([]vendorModelCost{
			{Vendor: "anthropic", Model: "claude-sonnet-4-6", Calls: 2, Cost: 0.02, Currency: "USD"},
			{Vendor: "anthropic", Model: "claude-haiku-4-5", Calls: 5, Cost: 0.001, Currency: "USD"},
		})
		if out.TotalCalls != 7 {
			t.Errorf("TotalCalls = %d, want 7", out.TotalCalls)
		}
		if !approx(out.TotalCost, 0.021) {
			t.Errorf("TotalCost = %v, want 0.021", out.TotalCost)
		}
		if out.Currency != "USD" {
			t.Errorf("Currency = %q, want USD", out.Currency)
		}
		if len(out.ByVendorModel) != 2 {
			t.Errorf("rows should pass through, got %d", len(out.ByVendorModel))
		}
	})

	t.Run("empty is safe and defaults to USD", func(t *testing.T) {
		out := summariseCost(nil)
		if out.TotalCalls != 0 || out.TotalCost != 0 {
			t.Errorf("empty rollup not zero: %+v", out)
		}
		if out.Currency != "USD" {
			t.Errorf("default currency = %q, want USD", out.Currency)
		}
	})
}

func TestParseSince(t *testing.T) {
	if got := parseSince(""); !got.IsZero() {
		t.Errorf("empty should be zero time, got %v", got)
	}
	if got := parseSince("not-a-date"); !got.IsZero() {
		t.Errorf("malformed should be zero time, got %v", got)
	}
	got := parseSince("2026-06-01")
	if got.IsZero() || got.Year() != 2026 || got.Month() != time.June || got.Day() != 1 {
		t.Errorf("parseSince(2026-06-01) = %v", got)
	}
}
