package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

type fakeIdentityStore map[string]string // username → partners.id

func (f fakeIdentityStore) GetCollective(_ context.Context, slug string) (collectiveRow, error) {
	return collectiveRow{ID: "coll-1", Slug: slug}, nil
}

func (f fakeIdentityStore) ExistingPartner(_ context.Context, _, username string) (*partnerRow, error) {
	id, ok := f[username]
	if !ok {
		return nil, nil
	}
	return &partnerRow{PartnerID: id}, nil
}

func (f fakeIdentityStore) Close() {}

type identityRealm struct {
	users      []kcAccount
	policy     string
	logoutFail bool
	writes     []string // account ids written
	logouts    []string // account ids logged out
}

func (r *identityRealm) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	const users = "/admin/realms/c0/users"
	path := req.URL.Path
	switch {
	case path == "/realms/master/protocol/openid-connect/token":
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "admin-tok"})
	case path == users+"/profile":
		_ = json.NewEncoder(w).Encode(map[string]any{"unmanagedAttributePolicy": r.policy})
	case path == users:
		first, _ := strconv.Atoi(req.URL.Query().Get("first"))
		limit, _ := strconv.Atoi(req.URL.Query().Get("max"))
		end := min(first+limit, len(r.users))
		_ = json.NewEncoder(w).Encode(r.users[min(first, end):end])
	case strings.HasSuffix(path, "/logout"):
		if r.logoutFail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		r.logouts = append(r.logouts, strings.Split(path, "/")[5])
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(path, users+"/"):
		id := strings.TrimPrefix(path, users+"/")
		for i := range r.users {
			if r.users[i].ID != id {
				continue
			}
			if req.Method == http.MethodPut {
				var in kcAccount
				_ = json.NewDecoder(req.Body).Decode(&in)
				r.users[i] = in
				r.writes = append(r.writes, id)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(r.users[i])
			return
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func account(id, username string, partnerID ...string) kcAccount {
	a := kcAccount{ID: id, Username: username}
	if len(partnerID) > 0 {
		a.Attributes = map[string][]string{"partner_id": partnerID, "partner_role": {"partner"}}
	}
	return a
}

func checkIdentities(t *testing.T, realm *identityRealm, st identityStore, args ...string) error {
	t.Helper()
	srv := httptest.NewServer(realm)
	t.Cleanup(srv.Close)
	t.Setenv("KEYCLOAK_ADMIN_PASSWORD", "pw")
	prev := openIdentityStore
	openIdentityStore = func(context.Context, string) (identityStore, error) { return st, nil }
	t.Cleanup(func() { openIdentityStore = prev })
	return runCheckIdentities(context.Background(), append([]string{"--keycloak-base", srv.URL, "--realm", "c0"}, args...))
}

func TestCheckIdentities(t *testing.T) {
	// mara is provisioned (attribute), boris is invited (none, row id = account id).
	st := fakeIdentityStore{"mara": "p-mara", "victor": "p-victor", "boris": "kc-boris"}
	clean := func() []kcAccount {
		return []kcAccount{account("kc-mara", "mara", "p-mara"), account("kc-victor", "victor", "p-victor"), account("kc-boris", "boris")}
	}
	cases := []struct {
		name     string
		users    []kcAccount
		findings int
		fixed    []string // accounts --repair writes and logs out
		left     bool     // a difference remains after --repair
	}{
		{name: "clean realm", users: clean()},
		{name: "altered attribute", users: append(clean()[1:], account("kc-mara", "mara", "p-victor")), findings: 1, fixed: []string{"kc-mara"}},
		{name: "invited account given an attribute", users: append(clean()[:2], account("kc-boris", "boris", "p-victor")), findings: 1, fixed: []string{"kc-boris"}},
		{name: "a second value", users: append(clean()[1:], account("kc-mara", "mara", "p-mara", "p-victor")), findings: 1, fixed: []string{"kc-mara"}},
		{name: "no partners row", users: append(clean(), account("kc-ghost", "ghost", "p-victor")), findings: 1, left: true},
	}
	for _, c := range cases {
		t.Run(c.name+"/report only", func(t *testing.T) {
			realm := &identityRealm{users: c.users, policy: "ADMIN_EDIT"}
			err := checkIdentities(t, realm, st)
			if c.findings == 0 && err != nil {
				t.Fatalf("clean realm: %v", err)
			}
			if c.findings > 0 && (err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d difference(s) found", c.findings))) {
				t.Fatalf("err = %v, want %d difference(s)", err, c.findings)
			}
			if len(realm.writes)+len(realm.logouts) != 0 {
				t.Fatalf("report changed the realm: writes %v, logouts %v", realm.writes, realm.logouts)
			}
		})
		t.Run(c.name+"/repair", func(t *testing.T) {
			realm := &identityRealm{users: c.users, policy: "ADMIN_EDIT"}
			err := checkIdentities(t, realm, st, "--repair")
			if (err != nil) != c.left {
				t.Fatalf("err = %v, want one: %v", err, c.left)
			}
			if fmt.Sprint(realm.writes) != fmt.Sprint(c.fixed) || fmt.Sprint(realm.logouts) != fmt.Sprint(c.fixed) {
				t.Fatalf("writes %v, logouts %v, want %v", realm.writes, realm.logouts, c.fixed)
			}
			for _, u := range realm.users {
				if want, ok := st[u.Username]; ok && u.effectivePartnerID() != want {
					t.Errorf("%s: partner_id = %s, want %s", u.Username, u.effectivePartnerID(), want)
				}
				if u.Attributes != nil && u.Attributes["partner_role"] == nil {
					t.Errorf("%s: repair dropped another attribute", u.Username)
				}
			}
		})
	}
}

func TestCheckIdentities_ReadsEveryPage(t *testing.T) {
	st := fakeIdentityStore{}
	realm := &identityRealm{policy: "ADMIN_EDIT"}
	for i := range 2*userPageSize + 1 {
		name := fmt.Sprintf("u%d", i)
		st[name] = "p-" + name
		realm.users = append(realm.users, account("kc-"+name, name, "p-"+name))
	}
	last := &realm.users[len(realm.users)-1]
	last.Attributes["partner_id"] = []string{"p-u0"}
	if err := checkIdentities(t, realm, st, "--repair"); err != nil {
		t.Fatal(err)
	}
	if len(realm.writes) != 1 || realm.writes[0] != last.ID {
		t.Fatalf("writes = %v, want the account on the last page", realm.writes)
	}
}

func TestCheckIdentities_PolicyNotSet(t *testing.T) {
	st := fakeIdentityStore{"mara": "p-mara"}
	realm := &identityRealm{policy: "ENABLED", users: []kcAccount{account("kc-mara", "mara", "p-mara")}}
	if err := checkIdentities(t, realm, st); err == nil {
		t.Fatal("a realm on ENABLED passed")
	}
	realm.users[0].Attributes["partner_id"] = []string{"p-other"}
	if err := checkIdentities(t, realm, st, "--repair"); err == nil || len(realm.writes) != 0 {
		t.Fatalf("repair on ENABLED: err = %v, writes = %v", err, realm.writes)
	}
}

func TestCheckIdentities_Failures(t *testing.T) {
	users := func() []kcAccount { return []kcAccount{account("kc-mara", "mara", "p-other")} }
	st := fakeIdentityStore{"mara": "p-mara"}

	err := checkIdentities(t, &identityRealm{policy: "ADMIN_EDIT", users: users(), logoutFail: true}, st, "--repair")
	if err == nil || !strings.Contains(err.Error(), "NOT ended") {
		t.Fatalf("logout failure: %v", err)
	}
	if err := checkIdentities(t, &identityRealm{policy: "ADMIN_EDIT"}, failingIdentityStore{st}); err == nil {
		t.Fatal("an unknown collective passed")
	}
	if err := checkIdentities(t, &identityRealm{}, st, "--realm", " "); err == nil {
		t.Fatal("an empty realm passed")
	}
}

type failingIdentityStore struct{ fakeIdentityStore }

func (failingIdentityStore) GetCollective(context.Context, string) (collectiveRow, error) {
	return collectiveRow{}, errors.New("no rows")
}
