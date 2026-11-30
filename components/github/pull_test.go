package github_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"kern/v4/components/github"
	"kern/v4/components/github/githubtest"
	"kern/v4/index"
	"kern/v4/waiting"
)

// pullWriter is another component that opens and updates a pull request
// through the verbs pull-create and pull-update, in JSON, as SE's delivery
// does: its commands send what they are given and say the answer.
var pullWriter = func() *index.Component {
	open := index.JSONRequest("open", "Opens a pull request.", github.PullCreateShape, github.WrittenShape)
	update := index.JSONRequest("update", "Updates a pull request.", github.PullUpdateShape, github.WrittenShape)
	command := func(name string, port *index.RequestPort[any, any]) index.Part {
		return index.Command(index.CommandDecl{Name: name, Usage: name + " JSON", Summary: "Write one.", Help: "Sends it.", Group: "Fixtures", Class: index.Batch, Writes: true, MCP: "Writes."},
			func(_ struct{}, args []string) (index.Result, error) {
				var ask any
				if err := json.Unmarshal([]byte(args[0]), &ask); err != nil {
					return index.Result{}, err
				}
				return index.Result{Requests: []index.Ask{port.Ask(ask)}, Then: func(ans []any) (index.Result, error) {
					var w github.Written
					if err := index.Recode(ans[0], &w); err != nil {
						return index.Result{}, err
					}
					return index.Result{Text: fmt.Sprintf("%s#%d %s via %s", w.Repo, w.Number, w.URL, w.Via)}, nil
				}}, nil
			})
	}
	return index.Declare("puller", "Opens and updates pull requests through the github component.", open, update,
		command("pull open", open), command("pull update", update))
}()

// pulling starts the component with config beside pullWriter, its ports
// bound to the verbs pull-create and pull-update, and beside the fake
// template component accept, its port template-accept bound to that
// component's verb accept.
func pulling(t *testing.T, o github.Options, config string, accept *acceptor) (*github.GitHub, *index.Index) {
	t.Helper()
	g := github.New(o)
	w, err := index.ParseWiring([]byte(`
[instances.github]
component = "github"
config = { ` + config + ` }

[instances.puller]
component = "puller"

[instances.template]
component = "template"

[wires]
"github.second" = "built-in"
"github.template-accept" = "template.accept"
"puller.open" = "github.pull-create"
"puller.update" = "github.pull-update"
`))
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Start(w, g.Component, pullWriter, accept.component())
	if err != nil {
		t.Fatal(err)
	}
	return g, ix
}

// The body the cases open and update with: every byte must reach GitHub as it
// stands, and it is over MatchTextMax, as a field report is.
var (
	reportBody = odd + "\n" + strings.Repeat("A field report line, kept as it stands.\n", 8)
	editedBody = reportBody + "\n## Evidence\n\nthe second delivery\n"
)

// refusedPulls are pull writes nothing may reach GitHub from: a filled
// template the template component refuses, and the free title or body the
// verbs no longer take, each named in the verb's error.
func refusedPulls() []struct{ command, ask, want string } {
	free := map[string]any{"template": "report", "document": "not made by fill", "title": "t"}
	return []struct{ command, ask, want string }{
		{"pull open", mustJSON(map[string]any{"owner": "owner", "repo": "repo", "head": "a-branch", "base": "main", "filled": free}), "fill template report"},
		{"pull update", mustJSON(map[string]any{"owner": "owner", "repo": "repo", "number": 3, "filled": free}), "fill template report"},
		{"pull open", mustJSON(map[string]any{"owner": "owner", "repo": "repo", "head": "a-branch", "base": "main", "title": "t", "filled": fillOf("report", "t", "d")}), `sets "title"`},
		{"pull open", mustJSON(map[string]any{"owner": "owner", "repo": "repo", "head": "a-branch", "base": "main", "body": "b", "filled": fillOf("report", "t", "d")}), `sets "body"`},
		{"pull update", mustJSON(map[string]any{"owner": "owner", "repo": "repo", "number": 3, "title": "t", "filled": fillOf("report", "t", "d")}), `sets "title"`},
		{"pull update", mustJSON(map[string]any{"owner": "owner", "repo": "repo", "number": 3, "body": "", "filled": fillOf("report", "", "d")}), `sets "body"`},
	}
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// The acceptance: on the token and on the proxy, against githubtest's fake
// REST server, a filled template the template component refuses and a free
// title or body reach GitHub not at all; then pull-create opens a pull
// request from head into base with the title and the document the template
// component accepted, as they stand, and pull-update updates its body alone,
// by PATCH, from a filled template without a title; each answers the pull
// request, its link and the backend.
func TestThePullVerbsOpenAndUpdateOverREST(t *testing.T) {
	t.Parallel()
	for _, backend := range []string{github.Token, github.Proxy} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()
			srv := githubtest.NewServer(t)
			o := github.Options{Clock: &clock{now: nine}, Token: token(""), Cloud: notCloud}
			config := fmt.Sprintf(`backend = "token", api = %q`, srv.URL)
			var p *fakeProxy
			if backend == github.Proxy {
				to, err := url.Parse(srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				rest := httputil.NewSingleHostReverseProxy(to)
				var proxy func(*http.Request) (*url.URL, error)
				p, proxy = newProxy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/rate_limit" {
						fmt.Fprint(w, `{"resources": {"core": {"limit": 5000, "remaining": 4999}}}`)
						return
					}
					rest.ServeHTTP(w, r)
				}), true)
				o.Token, o.Proxy = noToken, proxy
				config = fmt.Sprintf(`backend = "proxy", api = %q`, api)
			}
			accept := &acceptor{}
			g, ix := pulling(t, o, config, accept)
			for _, c := range refusedPulls() {
				if _, err := ix.Call(c.command, c.ask); err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("%s %s answers %v, and wants %q", c.command, c.ask, err, c.want)
				}
			}
			if sent := srv.Posted(); len(sent) != 0 {
				t.Fatalf("GitHub was sent %q by refused pull writes, and wants nothing", sent)
			}
			ask := map[string]any{"owner": "owner", "repo": "repo", "head": "a-branch", "base": "main", "filled": fillOf("report", "Pull — as it stands ", reportBody)}
			r, err := ix.Call("pull open", jsonOf(t, ask))
			if want := "owner/repo#3 https://github.com/owner/repo/pull/3 via " + backend; err != nil || r.Text != want {
				t.Fatalf("pull-create answers %q, %v, and wants %q", r.Text, err, want)
			}
			r, err = ix.Call("pull update", jsonOf(t, map[string]any{"owner": "owner", "repo": "repo", "number": 3, "filled": fillOf("report", "", editedBody)}))
			if want := "owner/repo#3 https://github.com/owner/repo/pull/3 via " + backend; err != nil || r.Text != want {
				t.Fatalf("pull-update answers %q, %v, and wants %q", r.Text, err, want)
			}
			sent := srv.Posted()
			wantOpen, _ := json.Marshal(map[string]any{"base": "main", "body": reportBody, "head": "a-branch", "title": "Pull — as it stands "})
			wantEdit, _ := json.Marshal(map[string]any{"body": editedBody})
			if len(sent) != 2 || sent[0] != "/repos/owner/repo/pulls "+string(wantOpen) || sent[1] != "PATCH /repos/owner/repo/pulls/3 "+string(wantEdit) {
				t.Fatalf("GitHub was sent %q, and wants the pull request opened and its body alone updated, byte for byte", sent)
			}
			asked := accept.requests()
			if n := len(asked); n < 2 || asked[n-2].Target != "github pull-create" || asked[n-1].Target != "github pull-update" {
				t.Fatalf("the template component was asked %+v, and wants github pull-create, then github pull-update", asked)
			}
			if g.Outbox() != "" {
				t.Fatalf("a pull write over REST asked %q, and wants no step", g.Outbox())
			}
			if p != nil {
				seen := strings.Join(p.log(), "\n")
				if !strings.Contains(seen, "POST api.github.test/repos/owner/repo/pulls") || !strings.Contains(seen, "PATCH api.github.test/repos/owner/repo/pulls/3") || strings.Contains(seen, "own Authorization") {
					t.Fatalf("the proxy saw %q, and wants both writes with no Authorization of kern's own", seen)
				}
			}
		})
	}
}

// The acceptance: through the relay, a refused filled template and a free
// title or body stand no step; pull-create is a step of the session's
// create_pull_request and pull-update of its update_pull_request, each with
// the title and the document the template component accepted, as they
// stand; githubtest's session answers them as GitHub's MCP server does, and
// each verb answers the pull request and its link. A body over MatchTextMax
// takes no part in the match, so the session's copy answers the step though
// it may differ in a byte.
func TestThePullVerbsOpenAndUpdateThroughTheRelay(t *testing.T) {
	t.Parallel()
	g, ix := pulling(t, github.Options{Clock: &clock{now: nine}, Token: noToken, Cloud: notCloud}, `step-wait = "10s"`, &acceptor{})
	done := make(chan called, 1)
	for _, c := range refusedPulls() {
		go func() {
			r, err := ix.Call(c.command, c.ask)
			done <- called{r, err}
		}()
		// A write that is not refused stands a step and waits for it: it
		// fails here, not when the step's wait runs out.
		var answered called
		waiting.Until(t, "the refusal or a step", func() bool {
			select {
			case answered = <-done:
				return true
			default:
				return g.Outbox() != ""
			}
		})
		if told := g.Outbox(); told != "" {
			t.Fatalf("%s %s stands %q in the outbox, and wants it refused with no step", c.command, c.ask, told)
		}
		if err := answered.err; err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s %s answers %v, and wants %q", c.command, c.ask, err, c.want)
		}
	}
	go func() {
		r, err := ix.Call("pull open", jsonOf(t, map[string]any{"owner": "alice", "repo": "demo", "head": "a-branch", "base": "main", "draft": true, "filled": fillOf("report", "relay-pulls", reportBody)}))
		done <- called{r, err}
	}()
	told := waitOutbox(t, g, "create_pull_request")
	for _, want := range []string{`"head":"a-branch"`, `"base":"main"`, `"title":"relay-pulls"`, `"draft":true`, `open the pull request "relay-pulls" from a-branch into main in alice/demo, from template report`} {
		if !strings.Contains(told, want) {
			t.Fatalf("the relay tells %q, and wants %s", told, want)
		}
	}
	input := map[string]any{"owner": "alice", "repo": "demo", "head": "a-branch", "base": "main", "title": "relay-pulls", "body": reportBody + " ", "draft": true}
	if err := ix.Hear(github.PostToolUse, toolUse("mcp__github__create_pull_request", input, `{"id": "4005", "url": "https://github.com/alice/demo/pull/5"}`)); err != nil {
		t.Fatal(err)
	}
	if c := <-done; c.err != nil || c.r.Text != "alice/demo#5 https://github.com/alice/demo/pull/5 via relay" {
		t.Fatalf("pull-create through the relay answers %q, %v, and wants pull request 5", c.r.Text, c.err)
	}

	go func() {
		r, err := ix.Call("pull update", jsonOf(t, map[string]any{"owner": "alice", "repo": "demo", "number": 5, "filled": fillOf("report", "", editedBody)}))
		done <- called{r, err}
	}()
	told = waitOutbox(t, g, "update_pull_request")
	if !strings.Contains(told, `"pullNumber":5`) || strings.Contains(told, `"title"`) || !strings.Contains(told, "update pull request alice/demo#5, from template report") {
		t.Fatalf("the relay tells %q, and wants update_pull_request of pull request 5 with its body alone", told)
	}
	edit := map[string]any{"owner": "alice", "repo": "demo", "pullNumber": 5, "body": editedBody}
	if err := ix.Hear(github.PostToolUse, toolUse("mcp__github__update_pull_request", edit, `{"id": "4005", "url": "https://github.com/alice/demo/pull/5"}`)); err != nil {
		t.Fatal(err)
	}
	if c := <-done; c.err != nil || c.r.Text != "alice/demo#5 https://github.com/alice/demo/pull/5 via relay" {
		t.Fatalf("pull-update through the relay answers %q, %v, and wants pull request 5", c.r.Text, c.err)
	}
}

// A pull write that names no head or base, an update that names no number
// above 0, a filled template without the title a pull request needs, and a
// key the verb does not take are refused before anything reaches GitHub.
func TestAPullWriteWithoutWhatItNeedsIsRefused(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t)
	_, ix := pulling(t, github.Options{Clock: &clock{now: nine}, Token: token(""), Cloud: notCloud}, fmt.Sprintf(`backend = "token", api = %q`, srv.URL), &acceptor{})
	f := jsonOf(t, fillOf("report", "t", "d"))
	for _, c := range []struct{ command, ask, want string }{
		{"pull open", `{"owner": "owner", "repo": "repo", "base": "main", "filled": ` + f + `}`, "names the owner, the repository, its head and its base"},
		{"pull open", `{"owner": "owner", "repo": "repo", "head": "h", "base": "main", "filled": ` + jsonOf(t, fillOf("report", "", "d")) + `}`, "has no title"},
		{"pull open", `{"owner": "owner", "repo": "repo", "head": "h", "base": "main", "filled": ` + f + `, "labels": ["work"]}`, `unknown field "labels"`},
		{"pull update", `{"owner": "owner", "repo": "repo", "number": 0, "filled": ` + f + `}`, "a number above 0"},
		{"pull update", `{"owner": "owner", "repo": "repo", "number": 3, "filled": ` + f + `, "state": "closed"}`, `unknown field "state"`},
	} {
		if _, err := ix.Call(c.command, c.ask); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s answers %v, and wants %q", c.command, c.ask, err, c.want)
		}
	}
	if sent := srv.Posted(); len(sent) != 0 {
		t.Fatalf("GitHub was sent %q, and wants nothing", sent)
	}
}
