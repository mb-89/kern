// Package githubtest is the GitHub component as an application's tests meet
// it: its claimer module (kerntest.Module) reaching a fake REST server, so an
// application holds the readers of its GitHub names to the component's own
// test of them (kerntest.Module.Meet, kerntest.Check, kerntest.CheckShared),
// and never fakes the component itself (kern's docs/tests.md "Expectations").
package githubtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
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
// one comment, and the issue and the comment a write files there.
const (
	Owner = "owner"
	Repo  = "repo"
	Title = "a title"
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
		"/repos/" + home + "/issues/1":                              fmt.Sprintf(`{"number": 1, "title": %q, "state": "open", "html_url": "https://github.com/%s/issues/1", "user": {"login": %q}}`, Title, home, Owner),
		"/repos/" + home + "/issues/1/comments?page=1&per_page=100": fmt.Sprintf(`[{"id": 1, "user": {"login": %q}, "body": "a comment", "updated_at": "2026-11-22T08:00:00Z"}]`, Owner),
	}
	created := map[string]string{
		"/repos/" + home + "/issues":            `{"number": 1, "html_url": "https://github.com/` + home + `/issues/1"}`,
		"/repos/" + home + "/issues/1/comments": `{"id": 1, "html_url": "https://github.com/` + home + `/issues/1#issuecomment-1"}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		if r.Method == http.MethodPost {
			data, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			s.posted = append(s.posted, path+" "+string(data))
			s.mu.Unlock()
			answer, ok := created[path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, answer)
			return
		}
		body, ok := bodies[strings.ToLower(path)]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Posted answers each write the server took, as <path> <JSON body>, in order.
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
// of owner/repo there. Its hot test reaches GitHub itself so, and skips the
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
// issue_read of an issue with its number and the title Title, any other
// tool with its input. A step no answer reaches fails within 10s, not 60m.
func Session(f *kerntest.Fake) error {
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
		if s.Tool == "issue_read" {
			answer = map[string]any{"number": s.Input["issue_number"], "title": Title}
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
