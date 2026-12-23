// Package env holds small environment-variable helpers shared across services.
// See ADR-0029 — no business logic, no domain types, no database.
package env

import "os"

// Get returns the value of environment variable key, or def when the variable
// is unset or empty. (An empty value is treated as unset — services use this for
// optional config with a fallback.)
func Get(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
