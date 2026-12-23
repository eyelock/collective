package dateparam

import "testing"

func TestParseSince(t *testing.T) {
	cases := []struct {
		in      string
		wantErr bool
	}{
		{"2026-07-12", false},
		{"2026-07-12T00:00:00Z", false},
		{"notadate", true},
	}
	for _, c := range cases {
		_, err := ParseSince(c.in)
		if (err != nil) != c.wantErr {
			t.Errorf("ParseSince(%q) err = %v, wantErr %v", c.in, err, c.wantErr)
		}
	}
}
