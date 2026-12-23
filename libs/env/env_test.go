package env

import (
	"os"
	"testing"
)

func TestGet(t *testing.T) {
	const key = "COLLECTIVE_ENV_TEST_KEY"

	t.Run("unset returns default", func(t *testing.T) {
		_ = os.Unsetenv(key)
		if got := Get(key, "fallback"); got != "fallback" {
			t.Errorf("Get = %q, want %q", got, "fallback")
		}
	})

	t.Run("empty value returns default", func(t *testing.T) {
		t.Setenv(key, "")
		if got := Get(key, "fallback"); got != "fallback" {
			t.Errorf("Get = %q, want %q", got, "fallback")
		}
	})

	t.Run("set value is returned", func(t *testing.T) {
		t.Setenv(key, "actual")
		if got := Get(key, "fallback"); got != "actual" {
			t.Errorf("Get = %q, want %q", got, "actual")
		}
	})

	t.Run("set value overrides empty default", func(t *testing.T) {
		t.Setenv(key, "actual")
		if got := Get(key, ""); got != "actual" {
			t.Errorf("Get = %q, want %q", got, "actual")
		}
	})

	t.Run("whitespace value is preserved", func(t *testing.T) {
		t.Setenv(key, " ")
		if got := Get(key, "fallback"); got != " " {
			t.Errorf("Get = %q, want %q", got, " ")
		}
	})
}
