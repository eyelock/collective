package main

import (
	"os"
	"regexp"
	"testing"
)

// The credential Manage dialog is written inside a table cell, and Basecoat
// sets the cells to nowrap. Without its own white-space the dialog inherits
// that, and its labels and help text are cut off (#318).
func TestDialogsDoNotInheritNowrap(t *testing.T) {
	css, err := os.ReadFile("static/collective.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^\.dialog > \* \{[^}]*white-space: normal;`).Match(css) {
		t.Error("collective.css: .dialog > * must set white-space: normal")
	}
}
