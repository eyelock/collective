// Package silenced carries a suppression directive on purpose, so that
// --calibrate can prove the suppressions sensor still counts them.
package silenced

import "os"

func Write() {
	os.WriteFile("/tmp/fixture", []byte("x"), 0o600) //nolint:errcheck // deliberate: the fixture IS the directive
}
