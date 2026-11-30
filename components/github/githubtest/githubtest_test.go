package githubtest_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	plain := string(data)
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

// lister is an application's reader of the open lists, as SE's work queue
// reads them: it asks open-list, issue-list and pull-list and reads the
// family open-lists, and knows nothing else of the component that answers
// (testdata/lister.expect.toml).
var lister = index.Declare("lister", "Lists what is open.",
	index.Request[map[string]any, map[string]any]("open", "Lists what is open in a repository."),
	index.Request[map[string]any, map[string]any]("issues", "Lists a repository's issues."),
	index.Request[map[string]any, map[string]any]("pulls", "Lists a repository's pull requests."),
	index.Derived("count", 0, "How many repositories' open lists stand.", func(in listerIn) (int, error) { return len(in.Opens), nil }),
)

type listerIn struct {
	Opens map[string]map[string]any `index:"opens"`
}

// An application's reader of the open lists is met against githubtest.Module:
// the cheap check and every page of the open issue and pull lists answer
// issue 1 alone and pull request 2 alone, the family open-lists holds them
// once they are read, and a wiring that loads the reader and the module is
// complete, so no expectation of the three verbs stays pending.
func TestAReaderOfTheOpenListsIsMetAgainstTheModule(t *testing.T) {
	t.Parallel()
	file := filepath.Join("testdata", "lister.expect.toml")
	pool, err := kerntest.ReadPoolSince(nil, file)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"github.open-list", "github.issue-list", "github.pull-list", "github.open-lists"} {
		if len(pool[name]) == 0 {
			t.Fatalf("the lister expects nothing of %s", name)
		}
	}
	pending, err := githubtest.Module(t).MeetPending(pool)
	if err != nil || len(pending) > 0 {
		t.Fatalf("the module meets the lister's expectations: %v, pending %v", err, pending)
	}

	w, err := index.ParseWiring([]byte(`
[instances.github]
component = "github"

[instances.lister]
component = "lister"

[wires]
"github.second" = "built-in"
"github.open-lists" = "github/open-lists/<key>"
"lister.opens" = "github/open-lists/<key>"
"lister.open" = "github.open-list"
"lister.issues" = "github.issue-list"
"lister.pulls" = "github.pull-list"
`))
	if err != nil {
		t.Fatal(err)
	}
	reader := kerntest.Module{Component: lister, File: file}
	if err := kerntest.Check(w, reader, githubtest.Module(t)); err != nil {
		t.Fatalf("a wiring that loads the lister and the module: %v", err)
	}
}

// The fake REST server pages each list route as GitHub does: per_page items
// from page, a Link to the next page where one follows, and an ETag that an
// unchanged page answers 304 to; the issues list holds the pull request too.
func TestTheServerPagesItsListsWithETags(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t)
	get := func(path, etag string) (int, string, string, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), resp.Header.Get("Link"), resp.Header.Get("ETag")
	}
	numbers := func(body string) []int {
		t.Helper()
		var items []struct{ Number int }
		if err := json.Unmarshal([]byte(body), &items); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		var out []int
		for _, i := range items {
			out = append(out, i.Number)
		}
		return out
	}
	code, body, link, etag := get("/repos/owner/repo/issues?state=open&per_page=1&page=1", "")
	if code != http.StatusOK || fmt.Sprint(numbers(body)) != "[2]" || !strings.Contains(link, "page=2") || !strings.Contains(link, `rel="next"`) || etag == "" {
		t.Fatalf("page 1 of the open issues: %d %s, Link %q, ETag %q", code, body, link, etag)
	}
	if code, body, link, _ = get("/repos/owner/repo/issues?state=open&per_page=1&page=2", ""); code != http.StatusOK || fmt.Sprint(numbers(body)) != "[1]" || link != "" {
		t.Fatalf("page 2 of the open issues: %d %s, Link %q", code, body, link)
	}
	if code, _, _, _ = get("/repos/owner/repo/issues?state=open&per_page=1&page=1", etag); code != http.StatusNotModified {
		t.Fatalf("an unchanged page with its ETag answers %d, want 304", code)
	}
	if code, body, _, _ = get("/repos/owner/repo/issues?state=all&sort=updated&direction=desc&per_page=1", ""); code != http.StatusOK || fmt.Sprint(numbers(body)) != "[2]" {
		t.Fatalf("the cheap check: %d %s, want the pull request updated last", code, body)
	}
	if code, body, _, _ = get("/repos/owner/repo/pulls?state=closed&per_page=100&page=1", ""); code != http.StatusOK || body != "[]" {
		t.Fatalf("the closed pull requests: %d %s, want none", code, body)
	}
	if code, _, _, _ = get("/repos/owner/repo/issues?since=2026-11-01T00:00:00Z", ""); code != http.StatusNotFound {
		t.Fatalf("a list filter the fake does not answer: %d, want 404", code)
	}
}
