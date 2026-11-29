package github_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"kern/v4/components/github"
	"kern/v4/index"
)

// sinceNewest is the path of the cheap check's second request for issue 7 of
// alice/demo: its comments updated since at, as the fake holds it.
func sinceNewest(at string) string {
	return strings.ToLower("/repos/alice/demo/issues/7/comments?per_page=100&since=" + strings.ReplaceAll(at, ":", "%3A"))
}

// A thread refreshes with its cheap check, the issue and the comments
// updated since the newest it holds, each with its own ETag: while both
// answer 304 no page is read, however many the thread holds. An edit moves
// the second, a deleted comment the first, and either reads every page
// again; a read that fails forgets the check, so the next one reads again.
func TestATokenThreadRefreshesWithItsCheapCheck(t *testing.T) {
	t.Parallel()
	f, api := pagedFake(t)
	clk := &clock{now: nine}
	b := newBeat()
	ix, err := index.Start(beating(t, listWiringSrc(fmt.Sprintf(`api = %q`, api))),
		github.New(github.Options{Proxy: noProxy, Clock: clk, Token: token(""), Cloud: notCloud, Go: func(fn func()) { fn() }}).Component, lister, b.component)
	if err != nil {
		t.Fatal(err)
	}
	b.at(t, 0)
	if r, err := ix.Call("comments", "alice", "demo", "7"); err != nil || !strings.HasPrefix(r.Text, "[101 102 103]") {
		t.Fatalf("comments answers %q, %v", r.Text, err)
	}
	second := 0
	refresh := func() ([]string, string) {
		t.Helper()
		asked, answered := f.log()
		clk.move(2 * time.Minute)
		second += 120
		b.at(t, second)
		nowAsked, nowAnswered := f.log()
		return nowAsked[len(asked):], fmt.Sprint(nowAnswered[len(answered):])
	}
	page1, page2 := "/repos/alice/demo/issues/7/comments?page=1&per_page=100", "/repos/alice/demo/issues/7/comments?page=2&per_page=100"

	// The first refresh fills the check's ETags; the next costs two 304s.
	if _, got := refresh(); got != "[200 200 304 304]" {
		t.Fatalf("the first refresh was answered %s, and wants the check filled and both pages 304", got)
	}
	asked, got := refresh()
	if got != "[304 304]" || len(asked) != 2 || !strings.HasPrefix(asked[0], "/repos/alice/demo/issues/7 ") || !strings.HasPrefix(strings.ToLower(asked[1]), sinceNewest("2026-11-13T08:20:00Z")+" ") {
		t.Fatalf("an unchanged thread's refresh asked %q, answered %s, and wants the check alone, both 304", asked, got)
	}
	if s := readName[github.Snapshot](t, ix, "github/comments/alice.demo.7"); s.Read != nine.Add(4*time.Minute) || len(s.Data.([]any)) != 3 {
		t.Fatalf("the checked thread is %+v, and wants its three comments read at 09:04", s)
	}

	// An edit of comment 103 moves the comments updated since 08:20.
	f.mu.Lock()
	f.bodies[page2] = `[{"id": 103, "updated_at": "2026-11-13T09:05:00Z", "body": "edited"}]`
	f.bodies[sinceNewest("2026-11-13T08:20:00Z")] = `[{"id": 102, "updated_at": "2026-11-13T08:20:00Z"}, {"id": 103, "updated_at": "2026-11-13T09:05:00Z"}]`
	f.bodies[sinceNewest("2026-11-13T09:05:00Z")] = `[{"id": 103, "updated_at": "2026-11-13T09:05:00Z"}]`
	f.mu.Unlock()
	if _, got := refresh(); got != "[304 200 304 200]" {
		t.Fatalf("the refresh after an edit was answered %s, and wants the check changed and page 2 read again", got)
	}
	s := readName[github.Snapshot](t, ix, "github/comments/alice.demo.7")
	if edited := s.Data.([]any)[2].(map[string]any)["body"]; edited != "edited" {
		t.Fatalf("the thread after the edit is %+v", s)
	}
	refresh() // fills the ETag of the check since the edit
	if _, got := refresh(); got != "[304 304]" {
		t.Fatalf("the edited thread's refresh was answered %s, and wants the check alone", got)
	}

	// A deleted comment moves the issue's comment count; the read that
	// follows fails once, and the check it forgot reads the thread again.
	f.mu.Lock()
	f.bodies["/repos/alice/demo/issues/7"] = `{"number": 7, "title": "One issue", "state": "open", "comments": 2}`
	f.bodies[page1] = `[{"id": 101, "updated_at": "2026-11-13T08:00:00Z"}]`
	f.refuseAt[page1] = []func(http.ResponseWriter){func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }}
	f.mu.Unlock()
	if _, got := refresh(); got != "[200 304 -1]" {
		t.Fatalf("the refresh after a deletion was answered %s, and wants the check changed and page 1 refused", got)
	}
	asked, got = refresh()
	if got != "[200 200 200 304]" || strings.Contains(asked[0], `"`) || strings.Contains(asked[1], `"`) {
		t.Fatalf("the refresh after a failed read asked %q, answered %s, and wants the check sent without its ETags and the pages read", asked, got)
	}
	if s := readName[github.Snapshot](t, ix, "github/comments/alice.demo.7"); len(s.Data.([]any)) != 2 {
		t.Fatalf("the thread after the deletion is %+v, and wants two comments", s)
	}
}
