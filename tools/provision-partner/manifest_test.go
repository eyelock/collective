package main

import "testing"

func TestParseManifest_HappyPath(t *testing.T) {
	in := []byte(`{
	  "collectives": [
	    {"slug":"c0","name":"Demo","hostname":"c0.collectives.eyelock.net",
	     "owner":{"username":"kai","email":"kai@example.com","display_name":"Kai"},"seed":true},
	    {"slug":"c1","name":"Collective One","hostname":"c1.collectives.eyelock.net",
	     "owner":{"username":"dana","email":"dana@example.test","display_name":"Dana"}}
	  ]
	}`)
	m, err := parseManifest(in)
	if err != nil {
		t.Fatalf("parseManifest: %v", err)
	}
	if len(m.Collectives) != 2 {
		t.Fatalf("want 2 collectives, got %d", len(m.Collectives))
	}
	c0 := m.Collectives[0]
	if c0.Slug != "c0" || c0.Name != "Demo" || c0.Hostname != "c0.collectives.eyelock.net" {
		t.Fatalf("c0 fields wrong: %+v", c0)
	}
	if !c0.Seed {
		t.Fatalf("c0 should be seed:true")
	}
	if c0.Owner == nil || c0.Owner.Username != "kai" || c0.Owner.Email != "kai@example.com" {
		t.Fatalf("c0 owner wrong: %+v", c0.Owner)
	}
	if m.Collectives[1].Seed {
		t.Fatalf("c1 should default seed:false")
	}
}

func TestParseManifest_OwnerOptional(t *testing.T) {
	m, err := parseManifest([]byte(`{"collectives":[{"slug":"c2","name":"Two","hostname":"c2.x.net"}]}`))
	if err != nil {
		t.Fatalf("parseManifest: %v", err)
	}
	if m.Collectives[0].Owner != nil {
		t.Fatalf("owner should be nil when omitted")
	}
}

func TestParseManifest_HostnameOptional(t *testing.T) {
	// Hostname may be omitted — converge derives <slug>.<INSTALLATION_DOMAIN>.
	m, err := parseManifest([]byte(`{"collectives":[{"slug":"c3","name":"Three"}]}`))
	if err != nil {
		t.Fatalf("parseManifest: %v", err)
	}
	if m.Collectives[0].Hostname != "" {
		t.Fatalf("hostname should be empty when omitted, got %q", m.Collectives[0].Hostname)
	}
}

func TestParseManifest_Errors(t *testing.T) {
	cases := map[string]string{
		"invalid json":      `{`,
		"unknown field":     `{"collectives":[{"slug":"c1","name":"n","hostname":"h","bogus":1}]}`,
		"no collectives":    `{"collectives":[]}`,
		"missing slug":      `{"collectives":[{"name":"n","hostname":"h"}]}`,
		"bad slug":          `{"collectives":[{"slug":"C1 Bad","name":"n","hostname":"h"}]}`,
		"missing name":      `{"collectives":[{"slug":"c1","hostname":"h"}]}`,
		"duplicate slug":    `{"collectives":[{"slug":"c1","name":"n","hostname":"h"},{"slug":"c1","name":"m","hostname":"i"}]}`,
		"owner no username": `{"collectives":[{"slug":"c1","name":"n","hostname":"h","owner":{"email":"e@x.net"}}]}`,
		"owner no email":    `{"collectives":[{"slug":"c1","name":"n","hostname":"h","owner":{"username":"u"}}]}`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseManifest([]byte(in)); err == nil {
				t.Fatalf("expected an error for %q, got nil", name)
			}
		})
	}
}
