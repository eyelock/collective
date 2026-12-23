package auth

import (
	"context"
	"errors"
	"testing"
)

type fakeRow struct {
	active bool
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err == nil {
		*(dest[0].(*bool)) = r.active
	}
	return r.err
}

func TestSQLMemberLookupAdmit(t *testing.T) {
	const id = "a0000000-0000-0000-0000-000000000001"
	cases := []struct {
		name    string
		partner string
		row     fakeRow
		status  int
	}{
		{"active", id, fakeRow{active: true}, 0},
		{"deactivated or no row", id, fakeRow{}, 401},
		{"not a uuid", "nobody", fakeRow{active: true}, 401},
		{"lookup failed", id, fakeRow{err: errors.New("down")}, 503},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lookup := SQLMemberLookup(func(context.Context, string, ...any) fakeRow { return c.row })
			if status, _, _ := lookup.Admit(context.Background(), c.partner, "c0"); status != c.status {
				t.Fatalf("status = %d, want %d", status, c.status)
			}
		})
	}
	if status, _, _ := MemberLookup(nil).Admit(context.Background(), id, "c0"); status != 503 {
		t.Fatalf("nil lookup status = %d, want 503", status)
	}
}
