package host_test

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"kern/v4/bus"
	"kern/v4/host"
	"kern/v4/index"
)

// rootsRead reads the name mcp/roots, get.<name>, as its paths.
func rootsRead(t *testing.T, c *host.Core) (host.NameValue, []string) {
	t.Helper()
	var v host.NameValue
	ask(t, as(t, c, bus.Client), bus.Get+bus.Subject(host.RootsName), map[string]string{"name": host.RootsName}, &v)
	if v.Error != "" {
		t.Fatalf("get %s answers %q", host.RootsName, v.Error)
	}
	list, ok := v.Value.([]any)
	if !ok {
		t.Fatalf("%s holds %#v, and wants a list of paths", host.RootsName, v.Value)
	}
	paths := []string{}
	for _, e := range list {
		s, _ := e.(string)
		paths = append(paths, s)
	}
	return v, paths
}

// mcp/roots holds the folders the MCP clients' sessions opened: each session
// that holds a lease writes its roots on call.core.roots, each write taking
// the place of its last, and the name reads every session's, sorted and once
// each; a session's roots end with its lease.
func TestTheRootsNameHoldsEachLeasedSessionsFolders(t *testing.T) {
	t.Parallel()
	c := served(t, host.Options{Clock: newClock()})
	client := as(t, c, bus.Client)
	if v, paths := rootsRead(t, c); v.Provided || len(paths) != 0 {
		t.Fatalf("%s holds %v before any session wrote, and wants none", host.RootsName, paths)
	}
	var lease struct {
		Error string `json:"error"`
	}
	ask(t, client, host.LeaseSubject, host.Lease{Session: "a"}, &lease)
	ask(t, client, host.LeaseSubject, host.Lease{Session: "b"}, &lease)
	dir := t.TempDir()
	one, two, three := filepath.Join(dir, "one"), filepath.Join(dir, "two"), filepath.Join(dir, "three")

	var rec host.RootsRecord
	ask(t, client, host.RootsSubject, host.Roots{Session: "a", Roots: []string{two, one}}, &rec)
	if rec.Error != "" || !reflect.DeepEqual(rec.Roots, []string{one, two}) {
		t.Fatalf("call.core.roots answers %+v, and wants both of a's folders, sorted", rec)
	}
	ask(t, client, host.RootsSubject, host.Roots{Session: "b", Roots: []string{two, three}}, &rec)
	v, paths := rootsRead(t, c)
	if want := []string{one, three, two}; !v.Provided || !reflect.DeepEqual(paths, want) {
		t.Fatalf("%s holds %v, and wants %v", host.RootsName, paths, want)
	}

	// A write takes the place of the session's last one.
	ask(t, client, host.RootsSubject, host.Roots{Session: "a", Roots: []string{}}, &rec)
	if _, paths := rootsRead(t, c); !reflect.DeepEqual(paths, []string{three, two}) {
		t.Fatalf("%s holds %v once a wrote none, and wants b's alone", host.RootsName, paths)
	}

	ask(t, client, host.LeaseSubject, host.Lease{Session: "b", End: true}, &lease)
	if v, paths := rootsRead(t, c); v.Provided || len(paths) != 0 {
		t.Fatalf("%s holds %v once b's lease ended, and wants none", host.RootsName, paths)
	}
}

// A session without a lease writes no roots, since they would never end; a
// body without a session, or a root that is no absolute path, is refused.
func TestTheRootsRefuseWhatWouldNotEnd(t *testing.T) {
	t.Parallel()
	c := served(t, host.Options{Clock: newClock()})
	client := as(t, c, bus.Client)
	var lease struct {
		Error string `json:"error"`
	}
	ask(t, client, host.LeaseSubject, host.Lease{Session: "s1"}, &lease)
	w := t.TempDir()
	for _, tc := range []struct {
		body any
		want string
	}{
		{host.Roots{Session: "s9", Roots: []string{w}}, "holds no lease"},
		{map[string]string{}, `no {"session_id": <id>`},
		{host.Roots{Session: "s1", Roots: []string{"file:///w"}}, "no absolute path"},
		{host.Roots{Session: "s1", Roots: []string{""}}, "no absolute path"},
	} {
		var rec host.RootsRecord
		ask(t, client, host.RootsSubject, tc.body, &rec)
		if !strings.Contains(rec.Error, tc.want) {
			t.Errorf("call.core.roots with %+v answers %+v, and wants an error naming %q", tc.body, rec, tc.want)
		}
	}
	if _, paths := rootsRead(t, c); len(paths) != 0 {
		t.Fatalf("a refused write left %v in %s", paths, host.RootsName)
	}
}

// The name is the core's: a wiring whose instance writes it is refused at the start.
func TestTheRootsNameHasNoSecondWriter(t *testing.T) {
	t.Parallel()
	comp := index.Declare("rival", "Writes the roots.", index.IO(), index.Output("roots", []string{}, "Rival roots."))
	w, err := index.ParseWiring([]byte(`
instances = { rival = { component = "rival" } }
wires = { "rival.roots" = "` + host.RootsName + `" }
`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.Serve(host.Options{Root: t.TempDir(), Clock: newClock(), Wiring: w, Components: []*index.Component{comp}})
	if err == nil || !strings.Contains(err.Error(), host.RootsName+", and the core alone writes it") {
		t.Fatalf("a wiring that writes %s serves with %v, and wants it refused", host.RootsName, err)
	}
}
