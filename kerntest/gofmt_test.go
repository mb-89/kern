package kerntest_test

import (
	"bytes"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

// Every Go file of kern is formatted as gofmt writes it (AGENTS.md "Tests"),
// so the commit check and CI's go test refuse what gofmt -l would list.

// unformatted answers each .go file of fsys that gofmt would rewrite, sorted.
// It skips the folders .se, .git and testdata.
func unformatted(fsys fs.FS) ([]string, error) {
	var found []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".se", ".git", "testdata":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		// A checkout with CRLF line ends (the Windows leg) is compared as gofmt reads it.
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		formatted, err := format.Source(data)
		if err != nil {
			found = append(found, path+": "+err.Error())
			return nil
		}
		if !bytes.Equal(formatted, data) {
			found = append(found, path)
		}
		return nil
	})
	sort.Strings(found)
	return found, err
}

// Every Go file of kern is gofmt-formatted.
func TestEveryGoFileIsFormatted(t *testing.T) {
	found, err := unformatted(os.DirFS(filepath.Join("..")))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("Go files of kern not formatted as gofmt writes them (AGENTS.md \"Tests\"): run gofmt -w on\n  %s", strings.Join(found, "\n  "))
	}
}

// The check names a file gofmt would rewrite and one that does not parse,
// and passes a formatted file, a file that is no Go file and testdata.
func TestTheFormatCheckNamesAnUnformattedFile(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"a/ok.go":         {Data: []byte("package a\n\nvar x = 1\n")},
		"a/crlf.go":       {Data: []byte("package a\r\n\r\nvar y = 1\r\n")},
		"b/spaced.go":     {Data: []byte("package b\n\nvar  x   = 1\n")},
		"b/broken.go":     {Data: []byte("package b\n\nfunc {\n")},
		"c/notes.txt":     {Data: []byte("var  x = 1\n")},
		"c/testdata/x.go": {Data: []byte("package   x\n")},
	}
	found, err := unformatted(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 || !strings.HasPrefix(found[0], "b/broken.go: ") || found[1] != "b/spaced.go" {
		t.Fatalf("the check finds %q, and wants b/broken.go with its error, then b/spaced.go", found)
	}
}
