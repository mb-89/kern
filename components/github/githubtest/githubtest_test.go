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

// puller is an application's delivery as it writes its pull request: it
// opens one and updates its description through the verbs pull-create and
// pull-update from a filled template, a free title or body refused, and knows nothing else of the component that answers
// (testdata/puller.expect.toml).
var puller = index.Declare("puller", "Opens and updates a pull request.",
	index.Request[map[string]any, map[string]any]("open", "Opens a pull request."),
	index.Request[map[string]any, map[string]any]("update", "Updates a pull request."),
)

// An application's reader of the pull request writes is met against
// githubtest.Module: on the token the fake REST server opens pull request 3
// from a filled template and updates its body, a free title or body is
// refused on the token and through the relay and reaches it not at all, through the relay the session's create_pull_request
// and update_pull_request answer them, and a wiring that loads the reader and
// the module is complete.
func TestAReaderOfThePullWritesIsMetAgainstTheModule(t *testing.T) {
	t.Parallel()
	file := filepath.Join("testdata", "puller.expect.toml")
	pool, err := kerntest.ReadPoolSince(nil, file)
	if err != nil {
		t.Fatal(err)
	}
	if len(pool["github.pull-create"]) != 3 || len(pool["github.pull-update"]) != 4 {
		t.Fatalf("the puller expects %d pull-create and %d pull-update, want three and four: each written on the token and through the relay, and a free title or body refused", len(pool["github.pull-create"]), len(pool["github.pull-update"]))
	}
	srv := githubtest.NewServer(t)
	pending, err := srv.Module().MeetPending(pool)
	if err != nil || len(pending) > 0 {
		t.Fatalf("the module meets the puller's expectations: %v, pending %v", err, pending)
	}
	got := srv.Posted()
	want := []string{
		`/repos/owner/repo/pulls {"base":"main","body":"a field report","head":"a-branch","title":"a pull request"}`,
		`PATCH /repos/owner/repo/pulls/3 {"body":"the field report again"}`,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("meeting the pull writes sent the fake REST server %q, want %q: the relay's writes reach it not at all", got, want)
	}

	w, err := index.ParseWiring([]byte(`
[instances.github]
component = "github"

[instances.puller]
component = "puller"

[wires]
"github.second" = "built-in"
"puller.open" = "github.pull-create"
"puller.update" = "github.pull-update"
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := kerntest.Check(w, kerntest.Module{Component: puller, File: file}, githubtest.Module(t)); err != nil {
		t.Fatalf("a wiring that loads the puller and the module: %v", err)
	}
}

// The fake REST server opens a pull request only with a title, a head and a
// base, and updates only pull requests it holds.
func TestTheServerOpensAndUpdatesPullRequests(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t)
	send := func(method, path, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(data)
	}
	if code, body := send(http.MethodPost, "/repos/owner/repo/pulls", `{"title": "t", "head": "h", "base": "main", "body": "b"}`); code != http.StatusCreated || !strings.Contains(body, `"number":3`) || !strings.Contains(body, `"html_url":"https://github.com/owner/repo/pull/3"`) {
		t.Fatalf("opening a pull request: %d %s", code, body)
	}
	if code, _ := send(http.MethodPost, "/repos/owner/repo/pulls", `{"title": "t", "base": "main"}`); code != http.StatusNotFound {
		t.Fatalf("a pull request without a head: %d, want refused", code)
	}
	if code, body := send(http.MethodPatch, "/repos/owner/repo/pulls/2", `{"body": "new"}`); code != http.StatusOK || !strings.Contains(body, `"body":"new"`) || !strings.Contains(body, `"title":"a pull request"`) {
		t.Fatalf("updating pull request 2: %d %s", code, body)
	}
	if code, _ := send(http.MethodPatch, "/repos/owner/repo/pulls/9", `{"body": "new"}`); code != http.StatusNotFound {
		t.Fatalf("updating a pull request the server does not hold: %d, want 404", code)
	}
}
