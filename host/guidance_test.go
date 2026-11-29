package host_test

import (
	"strings"
	"testing"

	"kern/v4/bus"
	"kern/v4/host"
	"kern/v4/index"
)

// guidanceRead reads a session's guidance record as a name, get.<name>.
func guidanceRead(t *testing.T, c *host.Core, session string) host.NameValue {
	t.Helper()
	var v host.NameValue
	name := host.GuidanceName(session)
	ask(t, as(t, c, bus.Client), bus.Get+bus.Subject(name), map[string]string{"name": name}, &v)
	if v.Error != "" {
		t.Fatalf("get %s answers %q", name, v.Error)
	}
	return v
}

// notesOf reads a guidance name's value as its notes.
func notesOf(t *testing.T, v host.NameValue) map[string]string {
	t.Helper()
	list, ok := v.Value.([]any)
	if !ok {
		t.Fatalf("%s holds %#v, and wants a list of notes", v.Name, v.Value)
	}
	got := map[string]string{}
	for _, e := range list {
		m, _ := e.(map[string]any)
		name, _ := m["name"].(string)
		digest, _ := m["digest"].(string)
		got[name] = digest
	}
	return got
}

// A session's guidance record is the family session/<id>/guidance: a
// session that holds a lease writes the notes it printed on
// call.core.guidance, each by its name and its text's digest, reads them back
// as the name, and finds none once its lease ends.
func TestASessionsGuidanceRecordEndsWithItsLease(t *testing.T) {
	t.Parallel()
	c := served(t, host.Options{Clock: newClock()})
	client := as(t, c, bus.Client)
	var effect host.HookAnswer
	ask(t, client, bus.Hook+"SessionStart", map[string]string{"session_id": "s1"}, &effect)

	var rec host.GuidanceRecord
	ask(t, client, host.GuidanceSubject, host.Guidance{Session: "s1", Notes: []host.GuidanceNote{
		{Name: "tests-spawn-no-processes", Digest: "sha256:aa"},
		{Name: "flake-at-base", Digest: "sha256:bb"},
	}}, &rec)
	if rec.Error != "" || len(rec.Notes) != 2 || rec.Notes[0].Name != "flake-at-base" {
		t.Fatalf("call.core.guidance answers %+v, and wants both notes, by name", rec)
	}
	v := guidanceRead(t, c, "s1")
	got := notesOf(t, v)
	if !v.Provided || len(got) != 2 || got["tests-spawn-no-processes"] != "sha256:aa" || got["flake-at-base"] != "sha256:bb" {
		t.Fatalf("session/s1/guidance holds %v, and wants both notes with their digests", got)
	}

	// A note printed again with changed text takes its new digest; a read
	// writes nothing.
	ask(t, client, host.GuidanceSubject, host.Guidance{Session: "s1", Notes: []host.GuidanceNote{{Name: "flake-at-base", Digest: "sha256:cc"}}}, &rec)
	ask(t, client, host.GuidanceSubject, host.Guidance{Session: "s1"}, &rec)
	if len(rec.Notes) != 2 || rec.Notes[0].Digest != "sha256:cc" {
		t.Fatalf("call.core.guidance answers %+v, and wants flake-at-base at its new digest", rec)
	}

	// Another session's record is its own.
	if got := notesOf(t, guidanceRead(t, c, "s2")); len(got) != 0 {
		t.Fatalf("session/s2/guidance holds %v, and wants none", got)
	}

	ask(t, client, bus.Hook+host.SessionEnd, map[string]string{"session_id": "s1"}, &effect)
	v = guidanceRead(t, c, "s1")
	if got := notesOf(t, v); v.Provided || len(got) != 0 {
		t.Fatalf("session/s1/guidance holds %v once its lease ended, and wants none", got)
	}
}

// The lease the MCP door returns on call.core.lease ends the record too.
func TestTheLeaseSubjectsEndClearsTheRecord(t *testing.T) {
	t.Parallel()
	c := served(t, host.Options{Clock: newClock()})
	client := as(t, c, bus.Client)
	var got struct {
		Error string `json:"error"`
	}
	ask(t, client, host.LeaseSubject, host.Lease{Session: "door"}, &got)
	var rec host.GuidanceRecord
	ask(t, client, host.GuidanceSubject, host.Guidance{Session: "door", Notes: []host.GuidanceNote{{Name: "n", Digest: "d"}}}, &rec)
	if len(notesOf(t, guidanceRead(t, c, "door"))) != 1 {
		t.Fatalf("session/door/guidance holds no note after its write")
	}
	ask(t, client, host.LeaseSubject, host.Lease{Session: "door", End: true}, &got)
	if n := notesOf(t, guidanceRead(t, c, "door")); len(n) != 0 {
		t.Fatalf("session/door/guidance holds %v once call.core.lease returned the lease, and wants none", n)
	}
}

// A clear empties the record before the body's notes enter it, as a
// compaction asks; a session without a lease writes nothing, since its record
// would never end; a body without a session, or a note without a name or a
// digest, is refused.
func TestTheGuidanceRecordClearsAndRefuses(t *testing.T) {
	t.Parallel()
	c := served(t, host.Options{Clock: newClock()})
	client := as(t, c, bus.Client)
	var got struct {
		Error string `json:"error"`
	}
	ask(t, client, host.LeaseSubject, host.Lease{Session: "s1"}, &got)
	var rec host.GuidanceRecord
	ask(t, client, host.GuidanceSubject, host.Guidance{Session: "s1", Notes: []host.GuidanceNote{{Name: "a", Digest: "1"}, {Name: "b", Digest: "2"}}}, &rec)
	ask(t, client, host.GuidanceSubject, host.Guidance{Session: "s1", Clear: true, Notes: []host.GuidanceNote{{Name: "c", Digest: "3"}}}, &rec)
	if len(rec.Notes) != 1 || rec.Notes[0].Name != "c" {
		t.Fatalf("a clear answers %+v, and wants only the note c", rec)
	}

	for _, tc := range []struct {
		body any
		want string
	}{
		{host.Guidance{Session: "s9", Notes: []host.GuidanceNote{{Name: "a", Digest: "1"}}}, "holds no lease"},
		{map[string]string{}, `no {"session_id": <id>`},
		{host.Guidance{Session: "s1", Notes: []host.GuidanceNote{{Name: "a"}}}, "a name and a digest"},
		{host.Guidance{Session: "no/key", Notes: []host.GuidanceNote{{Name: "a", Digest: "1"}}}, "is no key"},
	} {
		rec = host.GuidanceRecord{}
		ask(t, client, host.GuidanceSubject, tc.body, &rec)
		if !strings.Contains(rec.Error, tc.want) {
			t.Errorf("call.core.guidance with %+v answers %+v, and wants an error naming %q", tc.body, rec, tc.want)
		}
	}
	if n := notesOf(t, guidanceRead(t, c, "s9")); len(n) != 0 {
		t.Fatalf("a refused write left %v in session/s9/guidance", n)
	}
	if n := notesOf(t, guidanceRead(t, c, "s1")); len(n) != 1 {
		t.Fatalf("a refused note changed session/s1/guidance to %v", n)
	}
}

// The family is the core's: a wiring whose instance writes it is refused at the start.
func TestTheGuidanceFamilyHasNoSecondWriter(t *testing.T) {
	t.Parallel()
	comp := index.Declare("rival", "Writes the guidance family.", index.IO(), index.Family("record", []string{}, "A rival record."))
	w, err := index.ParseWiring([]byte(`
instances = { rival = { component = "rival" } }
wires = { "rival.record" = "` + host.GuidanceFamily + `" }
`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.Serve(host.Options{Root: t.TempDir(), Clock: newClock(), Wiring: w, Components: []*index.Component{comp}})
	if err == nil || !strings.Contains(err.Error(), host.GuidanceFamily) {
		t.Fatalf("a wiring that writes %s serves with %v, and wants it refused", host.GuidanceFamily, err)
	}
}
