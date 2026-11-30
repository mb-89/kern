package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"kern/v4/host"
	"kern/v4/index"
	"kern/v4/waiting"
)

// fileURI is the file:// URI a host names the folder p by.
func fileURI(p string) string {
	s := filepath.ToSlash(p)
	if !strings.HasPrefix(s, "/") {
		s = "/" + s // C:/w reads file:///C:/w
	}
	return (&url.URL{Scheme: "file", Path: s}).String()
}

// slashed is paths as filepath.ToSlash writes them, for a comparison on every system.
func slashed(paths []string) []string {
	out := []string{}
	for _, p := range paths {
		out = append(out, filepath.ToSlash(p))
	}
	return out
}

// answerRoots answers the door's roots/list with the client's roots.
func (c *client) answerRoots(id json.RawMessage) {
	c.t.Helper()
	c.mu.Lock()
	c.listed++
	roots := []map[string]any{}
	for _, uri := range c.roots {
		roots = append(roots, map[string]any{"uri": uri})
	}
	c.mu.Unlock()
	c.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"roots": roots}})
}

// setRoots changes the client's roots and tells the door, as a host does when
// the person opens or closes a folder.
func (c *client) setRoots(uris ...string) {
	c.t.Helper()
	c.mu.Lock()
	c.roots = uris
	c.mu.Unlock()
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/roots/list_changed"})
}

func (c *client) rootsListed() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listed
}

// wrote waits until the core holds n writes of the roots, asking the door its tools so
// the client reads, and answers, its roots/list; it answers the last write.
func wrote(t *testing.T, c *client, core *fakeCore, n int) []string {
	t.Helper()
	waiting.Until(t, "the roots' write", func() bool {
		c.ask("tools/list", map[string]any{})
		return len(core.written()) >= n
	})
	return core.written()[n-1]
}

// A client that declares roots is asked roots/list at its start and on
// notifications/roots/list_changed, and the door writes the folders, as
// paths, to the core's mcp/roots; a core started anew is written them again.
func TestTheDoorWritesTheClientsRoots(t *testing.T) {
	dir := t.TempDir()
	one, two, three := filepath.Join(dir, "one"), filepath.Join(dir, "two words"), filepath.Join(dir, "three")
	core := &fakeCore{standAfter: 0}
	c := open(t, options(core, catalog(t)))
	c.roots = []string{fileURI(one), fileURI(two)}
	c.initializeWith(map[string]any{"roots": map[string]any{"listChanged": true}})
	if got, want := slashed(wrote(t, c, core, 1)), slashed([]string{one, two}); !reflect.DeepEqual(got, want) {
		t.Fatalf("the door wrote the roots %q, and wants both of the client's folders as paths, %q", got, want)
	}

	c.setRoots(fileURI(three))
	if got, want := slashed(wrote(t, c, core, 2)), slashed([]string{three}); !reflect.DeepEqual(got, want) {
		t.Fatalf("the door wrote %q after the roots changed, and wants %q", got, want)
	}

	core.stop()
	if r := c.call("status", nil); r.IsError {
		t.Fatalf("status after the core's stop answers %+v, and wants the core started anew", r)
	}
	if got, want := slashed(wrote(t, c, core, 3)), slashed([]string{three}); !reflect.DeepEqual(got, want) {
		t.Fatalf("the door wrote %q to the core started anew, and wants %q", got, want)
	}
	c.hangUp()
}

// A client without the roots capability is never asked, and the door writes
// no roots: mcp/roots stays empty. So under the handshake of 2026-07-28,
// which carries no roots.
func TestAClientWithoutRootsIsNotAsked(t *testing.T) {
	for _, handshake := range []string{"initialize", "server/discover"} {
		core := &fakeCore{standAfter: 0}
		c := open(t, options(core, catalog(t)))
		c.roots = []string{fileURI(t.TempDir())}
		if handshake == "initialize" {
			c.initialize()
		} else {
			c.discover()
		}
		if r := c.call("status", nil); r.IsError {
			t.Fatalf("%s: status answers %+v, and wants the core", handshake, r)
		}
		c.ask("tools/list", map[string]any{})
		if n, w := c.rootsListed(), core.written(); n != 0 || len(w) != 0 {
			t.Fatalf("%s: a client without roots was asked %d time(s) and the core holds %q, and wants neither", handshake, n, w)
		}
		c.hangUp()
	}
}

// Through the real core: the SDK's own client offers two roots, and a reader
// of the name mcp/roots finds both, as paths; the client's change of its
// roots reaches the name too, and the session's end empties it.
func TestTheRealCoresRootsNameHoldsTheClientsFolders(t *testing.T) {
	w, err := index.ParseWiring([]byte(""))
	if err != nil {
		t.Fatal(err)
	}
	core, err := host.Serve(host.Options{Root: t.TempDir(), Wiring: w})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Stop("the case ends"); <-core.Ended() })
	s, _ := core.Standing()
	reach := Host{Root: s.Root}
	read := func() []string {
		v, err := reach.Get(context.Background(), host.RootsName)
		if err != nil || v.Error != "" {
			t.Fatalf("get %s answers %+v, %v", host.RootsName, v, err)
		}
		var paths []string
		list, _ := v.Value.([]any)
		for _, e := range list {
			p, _ := e.(string)
			paths = append(paths, p)
		}
		return slashed(paths)
	}
	until := func(what string, want []string) {
		t.Helper()
		waiting.Until(t, what, func() bool { return reflect.DeepEqual(read(), want) })
	}

	dir := t.TempDir()
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	ctx, cancel := context.WithCancel(context.Background())
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	served := make(chan error, 1)
	go func() {
		served <- Serve(ctx, Options{App: "kern", Version: "0", Root: s.Root, Checkout: true,
			Core: reach, Session: "s1", StartWait: 10 * time.Second, Renew: time.Hour}, inR, outW)
	}()
	// Roots are the legacy handshake's: the protocol of 2026-07-28 deprecates
	// them, and the SDK's client speaks it where it is not told otherwise.
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	client.AddRoots(&sdk.Root{URI: fileURI(one)}, &sdk.Root{URI: fileURI(two)})
	cs, err := client.Connect(ctx, &sdk.IOTransport{Reader: outR, Writer: inW}, &sdk.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	until("both roots in "+host.RootsName, slashed([]string{one, two}))

	client.RemoveRoots(fileURI(one))
	until("the changed roots in "+host.RootsName, slashed([]string{two}))

	cs.Close()
	inW.Close()
	cancel()
	<-served
	until(host.RootsName+" empty once the session ended", []string{})
}

// RootPath reads a file:// URI as the path it names, a Windows one on Windows,
// and refuses another scheme and a path that is not absolute.
func TestRootPathReadsFileURIs(t *testing.T) {
	for _, tc := range []struct {
		uri     string
		windows bool
		want    string
		ok      bool
	}{
		{"file:///home/me/work", false, "/home/me/work", true},
		{"file:///home/me/work/", false, "/home/me/work", true},
		{"file://localhost/w", false, "/w", true},
		{"file:///w/two%20words", false, "/w/two words", true},
		{"file://server/share", false, "", false},
		{"https://example.invalid/w", false, "", false},
		{"/home/me/work", false, "", false},
		{"file:", false, "", false},
		{"file:///C:/Users/me/work", true, `C:\Users\me\work`, true},
		{"file:///c%3A/Users/me", true, `c:\Users\me`, true},
		{"file:///C:/", true, `C:\`, true},
		{"file:///C:", true, "", false},
		{"file://server/share/w", true, `\\server\share\w`, true},
		{"file:///home/me", true, "", false},
		{"vscode-remote://wsl/home", true, "", false},
	} {
		got, ok := RootPath(tc.uri, tc.windows)
		if got != tc.want || ok != tc.ok {
			t.Errorf("RootPath(%q, windows %t) answers %q, %t, and wants %q, %t", tc.uri, tc.windows, got, ok, tc.want, tc.ok)
		}
	}
}
