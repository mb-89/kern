package github

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OpenRef is what the verb open-list asks: one repository.
type OpenRef struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
}

// Open is what the verb open-list answers, and what stands in open-lists: a
// repository's open issues and open pull requests, every page of each, when
// they were read, when the cheap check last found them current, and through
// which backend. Issues and Pulls hold each item as that backend read it, as
// a List's Data does; Issues holds no pull request.
type Open struct {
	Repo    string    `json:"repo"`
	Read    time.Time `json:"read"`
	Checked time.Time `json:"checked"`
	Via     string    `json:"via"`
	Issues  []any     `json:"issues"`
	Pulls   []any     `json:"pulls"`
}

// OpenKey is the key an open list stands at in open-lists: <owner>.<repo>, in lower case.
func OpenKey(r OpenRef) string { return strings.ToLower(r.Owner) + "." + strings.ToLower(r.Repo) }

// openVerb is the verb open-list, and the first part of its outbox key.
const openVerb = "open-list"

func openOutboxKey(r OpenRef) string { return openVerb + "." + OpenKey(r) }

// checkPath is the cheap check of a repository's open lists: its issues and
// pull requests in every state, the one updated last, one item. Any change
// to one, opened, closed, edited, labelled or commented, makes it the one
// updated last, so the page's ETag changes; an unchanged page answers 304,
// which costs no quota and reads no list page.
func checkPath(r OpenRef) string {
	q := url.Values{"state": {"all"}, "sort": {"updated"}, "direction": {"desc"}, "per_page": {"1"}}
	return repoPath(r.Owner, r.Repo) + "/issues?" + q.Encode()
}

// open answers one open-list read through the backend chosen at start.
func (g *GitHub) open(r OpenRef) (Open, error) {
	if r.Owner == "" || r.Repo == "" {
		return Open{}, fmt.Errorf("github %s: a read names the owner and the repository, not %+v", openVerb, r)
	}
	g.mu.Lock()
	backend, rest := g.backend, g.rest
	g.mu.Unlock()
	switch backend {
	case Token, Proxy:
		return g.openToken(rest, r)
	case Relay:
		return g.openRelay(r)
	}
	return Open{}, fmt.Errorf("github %s: the component has not started", openVerb)
}

// openToken sends the cheap check first: where it answers 304 and the open
// lists stand, it answers them as they stand, checked now; else it reads both
// lists, every page with its ETag. It holds the read for the refresh, which
// runs the same check, so an unchanged repository costs the refresh one
// request and no quota.
func (g *GitHub) openToken(rest *rest, r OpenRef) (Open, error) {
	ob := openOutboxKey(r)
	same, err := rest.unchanged(checkPath(r))
	if err != nil {
		return Open{}, fmt.Errorf("github %s %s: the check: %w", openVerb, OpenKey(r), err)
	}
	now := g.o.Clock.Now().UTC()
	g.mu.Lock()
	prev, held := g.last[ob].(Open)
	g.mu.Unlock()
	o := prev
	if !same || !held {
		ref := ListRef{Owner: r.Owner, Repo: r.Repo, State: "open"}
		o = Open{Repo: repoOf(r.Owner, r.Repo), Read: now, Via: rest.via}
		if o.Issues, err = rest.listPages(issueLists, ref); err == nil {
			o.Pulls, err = rest.listPages(pullLists, ref)
		}
		if err != nil {
			return Open{}, fmt.Errorf("github %s %s: %w", openVerb, OpenKey(r), err)
		}
	}
	o.Checked = now
	g.mu.Lock()
	g.held[ob] = func() { _, _ = g.openToken(rest, r) }
	g.mu.Unlock()
	return o, g.land(ob, openListsOut.At(OpenKey(r), o), o)
}

// openRelay asks both open lists through the relay at once, so both tool
// calls stand in the outbox; a list younger than refresh is answered as it
// stands, which is the relay's cheap check.
func (g *GitHub) openRelay(r OpenRef) (Open, error) {
	ref := ListRef{Owner: r.Owner, Repo: r.Repo, State: "open"}
	var got [2]List
	var errs [2]error
	var wg sync.WaitGroup
	for i, l := range lists {
		wg.Add(1)
		go func() { defer wg.Done(); got[i], errs[i] = g.list(l, ref) }()
	}
	wg.Wait()
	var failed []string
	for _, err := range errs {
		if err != nil {
			failed = append(failed, err.Error())
		}
	}
	if len(failed) > 0 {
		return Open{}, fmt.Errorf("github %s %s: %s", openVerb, OpenKey(r), strings.Join(failed, "; "))
	}
	read := got[0].Read
	if got[1].Read.Before(read) {
		read = got[1].Read
	}
	o := Open{Repo: repoOf(r.Owner, r.Repo), Read: read, Checked: g.o.Clock.Now().UTC(), Via: Relay, Issues: got[0].Data, Pulls: got[1].Data}
	return o, g.land(openOutboxKey(r), openListsOut.At(OpenKey(r), o), o)
}
