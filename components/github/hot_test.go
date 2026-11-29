package github_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"kern/v4/components/github"
	"kern/v4/components/github/githubtest"
	"kern/v4/filled"
	"kern/v4/git"
	"kern/v4/home"
	"kern/v4/host"
	"kern/v4/index"
	"kern/v4/index/fixture"
	"kern/v4/kerntest"
)

// The GitHub component's hot test (docs/tests.md "Hot tests"): every expectation
// the checkout's readers pool under the names it claims (expect.toml), met
// against GitHub itself and recorded beside the expectation it met. Its run:
//
//	KERN_HOT=1 go test -count=1 -run '^TestHot$' ./components/github/
//
// It reaches GitHub through the backend KERN_HOT_BACKEND names (hotBackend):
// with a token, or through a cloud session's HTTPS proxy, which adds the
// credentials, so the same command runs in a cloud session unedited.
//
// Beside it, the normal suite meets the same pool against the fake REST server.

// root is the checkout this package lies in.
var root = filepath.Join("..", "..")

// module is the component as it reaches api with tok, the given "issue 1
// is read" reading issue 1 of owner/repo there (githubtest.Reaching).
func module(api string, tok func() (string, error), owner, repo string, now func() time.Time) kerntest.Module {
	return githubtest.Reaching(api, tok, owner, repo, now)
}

// throughProxy is the component's claimer module as it reaches api on the proxy
// backend, through the HTTPS proxy proxy names, with no token of its own:
// module's, its "issue 1 is read" and the rest, started on proxy.
func throughProxy(api string, proxy func(*http.Request) (*url.URL, error), owner, repo string, now func() time.Time) kerntest.Module {
	m := module(api, nil, owner, repo, now)
	m.Fresh = func() *index.Component {
		return github.New(github.Options{Proxy: proxy, Clock: wallAt(now), Cloud: notCloud}).Component
	}
	m.Start = func(f *kerntest.Fake) error {
		if err := f.Answer(filled.Port, githubtest.Accept); err != nil {
			return err
		}
		for _, kv := range [][2]string{{"backend", github.Proxy}, {"api", api}, {"refresh", "0s"}} {
			if err := f.Config(kv[0], kv[1]); err != nil {
				return err
			}
		}
		return f.Start("github")
	}
	return m
}

// wallAt is a clock whose time is now's, its waits the wall clock's: the hot
// run's, as githubtest.Reaching's is.
type wallAt func() time.Time

func (w wallAt) Now() time.Time                       { return w() }
func (wallAt) After(d time.Duration) <-chan time.Time { return host.Wall{}.After(d) }

// hotBackend is the backend the hot test reaches GitHub through, as
// KERN_HOT_BACKEND names it in env: token or proxy, as named, and auto, also
// where it is unset, the token where a usable one is found, else the proxy.
// No token is usable in a cloud session (CLAUDE_CODE_REMOTE=true), whose
// GH_TOKEN is the proxy's stand-in that GitHub refuses, so tok is not asked
// there; the component's own auto chooses so too.
func hotBackend(env func(string) string, tok func() (string, error)) (string, error) {
	switch b := env("KERN_HOT_BACKEND"); b {
	case github.Token, github.Proxy:
		return b, nil
	case "", github.Auto:
	default:
		return "", fmt.Errorf("KERN_HOT_BACKEND: %q is none of auto, token and proxy", b)
	}
	if env("CLAUDE_CODE_REMOTE") == "true" {
		return github.Proxy, nil
	}
	t, err := tok()
	if err != nil {
		return "", fmt.Errorf("the token: %w", err)
	}
	if t == "" {
		return github.Proxy, nil
	}
	return github.Token, nil
}

// hotOf is the component's hot test as m reaches GitHub: the readers'
// placeholders owner and repo are asked as the home's owner and repository,
// and the home is written back as the placeholders in every answer.
func hotOf(m kerntest.Module, owner, repo string, now func() time.Time) kerntest.Hot {
	return kerntest.Hot{Name: "github", Module: m, Now: now,
		Ask:    placeholders(map[string]string{"owner": owner, "repo": repo}),
		Answer: homeless(owner, repo),
	}
}

// placeholders makes a reader's ask the one GitHub is asked: a table's owner
// and repo that name the placeholder owner or repo name the home's instead.
func placeholders(home map[string]string) func(any) any {
	return func(v any) any {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		out := map[string]any{}
		for k, x := range m {
			if s, ok := x.(string); ok && home[k] != "" && s == k {
				x = home[k]
			}
			out[k] = x
		}
		return out
	}
}

// homeless makes GitHub's answer the one a reader is answered: the home's
// <owner>/<repo> and <owner>.<repo>, in any case, written owner/repo and
// owner.repo in every text and key, and a text that is the owner or the
// repository alone written owner or repo. So no recording names the home.
func homeless(owner, repo string) func(any) any {
	pairs := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(owner) + `([/.])` + regexp.QuoteMeta(repo) + `\b`)
	text := func(s string) string {
		switch {
		case strings.EqualFold(s, owner):
			return "owner"
		case strings.EqualFold(s, repo):
			return "repo"
		}
		return pairs.ReplaceAllString(s, "owner${1}repo")
	}
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			return text(x)
		case map[string]any:
			out := map[string]any{}
			for k, item := range x {
				out[text(k)] = walk(item)
			}
			return out
		case []any:
			out := make([]any, len(x))
			for i, item := range x {
				out[i] = walk(item)
			}
			return out
		}
		return v
	}
	return walk
}

// pool is every expectation file of the checkout, pooled by name.
func pool(t *testing.T) kerntest.Pool {
	t.Helper()
	files, err := kerntest.ExpectationFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := kerntest.ReadPool(files...)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"github.issue", "github.issues", "github.issue-create", "github.issue-comment", "github.step"} {
		if len(p[name]) == 0 {
			t.Fatalf("no reader under %s expects %s", root, name)
		}
	}
	return p
}

// TestHot is the hot test: it runs where KERN_HOT=1 alone, against GitHub's
// REST API (KERN_HOT_GITHUB_API, else api.github.com) through the backend
// hotBackend chooses (the token the component finds, or the environment's
// HTTPS proxy), reading the checkout's home from its origin, and writes each
// reader's recordings.
func TestHot(t *testing.T) {
	if os.Getenv("KERN_HOT") != "1" {
		t.Skip("the hot test reaches GitHub: run it with KERN_HOT=1")
	}
	restore := git.Use(git.Real{})
	h, err := home.Of(context.Background(), root)
	restore()
	if err != nil {
		t.Fatal(err)
	}
	api := os.Getenv("KERN_HOT_GITHUB_API")
	if api == "" {
		api = "https://api.github.com"
	}
	backend, err := hotBackend(os.Getenv, github.FindToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("backend %s", backend)
	m := module(api, github.FindToken, h.Owner, h.Repository, time.Now)
	if backend == github.Proxy {
		m = throughProxy(api, http.ProxyFromEnvironment, h.Owner, h.Repository, time.Now)
	}
	written, err := hotOf(m, h.Owner, h.Repository, time.Now).Record(pool(t))
	for _, w := range written {
		t.Logf("recorded %s", filepath.ToSlash(w))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// The normal suite's leg: the component meets the readers' pooled
// expectations against the fake REST server, which holds the readers'
// placeholder repository owner/repo, its write verbs among them, and a
// wiring that loads it and the watcher is complete. The hot run meets no
// write. Through the hot test's asks and answers it meets them
// for another home, Alice/Demo, and no recording names that home.
func TestTheComponentMeetsThePooledExpectationsAgainstItsFake(t *testing.T) {
	t.Parallel()
	f, srv := newFake(t)
	f.mu.Lock()
	for _, home := range []string{"owner/repo", "alice/demo"} {
		f.bodies["/repos/"+home+"/issues/1"] = `{"number": 1, "title": "The first", "state": "closed", "html_url": "https://github.com/` + home + `/issues/1", "user": {"login": "alice"}}`
		f.bodies["/repos/"+home+"/issues/1/comments?page=1&per_page=100"] = `[{"id": 41, "user": {"login": "alice"}, "body": "The first word", "updated_at": "2026-11-13T08:00:00Z"}]`
		f.created["/repos/"+home+"/issues"] = `{"number": 1, "html_url": "https://github.com/` + home + `/issues/1"}`
		f.created["/repos/"+home+"/issues/1/comments"] = `{"id": 1, "html_url": "https://github.com/` + home + `/issues/1#issuecomment-1"}`
	}
	f.mu.Unlock()
	now := func() time.Time { return nine }
	p := pool(t)
	if err := module(srv.URL, token(""), "owner", "repo", now).Meet(p); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	met := append([]string{}, f.posted...)
	f.mu.Unlock()
	if len(met) != 2 {
		t.Fatalf("meeting the pool filed and commented %d times, want once each: %q", len(met), met)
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
	watcher := kerntest.Module{Component: fixture.Watcher, File: filepath.Join(root, "index", "fixture", "watcher.expect.toml")}
	replies := kerntest.Module{Component: fixture.Replies, File: filepath.Join(root, "index", "fixture", "replies.expect.toml")}
	filer := kerntest.Module{Component: fixture.Filer, File: filepath.Join(root, "index", "fixture", "filer.expect.toml")}
	if err := kerntest.Check(w, watcher, replies, filer); err == nil || !strings.Contains(err.Error(), `unclaimed: name "github.issue"`) || !strings.Contains(err.Error(), `unclaimed: name "github.comment-list"`) {
		t.Fatalf("a wiring whose readers' names no one claims is complete: %v", err)
	}
	if err := kerntest.Check(w, watcher, replies, filer, module(srv.URL, token(""), "owner", "repo", now)); err != nil {
		t.Fatalf("a wiring that loads the component, the watcher, replies and the filer: %v", err)
	}

	f.mu.Lock()
	posted := append([]string{}, f.posted...)
	f.mu.Unlock()

	recs, err := hotOf(module(srv.URL, token(""), "Alice", "Demo", now), "Alice", "Demo", now).Meet(p)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]kerntest.Recording{}
	for _, r := range recs {
		byName[r.Name] = r
	}
	f.mu.Lock()
	hot := f.posted[len(posted):]
	f.mu.Unlock()
	for _, name := range []string{"github.issue-create", "github.issue-comment", "github.step"} {
		if _, ok := byName[name]; ok || len(hot) > 0 {
			t.Fatalf("the hot run met the write %s: posted %q", name, hot)
		}
	}
	got, _ := json.Marshal(byName["github.issue"].Answer)
	if want := `{"data":{"state":"closed","title":"The first"},"number":1,"read":"2026-11-13T09:00:00Z","repo":"owner/repo"}`; string(got) != want {
		t.Errorf("the issue's recording holds %s, want %s", got, want)
	}
	got, _ = json.Marshal(byName["github.issues"].Value)
	if want := `{"owner.repo.1":{"data":{"state":"closed","title":"The first"},"number":1,"read":"2026-11-13T09:00:00Z","repo":"owner/repo"}}`; string(got) != want {
		t.Errorf("the issues name's recording holds %s, want %s", got, want)
	}
	got, _ = json.Marshal(byName["github.comment-list"].Answer)
	if want := `{"data":[{"body":"The first word","id":41,"user":{"login":"owner"}}],"number":1,"read":"2026-11-13T09:00:00Z","repo":"owner/repo"}`; string(got) != want {
		t.Errorf("the comments' recording holds %s, want %s", got, want)
	}
	if text := strings.ToLower(fmt.Sprint(recs)); strings.Contains(text, "alice") || strings.Contains(text, "demo") {
		t.Errorf("a recording names the home: %s", text)
	}
}

// The hot test's backend is the one KERN_HOT_BACKEND names: token and proxy
// as named, and auto, also where it is unset, the token where one is found
// outside a cloud session, else the proxy. In a cloud session auto takes the
// proxy without asking for the token, whose stand-in GitHub refuses.
func TestTheHotTestReachesGitHubThroughTheBackendNamed(t *testing.T) {
	t.Parallel()
	found := func() (string, error) { return "a-token", nil }
	none := func() (string, error) { return "", nil }
	for _, c := range []struct {
		name string
		env  map[string]string
		tok  func() (string, error)
		want string
	}{
		{"token, named", map[string]string{"KERN_HOT_BACKEND": "token"}, none, github.Token},
		{"proxy, named", map[string]string{"KERN_HOT_BACKEND": "proxy"}, found, github.Proxy},
		{"proxy, named in a cloud session", map[string]string{"KERN_HOT_BACKEND": "proxy", "CLAUDE_CODE_REMOTE": "true"}, found, github.Proxy},
		{"auto with a token", map[string]string{"KERN_HOT_BACKEND": "auto"}, found, github.Token},
		{"unset with a token", map[string]string{}, found, github.Token},
		{"auto without a token", map[string]string{"KERN_HOT_BACKEND": "auto"}, none, github.Proxy},
		{"unset without a token", map[string]string{}, none, github.Proxy},
		{"auto in a cloud session", map[string]string{"CLAUDE_CODE_REMOTE": "true"},
			func() (string, error) { t.Error("auto asked for the token in a cloud session"); return "stand-in", nil }, github.Proxy},
	} {
		got, err := hotBackend(func(k string) string { return c.env[k] }, c.tok)
		if err != nil || got != c.want {
			t.Errorf("%s: the backend is %q, %v, and wants %q", c.name, got, err, c.want)
		}
	}
	if _, err := hotBackend(func(k string) string { return map[string]string{"KERN_HOT_BACKEND": "relay"}[k] }, found); err == nil || !strings.Contains(err.Error(), `"relay" is none of auto, token and proxy`) {
		t.Errorf("KERN_HOT_BACKEND=relay is taken: %v", err)
	}
	if _, err := hotBackend(func(string) string { return "" }, func() (string, error) { return "", fmt.Errorf("gh broke") }); err == nil || !strings.Contains(err.Error(), "gh broke") {
		t.Errorf("a token that cannot be found is no token: %v", err)
	}
}

// On the proxy backend the hot test meets the pool through the environment's
// HTTPS proxy with no Authorization of its own: the proxy is probed first,
// every read goes through it, and the recordings are those the token's are.
func TestTheHotTestMeetsThePoolThroughTheProxy(t *testing.T) {
	t.Parallel()
	f, p, proxy := proxied(t)
	f.mu.Lock()
	f.bodies["/repos/alice/demo/issues/1"] = `{"number": 1, "title": "The first", "state": "closed", "html_url": "https://github.com/alice/demo/issues/1", "user": {"login": "alice"}}`
	f.bodies["/repos/alice/demo/issues/1/comments?page=1&per_page=100"] = `[{"id": 41, "user": {"login": "alice"}, "body": "The first word", "updated_at": "2026-11-13T08:00:00Z"}]`
	f.mu.Unlock()
	now := func() time.Time { return nine }
	recs, err := hotOf(throughProxy(api, proxy, "Alice", "Demo", now), "Alice", "Demo", now).Meet(pool(t))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]kerntest.Recording{}
	for _, r := range recs {
		byName[r.Name] = r
	}
	got, _ := json.Marshal(byName["github.issue"].Answer)
	if want := `{"data":{"state":"closed","title":"The first"},"number":1,"read":"2026-11-13T09:00:00Z","repo":"owner/repo"}`; string(got) != want {
		t.Errorf("the issue's recording through the proxy holds %s, want %s", got, want)
	}
	seen := p.log()
	if len(seen) == 0 || seen[0] != "GET api.github.test/rate_limit" {
		t.Fatalf("the proxy saw %q, and wants the probe first", seen)
	}
	reads := 0
	for _, s := range seen {
		if strings.Contains(s, "own Authorization") {
			t.Fatalf("the proxy saw %q, and wants no Authorization of kern's own", seen)
		}
		if strings.HasPrefix(s, "GET api.github.test/repos/alice/demo/") {
			reads++
		}
	}
	if reads == 0 {
		t.Fatalf("the proxy saw %q, and wants the pool's reads through it", seen)
	}
}
