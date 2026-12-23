package main

import (
	"encoding/json"
	"testing"
)

func TestJSONOrNull(t *testing.T) {
	t.Run("empty returns nil", func(t *testing.T) {
		if got := jsonOrNull(json.RawMessage(nil)); got != nil {
			t.Errorf("nil raw → %v, want nil", got)
		}
		if got := jsonOrNull(json.RawMessage("")); got != nil {
			t.Errorf("empty raw → %v, want nil", got)
		}
	})
	t.Run("non-empty returns the raw bytes", func(t *testing.T) {
		raw := json.RawMessage(`{"k":1}`)
		got := jsonOrNull(raw)
		if got == nil {
			t.Fatal("non-empty raw → nil, want the bytes")
		}
		if rm, ok := got.(json.RawMessage); !ok || string(rm) != `{"k":1}` {
			t.Errorf("got %v (%T), want the json.RawMessage", got, got)
		}
	})
}
