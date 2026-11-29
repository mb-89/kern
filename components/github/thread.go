package github

import (
	"fmt"
	"net/url"
	"strconv"
)

// threadCheck is the cheap check of an issue's or a pull request's comments,
// held as items: the issue itself, whose comment count moves with every
// comment added or deleted, and the comments updated since the newest update
// the items hold, which an edit or an added comment changes. Each answers 304
// to its own ETag while nothing moved, which costs no quota.
func threadCheck(r Ref, items []any) []string {
	base := fmt.Sprintf("%s/issues/%d", repoPath(r.Owner, r.Repo), r.Number)
	q := url.Values{"per_page": {strconv.Itoa(perPage)}}
	if since := newestUpdate(items); since != "" {
		q.Set("since", since)
	}
	return []string{base, base + "/comments?" + q.Encode()}
}

// newestUpdate is the latest updated_at the comments hold, "" where they hold none.
func newestUpdate(items []any) string {
	newest := ""
	for _, item := range items {
		m, _ := item.(map[string]any)
		if at, _ := m["updated_at"].(string); at > newest { // RFC 3339 in UTC sorts as text
			newest = at
		}
	}
	return newest
}

// threadToken reads a thread through REST. Where it holds the thread and the
// cheap check finds it current, it answers it as it stands, read now, and
// reads no page; else it reads every page, each with its ETag. The check runs
// before the pages, so a comment that moves while they are read changes the
// next check; a thread not held is read without one, and a read that fails forgets the check, so it never stands for a
// thread not read. The refresh runs the same, so an unchanged thread costs it
// two requests and no quota, however many pages it holds.
func (g *GitHub) threadToken(rest *rest, r Ref) (Snapshot, error) {
	ob := outboxKey(comments, r)
	g.mu.Lock()
	prev, held := g.last[ob].(Snapshot)
	g.mu.Unlock()
	items, _ := prev.Data.([]any)
	check := threadCheck(r, items)
	same := held // a thread not held is read, unchecked
	for i := 0; held && i < len(check); i++ {
		unchanged, err := rest.unchanged(check[i])
		if err != nil {
			rest.forget(check)
			return Snapshot{}, fmt.Errorf("github %s %s: the check: %w", comments.verb, Key(r), err)
		}
		same = same && unchanged
	}
	data := prev.Data
	if !same {
		var err error
		if data, err = rest.read(comments, r); err != nil {
			rest.forget(check)
			return Snapshot{}, fmt.Errorf("github %s %s: %w", comments.verb, Key(r), err)
		}
	}
	s := Snapshot{Repo: repoOf(r.Owner, r.Repo), Number: r.Number, Read: g.o.Clock.Now().UTC(), Via: rest.via, Data: data}
	g.mu.Lock()
	g.held[ob] = func() { _, _ = g.threadToken(rest, r) }
	g.mu.Unlock()
	return s, g.land(ob, commentsOut.At(Key(r), s), s)
}
