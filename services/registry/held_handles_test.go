package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

const heldID = "11111111-2222-4333-8444-555555555555"

func TestHandleListHeldHandles(t *testing.T) {
	get := func(allowed bool, ch *fakeChannelStore) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		adminServer(allowed, &fakeACLStore{}, ch).handleListHeldHandles(rec,
			req(http.MethodGet, "/v1/admin/external-identities", "", nil))
		return rec
	}

	if rec := get(false, &fakeChannelStore{}); rec.Code != http.StatusForbidden {
		t.Errorf("not an admin: %d, want 403", rec.Code)
	}
	rec := get(true, &fakeChannelStore{
		held:     []HeldHandle{{ID: heldID, Username: "kai", Adapter: "slack", Address: "U1"}},
		released: []ReleasedHandle{{ID: "r", Adapter: "github", Address: "octo", Reason: "released", ReleasedBy: "ada"}},
	})
	var got struct {
		Held     []HeldHandle     `json:"held"`
		Released []ReleasedHandle `json:"released"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("admin: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if len(got.Held) != 1 || got.Held[0].Username != "kai" || len(got.Released) != 1 || got.Released[0].ReleasedBy != "ada" {
		t.Errorf("body = %s", rec.Body)
	}
	for name, ch := range map[string]*fakeChannelStore{
		"held":     {heldErr: errors.New("db down")},
		"released": {releasedErr: errors.New("db down")},
	} {
		if rec := get(true, ch); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s query fails: %d, want 500", name, rec.Code)
		}
	}
}

func TestHandleReleaseHandle(t *testing.T) {
	for _, c := range []struct {
		name    string
		allowed bool
		id      string
		err     error
		status  int
		calls   int
	}{
		{"released", true, heldID, nil, http.StatusOK, 1},
		{"not an admin", false, heldID, nil, http.StatusForbidden, 0},
		{"not held here", true, heldID, errHandleNotFound, http.StatusNotFound, 1},
		{"not an id", true, "nonsense", nil, http.StatusNotFound, 0},
		{"member is active", true, heldID, errHandleHolderActive, http.StatusConflict, 1},
		{"store fails", true, heldID, errors.New("db down"), http.StatusInternalServerError, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			ch := &fakeChannelStore{releaseErr: c.err}
			rec := httptest.NewRecorder()
			adminServer(c.allowed, &fakeACLStore{}, ch).handleReleaseHandle(rec,
				req(http.MethodPost, "/v1/admin/external-identities/"+c.id+"/release", "", map[string]string{"id": c.id}))
			if rec.Code != c.status {
				t.Errorf("status = %d, want %d: %s", rec.Code, c.status, rec.Body)
			}
			if len(ch.releasedBy) != c.calls {
				t.Fatalf("store called %d times, want %d", len(ch.releasedBy), c.calls)
			}
			if c.calls == 1 && ch.releasedBy[0] != heldID+" c-uuid "+vCaller {
				t.Errorf("released as %q, want this collective and the caller", ch.releasedBy[0])
			}
		})
	}
}
