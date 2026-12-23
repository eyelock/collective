package main

import (
	"reflect"
	"testing"
)

func TestValidateUsername(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"ok simple", "priya", false},
		{"ok with digits and dashes", "fresh-knight-7", false},
		{"ok underscore", "alex_qs", false},
		{"empty", "", true},
		{"spaces", "Bad Name", true},
		{"uppercase", "Priya", true},
		{"too long", string(make([]byte, 65)), true},
		// ADR-0134: the reserved collective-workspace slug is not a valid username.
		{"reserved collective slug", reservedCollectiveSlug, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateUsername(c.in)
			if (err != nil) != c.wantErr {
				t.Fatalf("validateUsername(%q) err=%v, wantErr=%v", c.in, err, c.wantErr)
			}
		})
	}
}

func TestSplitDisplayName(t *testing.T) {
	cases := []struct {
		name          string
		display, user string
		wantFirst     string
		wantLast      string
	}{
		{"two tokens", "Priya Nadkarni", "priya", "Priya", "Nadkarni"},
		{"three tokens", "Alex Q Smith", "alex", "Alex Q", "Smith"},
		{"single token gets placeholder surname", "Priya", "priya", "Priya", "Partner"},
		{"empty falls back to username", "", "priya", "priya", "Partner"},
		{"whitespace only", "   ", "noor", "noor", "Partner"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			first, last := splitDisplayName(c.display, c.user)
			if first != c.wantFirst || last != c.wantLast {
				t.Fatalf("splitDisplayName(%q,%q) = (%q,%q), want (%q,%q)",
					c.display, c.user, first, last, c.wantFirst, c.wantLast)
			}
			// The whole point: lastName is never empty (the priya failure).
			if last == "" {
				t.Fatalf("lastName must never be empty")
			}
		})
	}
}

func TestPartnerAttributes(t *testing.T) {
	got := partnerAttributes("pid-123", "c0")
	want := map[string][]string{
		"partner_id":    {"pid-123"},
		"partner_role":  {"partner"},
		"collective_id": {"c0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("partnerAttributes = %v, want %v", got, want)
	}
	// All three keys must be present — a missing one is a phantom user.
	for _, k := range []string{"partner_id", "partner_role", "collective_id"} {
		if v, ok := got[k]; !ok || len(v) != 1 || v[0] == "" {
			t.Fatalf("attribute %q missing or empty: %v", k, got[k])
		}
	}
}

func TestActivationLink(t *testing.T) {
	cases := []struct {
		base, token, want string
	}{
		{"http://localhost:7500", "abc", "http://localhost:7500/public?invite=abc"},
		{"http://localhost:7500/", "abc", "http://localhost:7500/public?invite=abc"},
		{"https://collective.example", "tok-123", "https://collective.example/public?invite=tok-123"},
	}
	for _, c := range cases {
		if got := activationLink(c.base, c.token); got != c.want {
			t.Fatalf("activationLink(%q,%q) = %q, want %q", c.base, c.token, got, c.want)
		}
	}
}

func TestValidateBringOnBoardArgs(t *testing.T) {
	cases := []struct {
		name           string
		cardID, cardNm string
		wantErr        bool
	}{
		{"id only", "card-1", "", false},
		{"name only", "", "Dev the florist", false},
		{"both", "card-1", "Dev", true},
		{"neither", "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := validateBringOnBoardArgs(c.cardID, c.cardNm); (err != nil) != c.wantErr {
				t.Fatalf("validateBringOnBoardArgs(%q,%q) err=%v wantErr=%v", c.cardID, c.cardNm, err, c.wantErr)
			}
		})
	}
}

func TestSplitCSV(t *testing.T) {
	got := splitCSV(" floristry, , styling ,")
	want := []string{"floristry", "styling"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("splitCSV = %v, want %v", got, want)
	}
	if splitCSV("") != nil {
		t.Fatalf("splitCSV(\"\") should be nil")
	}
}
