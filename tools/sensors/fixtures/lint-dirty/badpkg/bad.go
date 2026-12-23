// Package badpkg exists to be rejected. Every violation below is deliberate
// and is covered by .golangci.yml's `standard` linter set. If `ynh check
// --calibrate` ever reports this fixture as passing, the lint sensor has
// stopped observing — that is the whole point of the file.
package badpkg

import (
	"fmt"
	"os"
)

// ReadIt ignores the error from os.Open (errcheck) and reassigns a value it
// never reads (ineffassign).
func ReadIt(path string) string {
	f, _ := os.Open(path)
	defer f.Close()

	name := "unused"
	name = f.Name()
	return name
}

// Formatted passes a string to a %d verb (govet/printf).
func Formatted() string {
	return fmt.Sprintf("%d", "not a number")
}
