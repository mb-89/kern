package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// modulePath is the module line of kern's go.mod.
var modulePath = regexp.MustCompile(`(?m)^module\s+(\S+)\s*$`)

// kern's module path carries its major (docs/release.md "The major in the
// path"): kern/v<N> for the major of release.toml's version, or for the next
// one on the branch that renames it, before its landing assigns that major.
func TestKernsModulePathCarriesItsMajor(t *testing.T) {
	mod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	found := modulePath.FindSubmatch(mod)
	if found == nil {
		t.Fatal("kern's go.mod has no module line")
	}
	data, err := os.ReadFile(filepath.Join("..", "..", Settings))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Read(data)
	if err != nil {
		t.Fatal(err)
	}
	major, err := strconv.Atoi(strings.SplitN(r.Version, ".", 2)[0])
	if err != nil {
		t.Fatal(err)
	}
	path := string(found[1])
	if path != "kern/v"+strconv.Itoa(major) && path != "kern/v"+strconv.Itoa(major+1) {
		t.Fatalf("kern's module path is %s at version %s, and wants kern/v%d (or kern/v%d on the branch that renames it)", path, r.Version, major, major+1)
	}
}
