package host

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/nats-io/nats.go"
	"kern/v4/bus"
	"kern/v4/index"
)

// The roots: the folders the host of each MCP session opened, as its client
// answers roots/list, so a component finds its work in each of them. The
// core holds them per session, beside the session's lease, and they end with
// that lease.
const (
	// RootsName reads every leased session's roots as one list of absolute
	// paths, sorted and once each, and the empty list while none stands. No
	// instance writes it.
	RootsName = "mcp/roots"
	// RootsSubject writes a session's roots and answers them (Roots,
	// RootsRecord). It writes only for a session that holds a lease, since its
	// roots end with that lease.
	RootsSubject = bus.Call + "core.roots"
)

// Roots is the body of call.core.roots: the session and its roots, each an
// absolute path, which take the place of its last ones; none clears them.
type Roots struct {
	Session string   `json:"session_id"`
	Roots   []string `json:"roots"`
}

// RootsRecord is what call.core.roots answers: the name's paths as they
// stand after the write, or why it wrote nothing.
type RootsRecord struct {
	Session string   `json:"session_id"`
	Roots   []string `json:"roots"`
	Error   string   `json:"error,omitempty"`
}

// rootsName refuses a wiring whose instance writes the core's own name.
func (c *Core) rootsName() error {
	if inst, ok := c.writer[RootsName]; ok {
		return fmt.Errorf("instance %s writes %s, and the core alone writes it", inst, RootsName)
	}
	return nil
}

// allRoots answers every session's roots, sorted and once each; the caller
// holds c.mu.
func (c *Core) allRoots() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, roots := range c.roots {
		for _, r := range roots {
			if !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	sort.Strings(out)
	return out
}

// readRoots answers get.mcp/roots.
func (c *Core) readRoots(m *nats.Msg) {
	c.mu.Lock()
	roots := c.allRoots()
	c.mu.Unlock()
	c.reply(m, NameValue{Name: RootsName, Value: roots, Provided: len(roots) > 0, Revision: c.ix.Snapshot().Revision()})
}

// writeRoots answers call.core.roots.
func (c *Core) writeRoots(m *nats.Msg) {
	var r Roots
	refuse := func(format string, a ...any) {
		c.reply(m, RootsRecord{Session: r.Session, Roots: []string{}, Error: fmt.Sprintf(format, a...)})
	}
	if err := json.Unmarshal(m.Data, &r); err != nil || r.Session == "" {
		refuse("%s: the body is no {\"session_id\": <id>, \"roots\": [<absolute path>]}: %s", RootsSubject, m.Data)
		return
	}
	if !index.Key(r.Session) {
		refuse("%s: the session %q is no key", RootsSubject, r.Session)
		return
	}
	for _, p := range r.Roots {
		if !filepath.IsAbs(p) {
			refuse("%s: the root %q is no absolute path", RootsSubject, p)
			return
		}
	}
	c.event()
	c.mu.Lock()
	if _, held := c.sessions[r.Session]; !held {
		c.mu.Unlock()
		refuse("%s: the session %s holds no lease, and its roots would outlive it: take the lease first (%s or a hook event)", RootsSubject, r.Session, LeaseSubject)
		return
	}
	if len(r.Roots) == 0 {
		delete(c.roots, r.Session)
	} else {
		c.roots[r.Session] = append([]string{}, r.Roots...)
	}
	roots := c.allRoots()
	c.mu.Unlock()
	c.reply(m, RootsRecord{Session: r.Session, Roots: roots})
}
