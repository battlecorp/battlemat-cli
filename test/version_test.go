package test

import (
	"os"
	"regexp"
	"testing"
)

// TestTheVersionIsOne holds the version in the source to three numbers
// joined by dots: the Makefile and the release workflow read it from there,
// and a release's tag is that version with a v before it.
func TestTheVersionIsOne(t *testing.T) {
	source, err := os.ReadFile("../cmd/battlemat/main.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?m)^var version = "(.*)"$`).FindSubmatch(source)
	if found == nil {
		t.Fatal(`cmd/battlemat/main.go has no line: var version = "..."`)
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).Match(found[1]) {
		t.Errorf("the version %q is not three numbers joined by dots", found[1])
	}
}
