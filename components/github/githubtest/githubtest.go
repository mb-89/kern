// Package githubtest is the GitHub component as an application's tests meet
// it: its claimer module (kerntest.Module) reaching a fake REST server, so an
// application holds the readers of its GitHub names to the component's own
// test of them (kerntest.Module.Meet, kerntest.Check, kerntest.CheckShared),
// and never fakes the component itself (kern's docs/tests.md "Expectations").
package githubtest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"kern/v4/components/github"
	"kern/v4/filled"
	"kern/v4/host"
	"kern/v4/index"
	"kern/v4/kerntest"
)

// Owner and Repo are the placeholder repository a reader's expectation
// names, which the fake REST server holds: its issue 1, titled Title, with
// one comment, its pull request 2, titled PullTitle, both open, and the
// issue and the comment a write files there. A pull request it opens is
// number NewPull; pull-update updates it or pull request 2.
const (
	Owner     = "owner"
	Repo      = "repo"
	Title     = "a title"
	PullTitle = "a pull request"
	NewPull   = 3
)

// Read is the time every read and write of Module is answered at.
var Read = time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)

// Server is the fake REST server Module reaches: GitHub's REST API for
// owner/repo, as the component reads and writes it.
type Server struct {
	// URL is the API's root, the component's config api.
	URL    string
	mu     sync.Mutex
	posted []string
}

// NewServer starts the fake REST server, closed when t ends.
func NewServer(t testing.TB) *Server {
	t.Helper()
	s := &Server{}
	home := Owner + "/" + Repo
	bodies := map[string]string{
		"/repos/" + home + "/issues/1":                              issueJSON(home),
		"/repos/" + home + "/issues/1/comments?page=1&per_page=100": fmt.Sprintf(`[{"id": 1, "user": {"login": %q}, "body": "a comment", "updated_at": "2026-11-22T08:00:00Z"}]`, Owner),
	}
	// lists are the list routes, each its items in every state, as GitHub
	// orders them: the issues list holds the pull request too, as GitHub's does.
	lists := map[string][]string{
		"/repos/" + home + "/issues": {pullAsIssueJSON(home), issueJSON(home)},
		"/repos/" + home + "/pulls":  {pullJSON(home)},
	}
	created := map[string]string{
		"/repos/" + home + "/issues":            `{"number": 1, "html_url": "https://github.com/` + home + `/issues/1"}`,
		"/repos/" + home + "/issues/1/comments": `{"id": 1, "html_url": "https://github.com/` + home + `/issues/1#issuecomment-1"}`,
	}
	// updated are the pull requests a PATCH updates, each answered with the
	// title and the body it was sent, as GitHub answers the pull request.
	updated := map[string]int{
		"/repos/" + home + "/pulls/2":                    2,
		fmt.Sprintf("/repos/%s/pulls/%d", home, NewPull): NewPull,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		if r.Method == http.MethodPatch {
			data, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			s.posted = append(s.posted, "PATCH "+path+" "+string(data))
			s.mu.Unlock()
			n, ok := updated[path]
			var edit map[string]any
			if !ok || json.Unmarshal(data, &edit) != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprint(w, updatedPullJSON(home, n, edit))
			return
		}
		if r.Method == http.MethodPost {
			data, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			s.posted = append(s.posted, path+" "+string(data))
			s.mu.Unlock()
			answer, ok := created[path]
			if path == "/repos/"+home+"/pulls" {
				answer, ok = createdPullJSON(home, data)
			}
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, answer)
			return
		}
		body, ok := bodies[strings.ToLower(path)]
		if items, listed := lists[strings.ToLower(r.URL.Path)]; listed && !ok {
			var link string
			if body, link, ok = page(items, r.URL); ok && link != "" {
				w.Header().Set("Link", link)
			}
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		etag := fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(body)))
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// The items the fake REST server holds, as GitHub's REST API answers them;
// updated_at orders them for the open list's cheap check, the pull request
// updated last.
func issueJSON(home string) string {
	return fmt.Sprintf(`{"number": 1, "title": %q, "state": "open", "html_url": "https://github.com/%s/issues/1", "user": {"login": %q}, "updated_at": "2026-11-22T07:00:00Z"}`, Title, home, Owner)
}

func pullJSON(home string) string {
	return fmt.Sprintf(`{"number": 2, "title": %q, "state": "open", "html_url": "https://github.com/%s/pull/2", "user": {"login": %q}, "updated_at": "2026-11-22T08:00:00Z"}`, PullTitle, home, Owner)
}

// createdPullJSON is GitHub's answer to opening a pull request: number
// NewPull, with the title, head, base and body it was sent; a request
// without a title, a head or a base is no pull request.
func createdPullJSON(home string, data []byte) (string, bool) {
	var p struct {
		Title string `json:"title"`
		Head  string `json:"head"`
		Base  string `json:"base"`
		Body  string `json:"body"`
		Draft bool   `json:"draft"`
	}
	if err := json.Unmarshal(data, &p); err != nil || p.Title == "" || p.Head == "" || p.Base == "" {
		return "", false
	}
	out, _ := json.Marshal(map[string]any{"number": NewPull, "state": "open", "title": p.Title, "body": p.Body, "draft": p.Draft,
		"html_url": fmt.Sprintf("https://github.com/%s/pull/%d", home, NewPull), "head": map[string]any{"ref": p.Head}, "base": map[string]any{"ref": p.Base}})
	return string(out), true
}

// updatedPullJSON is GitHub's answer to updating pull request n: its title
// and body as the edit sets them, else as they stood.
func updatedPullJSON(home string, n int, edit map[string]any) string {
	pull := map[string]any{"number": n, "state": "open", "title": PullTitle, "body": "",
		"html_url": fmt.Sprintf("https://github.com/%s/pull/%d", home, n)}
	for _, k := range []string{"title", "body"} {
		if v, ok := edit[k]; ok {
			pull[k] = v
		}
	}
	out, _ := json.Marshal(pull)
	return string(out)
}

func pullAsIssueJSON(home string) string {
	return fmt.Sprintf(`{"number": 2, "title": %q, "state": "open", "html_url": "https://github.com/%s/pull/2", "user": {"login": %q}, "updated_at": "2026-11-22T08:00:00Z", "pull_request": {"url": "https://api.github.com/repos/%s/pulls/2"}}`, PullTitle, home, Owner, home)
}

// page answers one page of a list route as GitHub does: the items in the
// state its query asks (open where it names none), per_page of them from
// page, and the Link to the next page where one follows. A query it does not
// read, a filter it cannot answer, is no route.
func page(items []string, u *url.URL) (string, string, bool) {
	q := u.Query()
	state := q.Get("state")
	if state == "" {
		state = "open"
	}
	per, pg := 30, 1
	for k, v := range q {
		var err error
		switch k {
		case "state":
			if state != "open" && state != "closed" && state != "all" {
				return "", "", false
			}
		case "per_page":
			per, err = strconv.Atoi(v[0])
		case "page":
			pg, err = strconv.Atoi(v[0])
		case "sort", "direction":
			// The items stand in the order the cheap check asks, updated last first.
			if (k == "sort" && v[0] != "updated") || (k == "direction" && v[0] != "desc") {
				return "", "", false
			}
		default:
			return "", "", false
		}
		if err != nil || per < 1 || pg < 1 {
			return "", "", false
		}
	}
	var kept []string
	for _, item := range items {
		var m struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal([]byte(item), &m)
		if state == "all" || m.State == state {
			kept = append(kept, item)
		}
	}
	from := min((pg-1)*per, len(kept))
	to := min(from+per, len(kept))
	link := ""
	if to < len(kept) {
		next := *u
		nq := u.Query()
		nq.Set("page", strconv.Itoa(pg+1))
		next.RawQuery = nq.Encode()
		link = fmt.Sprintf(`<%s>; rel="next"`, next.String())
	}
	return "[" + strings.Join(kept[from:to], ", ") + "]", link, true
}

// Posted answers each write the server took, in order: a POST as
// <path> <JSON body>, a PATCH as PATCH <path> <JSON body>.
func (s *Server) Posted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.posted...)
}

// Module is the component's claimer module reaching s, with a token, at Read.
func (s *Server) Module() kerntest.Module {
	return Reaching(s.URL, func() (string, error) { return "test-token", nil }, Owner, Repo, func() time.Time { return Read })
}

// Module is the component's claimer module reaching a fake REST server of
// its own, which t ends: what an application's test meets its readers of
// the GitHub component's names against.
func Module(t testing.TB) kerntest.Module {
	t.Helper()
	return NewServer(t).Module()
}

// Reaching is the component's claimer module as it reaches the REST API api
// with tok, its clock's time now: the given "issue 1 is read" reads issue 1
// of owner/repo there, and "the open lists are read" its open lists. Its hot test reaches GitHub itself so, and skips the
// verbs that write.
func Reaching(api string, tok func() (string, error), owner, repo string, now func() time.Time) kerntest.Module {
	return kerntest.Module{Component: github.Component.Component, File: expectFile(),
		Fresh: func() *index.Component {
			return github.New(github.Options{Proxy: noProxy, Clock: nowClock(now), Token: tok, Cloud: notCloud}).Component
		},
		Start: func(f *kerntest.Fake) error {
			if err := f.Answer(filled.Port, Accept); err != nil {
				return err
			}
			for k, v := range map[string]string{"backend": github.Token, "api": api, "refresh": "0s"} {
				if err := f.Config(k, v); err != nil {
					return err
				}
			}
			return f.Start("github")
		},
		Given: map[string]kerntest.Setup{
			"issue 1 is read": func(f *kerntest.Fake) error {
				_, err := f.BeginServe("issue", github.Ref{Owner: owner, Repo: repo, Number: 1}).Wait()
				return err
			},
			"the comments of issue 1 are read": func(f *kerntest.Fake) error {
				_, err := f.BeginServe("comment-list", github.Ref{Owner: owner, Repo: repo, Number: 1}).Wait()
				return err
			},
			"the open lists are read": func(f *kerntest.Fake) error {
				_, err := f.BeginServe("open-list", github.OpenRef{Owner: owner, Repo: repo}).Wait()
				return err
			},
		},
		Starts: map[string]kerntest.Setup{"the session answers the step": Session}}
}

// Accept is the application's template component as a write's module meets
// it: it accepts every filled template, answering its template, its title
// and its document as the filled value names them.
func Accept(req any) (any, error) {
	var r filled.Request
	if err := index.Recode(req, &r); err != nil {
		return nil, err
	}
	m, _ := r.Filled.(map[string]any)
	a := filled.Accepted{Version: "1"}
	a.Template, _ = m["template"].(string)
	a.Document, _ = m["document"].(string)
	if title, ok := m["title"].(string); ok {
		a.Title = &title
	}
	return a, nil
}

// Session starts the component on the relay and answers each step it stands
// in its outbox as the session's GitHub tool would, by a PostToolUse: an
// issue_read of an issue with its number and the title Title,
// create_pull_request and update_pull_request with the pull request's id and
// link, as GitHub's MCP server answers them (pull request NewPull opened),
// any other tool with its input. Its template-accept answers as Accept does,
// as the token's start does. A step no answer reaches fails within 10s, not 60m.
func Session(f *kerntest.Fake) error {
	if err := f.Answer(filled.Port, Accept); err != nil {
		return err
	}
	for k, v := range map[string]string{"backend": github.Relay, "step-wait": "10s"} {
		if err := f.Config(k, v); err != nil {
			return err
		}
	}
	if err := f.Start("github"); err != nil {
		return err
	}
	f.OnWrite(func(w index.Write) {
		s, ok := w.Value.(github.Step)
		if w.Port != "outbox" || w.Gone || !ok {
			return
		}
		var answer any = s.Input
		switch s.Tool {
		case "issue_read":
			answer = map[string]any{"number": s.Input["issue_number"], "title": Title}
		case "create_pull_request":
			answer = map[string]any{"id": "4003", "url": fmt.Sprintf("https://github.com/%v/%v/pull/%d", s.Input["owner"], s.Input["repo"], NewPull)}
		case "update_pull_request":
			answer = map[string]any{"id": "4003", "url": fmt.Sprintf("https://github.com/%v/%v/pull/%v", s.Input["owner"], s.Input["repo"], s.Input["pullNumber"])}
		}
		text, _ := json.Marshal(answer)
		use, _ := json.Marshal(map[string]any{"hook_event_name": github.PostToolUse, "tool_name": "mcp__github__" + s.Tool,
			"tool_input": s.Input, "tool_response": []any{map[string]any{"type": "text", "text": string(text)}}})
		_ = f.Hear(github.PostToolUse, use) // a refused answer leaves the step waiting, and the expectation fails on it
	})
	return nil
}

// expectFile is the component's expectation file, components/github/expect.toml,
// found beside this package's source: in kern's checkout and in the module
// cache an application builds from alike.
func expectFile() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "expect.toml")
}

func noProxy(*http.Request) (*url.URL, error) { return nil, nil }

func notCloud() bool { return false }

// nowClock is the module's clock: its time from now, its waits the wall clock's.
type nowClock func() time.Time

func (n nowClock) Now() time.Time                       { return n() }
func (nowClock) After(d time.Duration) <-chan time.Time { return host.Wall{}.After(d) }
