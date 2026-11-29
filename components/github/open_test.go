package github_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"kern/v4/components/github"
	"kern/v4/index"
)

// opener is another component, which lists a repository's open work through
// the component's verb open-list alone: `open OWNER REPO` shows the issue and
// pull request numbers it is answered.
var opener = func() *index.Component {
	open := index.Request[github.OpenRef, github.Open]("open", "Lists a repository's open issues and pull requests.")
	numbers := func(items []any) string {
		out := []string{}
		for _, item := range items {
			out = append(out, fmt.Sprint(item.(map[string]any)["number"]))
		}
		return strings.Join(out, " ")
	}
	return index.Declare("opener", "Lists open work through the github component.", open,
		index.Command(index.CommandDecl{
			Name: "open", Usage: "open OWNER REPO", Summary: "List one repository's open work.", Help: "Shows the numbers it lists.",
			Group: "Fixtures", Class: index.Batch,
		}, func(_ struct{}, args []string) (index.Result, error) {
			return index.Result{Requests: []index.Ask{open.Ask(github.OpenRef{Owner: args[0], Repo: args[1]})}, Then: func(a []any) (index.Result, error) {
				o := open.Answer(a[0])
				return index.Result{Text: fmt.Sprintf("issues [%s] pulls [%s], read %s checked %s via %s",
					numbers(o.Issues), numbers(o.Pulls), o.Read.Format(time.TimeOnly), o.Checked.Format(time.TimeOnly), o.Via)}, nil
			}}, nil
		}),
	)
}()

func openWiringSrc(config string) string {
	return fmt.Sprintf(`
[instances.github]
component = "github"
config = { %s }

[instances.opener]
component = "opener"

[wires]
"github.second" = "built-in"
"github.open-lists" = "github/open-lists/<key>"
"github.outbox" = "github/outbox/<key>"
"opener.open" = "github.open-list"
`, config)
}

// The REST paths of the cheap check and of both open lists, as the fake reads them.
const (
	openCheck  = "/repos/alice/demo/issues?direction=desc&per_page=1&sort=updated&state=all"
	openIssues = "/repos/alice/demo/issues?page=1&per_page=100&state=open"
	openPulls  = "/repos/alice/demo/pulls?page=1&per_page=100&state=open"
)

// The token backend lists a repository's open issues and pull requests
// whole, the issues without the pull requests GitHub's issues list holds.
// The refresh sends the cheap check alone while it answers 304, and reads
// the lists again once it changes.
func TestOpenListChecksCheaplyBeforeItReadsAgain(t *testing.T) {
	t.Parallel()
	f, srv := newFake(t)
	f.bodies[openCheck] = `[{"number": 12, "updated_at": "2026-11-13T08:00:00Z"}]`
	f.bodies[openIssues] = `[{"number": 12}, {"number": 11, "pull_request": {"url": "x"}}, {"number": 9}]`
	f.bodies[openPulls] = `[{"number": 11}]`
	clk := &clock{now: nine}
	b := newBeat()
	ix, err := index.Start(beating(t, openWiringSrc(fmt.Sprintf(`api = %q`, srv.URL))),
		github.New(github.Options{Proxy: noProxy, Clock: clk, Token: token(""), Cloud: notCloud, Go: func(fn func()) { fn() }}).Component, opener, b.component)
	if err != nil {
		t.Fatal(err)
	}
	b.at(t, 0)
	r, err := ix.Call("open", "Alice", "demo")
	if err != nil || r.Text != "issues [12 9] pulls [11], read 09:00:00 checked 09:00:00 via token" {
		t.Fatalf("open answers %q, %v, and wants both lists whole", r.Text, err)
	}
	if asked, _ := f.log(); fmt.Sprint(asked) != fmt.Sprint([]string{openCheck, openIssues, openPulls}) {
		t.Fatalf("GitHub was asked %q, and wants the check, then each list", asked)
	}
	o := readName[github.Open](t, ix, "github/open-lists/alice.demo")
	if o.Repo != "alice/demo" || o.Via != github.Token || len(o.Issues) != 2 || len(o.Pulls) != 1 {
		t.Fatalf("the open list is %+v", o)
	}

	before, _ := f.log()
	clk.move(2 * time.Minute)
	b.at(t, 120)
	asked, answered := f.log()
	if again := fmt.Sprint(asked[len(before):]); !strings.HasPrefix(again, "["+openCheck+` "`) || len(asked)-len(before) != 1 || answered[len(answered)-1] != 304 {
		t.Fatalf("the refresh asked %s answered %v, and wants the check alone, with its ETag, answered 304", again, answered[len(before):])
	}
	if o := readName[github.Open](t, ix, "github/open-lists/alice.demo"); o.Read != nine || o.Checked != nine.Add(2*time.Minute) {
		t.Fatalf("after an unchanged check the open list is read %s checked %s, and wants read at 09:00 and checked at 09:02", o.Read, o.Checked)
	}

	f.mu.Lock()
	f.bodies[openCheck] = `[{"number": 14, "updated_at": "2026-11-13T09:01:00Z", "state": "open"}]`
	f.bodies[openIssues] = `[{"number": 14}, {"number": 12}, {"number": 11, "pull_request": {"url": "x"}}, {"number": 9}]`
	f.mu.Unlock()
	before, _ = f.log()
	clk.move(2 * time.Minute)
	b.at(t, 240)
	asked, answered = f.log()
	if got := fmt.Sprint(answered[len(before):]); got != "[200 200 304]" || len(asked)-len(before) != 3 {
		t.Fatalf("the refresh after a change was answered %s for %q, and wants the check and the issues read anew and the pulls 304", got, asked[len(before):])
	}
	r, err = ix.Call("open", "alice", "demo")
	if err != nil || r.Text != "issues [14 12 9] pulls [11], read 09:04:00 checked 09:04:00 via token" {
		t.Fatalf("open after a change answers %q, %v", r.Text, err)
	}
}

// Through the relay both lists go out at once as outbox steps, the read
// failing naming both tool calls; once the session's answers land, the next
// read answers both from what it holds, younger than refresh, without asking.
func TestOpenListAsksBothListsThroughTheRelay(t *testing.T) {
	t.Parallel()
	clk := &clock{now: nine}
	ix, err := index.Start(mustWiring(t, openWiringSrc(``)), github.New(github.Options{Clock: clk, Token: noToken}).Component, opener)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ix.Call("open", "alice", "demo")
	if err == nil || !strings.Contains(err.Error(), "run the GitHub tool list_issues") || !strings.Contains(err.Error(), "run the GitHub tool list_pull_requests") {
		t.Fatalf("open answers %v, and wants both tool calls named", err)
	}
	issues := readName[github.Step](t, ix, "github/outbox/issue-list.alice.demo.open")
	pulls := readName[github.Step](t, ix, "github/outbox/pull-list.alice.demo.open")
	clk.move(time.Second)
	if err := ix.Hear(github.PostToolUse, toolUse("mcp__github__list_issues", issues.Input, issuesPage([]int{12, 9}, ""))); err != nil {
		t.Fatal(err)
	}
	if err := ix.Hear(github.PostToolUse, toolUse("mcp__github__list_pull_requests", pulls.Input, numbered(11, 1, "number"))); err != nil {
		t.Fatal(err)
	}
	clk.move(time.Second)
	r, err := ix.Call("open", "alice", "demo")
	if err != nil || r.Text != "issues [12 9] pulls [11], read 09:00:01 checked 09:00:02 via relay" {
		t.Fatalf("open answers %q, %v, and wants both lists from what the relay holds", r.Text, err)
	}
	if o := readName[github.Open](t, ix, "github/open-lists/alice.demo"); o.Via != github.Relay || len(o.Issues) != 2 {
		t.Fatalf("the open list is %+v", o)
	}
}

// A read names its repository.
func TestOpenListIsChecked(t *testing.T) {
	t.Parallel()
	ix, err := index.Start(mustWiring(t, openWiringSrc(``)), github.New(github.Options{Token: noToken}).Component, opener)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Call("open", "alice", ""); err == nil || !strings.Contains(err.Error(), "names the owner and the repository") {
		t.Fatalf("open without a repository answers %v", err)
	}
	if got := github.OpenKey(github.OpenRef{Owner: "Alice", Repo: "Demo"}); got != "alice.demo" {
		t.Fatalf("the key is %q", got)
	}
}

func mustWiring(t *testing.T, src string) index.Wiring {
	t.Helper()
	w, err := index.ParseWiring([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return w
}
