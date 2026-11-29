package host

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/nats-io/nats.go"
	"kern/v4/bus"
	"kern/v4/index"
)

// The session's guidance record (SE's docs/guidance.md "Once per session"):
// the guidance notes a session has been printed, each by its name and the
// digest of its text, so a tool prints each note once. The core holds it,
// beside the session's lease, and it ends with that lease.
const (
	// GuidanceFamily is the record's name family: session/<id>/guidance reads
	// the notes of the session <id> as a list of GuidanceNote, by name, and
	// the empty list while none stands. No instance writes it.
	GuidanceFamily = "session/<id>/guidance"
	// GuidanceSubject writes a session's record and answers it (Guidance,
	// GuidanceRecord). It writes only for a session that holds a lease, since
	// its record ends with that lease.
	GuidanceSubject = bus.Call + "core.guidance"
)

// GuidanceName is the name a session's guidance record reads as.
func GuidanceName(session string) string {
	return strings.Replace(GuidanceFamily, "<id>", session, 1)
}

// GuidanceNote is one note printed to a session: its name and the digest of its text.
type GuidanceNote struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// Guidance is the body of call.core.guidance: the session, whether its record
// is cleared first, as a compaction asks, and the notes it was printed, each
// taking its name's place. A body with neither reads the record.
type Guidance struct {
	Session string         `json:"session_id"`
	Clear   bool           `json:"clear,omitempty"`
	Notes   []GuidanceNote `json:"notes,omitempty"`
}

// GuidanceRecord is what call.core.guidance answers: the session's notes as
// they stand after the write, by name, or why it wrote nothing.
type GuidanceRecord struct {
	Session string         `json:"session_id"`
	Notes   []GuidanceNote `json:"notes"`
	Error   string         `json:"error,omitempty"`
}

// guidanceFamily refuses a wiring whose instance writes the core's own family.
func (c *Core) guidanceFamily() error {
	probe := GuidanceName("probe")
	for name, inst := range c.writer {
		if sameFamily(name, probe) {
			return fmt.Errorf("instance %s writes %s, and the core alone writes %s", inst, name, GuidanceFamily)
		}
	}
	return nil
}

// sameFamily says whether the family f holds the name.
func sameFamily(f, name string) bool {
	fs, ns := strings.Split(f, "/"), strings.Split(name, "/")
	if len(fs) != len(ns) {
		return false
	}
	for i, seg := range fs {
		if seg != ns[i] && !(strings.HasPrefix(seg, "<") && strings.HasSuffix(seg, ">")) {
			return false
		}
	}
	return true
}

// guidanceSession answers the session a name in the family reads, if it is one.
func guidanceSession(name string) (string, bool) {
	prefix, suffix, _ := strings.Cut(GuidanceFamily, "<id>")
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) || len(name) <= len(prefix)+len(suffix) {
		return "", false
	}
	id := name[len(prefix) : len(name)-len(suffix)]
	return id, index.Key(id)
}

// notes answers a session's record, by name; the caller holds c.mu.
func (c *Core) notes(session string) []GuidanceNote {
	out := []GuidanceNote{}
	for name, digest := range c.guidance[session] {
		out = append(out, GuidanceNote{Name: name, Digest: digest})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// readGuidance answers get.session/<id>/guidance.
func (c *Core) readGuidance(m *nats.Msg, name, session string) {
	c.mu.Lock()
	notes := c.notes(session)
	c.mu.Unlock()
	c.reply(m, NameValue{Name: name, Value: notes, Provided: len(notes) > 0, Revision: c.ix.Snapshot().Revision()})
}

// writeGuidance answers call.core.guidance.
func (c *Core) writeGuidance(m *nats.Msg) {
	var g Guidance
	refuse := func(format string, a ...any) {
		c.reply(m, GuidanceRecord{Session: g.Session, Notes: []GuidanceNote{}, Error: fmt.Sprintf(format, a...)})
	}
	if err := json.Unmarshal(m.Data, &g); err != nil || g.Session == "" {
		refuse("%s: the body is no {\"session_id\": <id>, \"notes\"?: [{\"name\", \"digest\"}], \"clear\"?: true}: %s", GuidanceSubject, m.Data)
		return
	}
	if !index.Key(g.Session) {
		refuse("%s: the session %q is no key of %s", GuidanceSubject, g.Session, GuidanceFamily)
		return
	}
	for _, n := range g.Notes {
		if n.Name == "" || n.Digest == "" {
			refuse("%s: each note takes a name and a digest, and %+v lacks one", GuidanceSubject, n)
			return
		}
	}
	c.event()
	c.mu.Lock()
	if _, held := c.sessions[g.Session]; !held && (g.Clear || len(g.Notes) > 0) {
		c.mu.Unlock()
		refuse("%s: the session %s holds no lease, and its record would outlive it: take the lease first (%s or a hook event)", GuidanceSubject, g.Session, LeaseSubject)
		return
	}
	if g.Clear {
		delete(c.guidance, g.Session)
	}
	if len(g.Notes) > 0 && c.guidance[g.Session] == nil {
		c.guidance[g.Session] = map[string]string{}
	}
	for _, n := range g.Notes {
		c.guidance[g.Session][n.Name] = n.Digest
	}
	notes := c.notes(g.Session)
	c.mu.Unlock()
	c.reply(m, GuidanceRecord{Session: g.Session, Notes: notes})
}
