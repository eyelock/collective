package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skills"
)

// A save that names a revision goes through only at that revision.
func TestHandleUpdateSkill_Revision(t *testing.T) {
	wsUUID := validWsUUID()
	ks := &testKeyStore{key: make([]byte, 32)}
	ct, iv, _ := skills.Encrypt(context.Background(), uuid.MustParse(wsUUID), []byte("old body"), ks)
	row := skillRow{ID: "sk-1", Name: "old", Frontmatter: json.RawMessage(`{"description":"Existing"}`), BodyEncrypted: ct, BodyIV: iv}
	current := skillRevision(row)

	other := row
	other.BodyIV = []byte("another save")
	if skillRevision(other) == current {
		t.Fatal("a save must change the revision")
	}

	for _, tc := range []struct {
		name, revision string
		storeErr       error
		want           int
		saves          int
	}{
		{"current", current, nil, http.StatusOK, 1},
		{"stale", "0000", nil, http.StatusConflict, 0},
		{"saved between the read and the write", current, errSkillRevisionStale, http.StatusConflict, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saves := 0
			ps := &fakePluginStore{
				getSkillWsForSkillFn: func(context.Context, string) (string, error) { return wsUUID, nil },
				getSkillWithBodyFn:   func(context.Context, string) (skillRow, error) { return row, nil },
				updateAtRevisionFn: func(_ context.Context, _, revision string) error {
					saves++
					if revision != current {
						t.Errorf("revision = %q", revision)
					}
					return tc.storeErr
				},
			}
			r := pluginRequest("PUT", "/v1/skills/sk-1", `{"body":"new body","revision":"`+tc.revision+`"}`)
			r.SetPathValue("id", "sk-1")
			w := httptest.NewRecorder()
			srv := pluginServer(ps)
			srv.keyStore = ks
			srv.handleUpdateSkill(w, r)
			if w.Code != tc.want || saves != tc.saves {
				t.Fatalf("status %d (saves %d): %s", w.Code, saves, w.Body.String())
			}
			if tc.want == http.StatusConflict && !strings.Contains(w.Body.String(), "Nothing was saved") {
				t.Fatalf("no reason: %s", w.Body.String())
			}
		})
	}
}
