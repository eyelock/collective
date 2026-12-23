package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderERD(t *testing.T) {
	cols := map[string][]erdColumn{
		"agents": {
			{name: "id", dataType: "uuid", isPK: true},
			{name: "collective_id", dataType: "uuid", isFK: true},
			{name: "name", dataType: "text"},
			{name: "description", dataType: "text", nullable: true},
			{name: "plugin_id", dataType: "uuid", isFK: true, nullable: true},
		},
		"partners": {
			{name: "id", dataType: "uuid", isPK: true},
			{name: "username", dataType: "text", isUK: true},
		},
	}
	tables := []string{"agents", "partners"}
	fks := []erdFK{
		{child: "agents", parent: "partners", cols: "collective_id,owner_partner"},
		{child: "agents", parent: "collectives", cols: "collective_id"}, // anchor — must be skipped
	}

	var buf bytes.Buffer
	if err := renderERD(&buf, cols, tables, fks); err != nil {
		t.Fatalf("renderERD: %v", err)
	}
	out := buf.String()

	want := []string{
		"erDiagram",
		`PARTNERS ||--o{ AGENTS : "owner_partner"`, // collective_id stripped from composite label
		"AGENTS {",
		"uuid id PK",
		"uuid collective_id FK",
		`text description "nullable"`,
		`uuid plugin_id FK "nullable"`, // nullable + FK marker together
		"PARTNERS {",
		"text username UK",
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("renderERD output missing %q\n--- got ---\n%s", w, out)
		}
	}

	// Anchor FK to collectives must NOT produce a relationship line.
	if strings.Contains(out, "COLLECTIVES ||--o{") {
		t.Errorf("anchor FK to collectives should be omitted:\n%s", out)
	}
}

func TestErdFKLabel(t *testing.T) {
	cases := map[string]string{
		"collective_id,owner_partner": "owner_partner", // strip collective_id from composite
		"collective_id,agent_id":      "agent_id",
		"role_id":                     "role_id",       // single column kept as-is
		"collective_id":               "collective_id", // sole column kept even if it's collective_id
	}
	for in, want := range cases {
		if got := erdFKLabel(in); got != want {
			t.Errorf("erdFKLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErdMermaidType(t *testing.T) {
	cases := []struct {
		dataType, udt, want string
	}{
		{"timestamp with time zone", "", "timestamptz"},
		{"timestamp without time zone", "", "timestamp"},
		{"character varying", "", "varchar"},
		{"double precision", "", "float8"},
		{"USER-DEFINED", "ticket_status", "ticket_status"},
		{"ARRAY", "_text", "text[]"},
		{"uuid", "", "uuid"},
		{"jsonb", "", "jsonb"},
	}
	for _, c := range cases {
		if got := erdMermaidType(c.dataType, c.udt); got != c.want {
			t.Errorf("erdMermaidType(%q, %q) = %q, want %q", c.dataType, c.udt, got, c.want)
		}
	}
}
