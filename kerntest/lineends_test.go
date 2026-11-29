package kerntest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// eolLine is the .gitattributes line that has every checkout write tracked
// text files with LF, a Windows one included.
const eolLine = "* text=auto eol=lf"

// kern's .gitattributes sets eolLine, so a test that reads a tracked text
// file reads it with LF on every platform.
func TestEveryCheckoutWritesTextWithLF(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", ".gitattributes"))
	if err != nil {
		t.Fatal(err)
	}
	if !hasLine(string(data), eolLine) {
		t.Fatalf("kern's .gitattributes holds no line %q: a Windows checkout writes tracked text files with CRLF", eolLine)
	}
}

// The check finds the line among others and refuses a file without it, or
// with a weaker one.
func TestTheLineEndCheckFindsTheLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		want bool
	}{
		{"# a comment\n" + eolLine + "\n*.sh text eol=lf\n", true},
		{"*.sh text eol=lf\n", false},
		{"* text=auto\n", false},
		{"# " + eolLine + "\n", false},
		{"", false},
	} {
		if got := hasLine(c.text, eolLine); got != c.want {
			t.Errorf("hasLine(%q) = %v, wants %v", c.text, got, c.want)
		}
	}
}

// hasLine answers whether text holds line as one of its lines, spaces
// around it ignored.
func hasLine(text, line string) bool {
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}
