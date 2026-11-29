package githubtest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kern/v4/components/github/githubtest"
	"kern/v4/index"
	"kern/v4/index/fixture"
	"kern/v4/kerntest"
)

// fixtures is the folder of the readers an application checks here: the
// watcher, replies and the filer, which read and write GitHub through its
// names alone.
var fixtures = filepath.Join("..", "..", "..", "index", "fixture")

// An application checks its readers of the GitHub component's names against
// githubtest.Module, as its own test: the module meets every expectation the
// readers pool under its names, the writes among them, against its fake REST
// server, and a wiring that loads them and the module is complete. A reader
// that expects what the component does not answer fails the check, naming
// the name and the reader's file.
func TestAnApplicationsReadersAreCheckedAgainstTheModule(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t)
	m := srv.Module()
	files := []string{filepath.Join(fixtures, "watcher.expect.toml"), filepath.Join(fixtures, "replies.expect.toml"), filepath.Join(fixtures, "filer.expect.toml")}
	pool, err := kerntest.ReadPool(files...)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Meet(pool); err != nil {
		t.Fatal(err)
	}
	if got := srv.Posted(); len(got) != 2 || !strings.HasPrefix(got[0], "/repos/owner/repo/issues ") || !strings.HasPrefix(got[1], "/repos/owner/repo/issues/1/comments ") {
		t.Fatalf("meeting the writes posted %q, want the issue filed and the comment, once each", got)
	}

	w, err := index.ParseWiring([]byte(`
[instances.github]
component = "github"

[instances.watcher]
component = "watcher"

[instances.replies]
component = "replies"

[instances.filer]
component = "filer"

[wires]
"github.second" = "built-in"
"github.issues" = "github/issues/<key>"
"github.comments" = "github/comments/<key>"
"watcher.issues" = "github/issues/<key>"
"watcher.issue" = "github.issue"
"replies.threads" = "github/comments/<key>"
"replies.thread" = "github.comment-list"
"filer.file" = "github.issue-create"
"filer.remark" = "github.issue-comment"
"filer.run" = "github.step"
`))
	if err != nil {
		t.Fatal(err)
	}
	readers := []kerntest.Module{
		{Component: fixture.Watcher, File: files[0]},
		{Component: fixture.Replies, File: files[1]},
		{Component: fixture.Filer, File: files[2]},
	}
	if err := kerntest.Check(w, append(readers, githubtest.Module(t))...); err != nil {
		t.Fatalf("a wiring that loads the readers and the module: %v", err)
	}

	// A reader that relies on issue 2 being filed, which the component does not answer.
	data, err := os.ReadFile(files[2])
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout writes the fixture with CRLF: the case reads it as LF.
	plain := strings.ReplaceAll(string(data), "\r\n", "\n")
	text := strings.Replace(plain, `number = 1, url = "https://github.com/owner/repo/issues/1" }
exact = ["ask", "answer.repo"]`, `number = 2, url = "https://github.com/owner/repo/issues/2" }
exact = ["ask", "answer.repo", "answer.number"]`, 1)
	if text == plain {
		t.Fatal("the case changes nothing in the filer's file")
	}
	wrong := filepath.Join(t.TempDir(), "filer.expect.toml")
	if err := os.WriteFile(wrong, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	pool, err = kerntest.ReadPoolSince(nil, wrong)
	if err != nil {
		t.Fatal(err)
	}
	if err := githubtest.Module(t).Meet(pool); err == nil || !strings.Contains(err.Error(), `unmet: name "github.issue-create"`) || !strings.Contains(err.Error(), wrong) {
		t.Fatalf("a reader that expects issue 2 filed is met: %v", err)
	}
}
