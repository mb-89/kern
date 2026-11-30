package mcp

import (
	"fmt"
	"net/url"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"kern/v4/host"
)

// rootsWait bounds the client's answer to one roots/list.
const rootsWait = 10 * time.Second

// roots are the folders the client opened, as its last roots/list answered
// them, and whether they reached the core that holds the session's lease.
type roots struct {
	ask   sync.Mutex // one roots/list at a time, so a later answer is never overwritten by an earlier one
	mu    sync.Mutex // the paths and their send
	paths []string
	asked bool // the client answered a roots/list
	sent  bool // the paths reached the core now leased
}

// askRoots asks the client its roots where it declared the capability, at
// its start and on notifications/roots/list_changed, and writes them to the
// core's name host.RootsName once a lease stands. A client without the
// capability, as under the handshake of 2026-07-28, leaves the name empty.
func (d *door) askRoots(ss *sdk.ServerSession) {
	if _, takes := d.o.Core.(RootsCore); !takes || ss == nil {
		return // a core that takes no roots: the client is not asked
	}
	p := ss.InitializeParams()
	if p == nil || p.Capabilities == nil || p.Capabilities.RootsV2 == nil {
		return
	}
	d.roots.ask.Lock()
	defer d.roots.ask.Unlock()
	ctx, cancel := host.Within(d.ctx, d.o.Clock, rootsWait)
	defer cancel()
	res, err := ss.ListRoots(ctx, nil)
	if err != nil {
		fmt.Fprintf(d.o.Log, "%s mcp: roots/list: %v\n", d.o.App, err)
		return
	}
	paths := []string{}
	for _, r := range res.Roots {
		path, ok := RootPath(r.URI, runtime.GOOS == "windows")
		if !ok {
			fmt.Fprintf(d.o.Log, "%s mcp: the root %q is no file:// URI of an absolute path: left out\n", d.o.App, r.URI)
			continue
		}
		paths = append(paths, path)
	}
	d.roots.mu.Lock()
	d.roots.paths, d.roots.asked, d.roots.sent = paths, true, false
	d.roots.mu.Unlock()
	d.sendRoots()
}

// sendRoots writes the client's roots to the core where a lease stands and
// they have not reached it yet.
func (d *door) sendRoots() {
	d.roots.mu.Lock()
	defer d.roots.mu.Unlock()
	core, takes := d.o.Core.(RootsCore)
	if !takes || !d.roots.asked || d.roots.sent || !d.leased.Load() {
		return
	}
	if err := core.Roots(d.o.Session, d.roots.paths); err != nil {
		fmt.Fprintf(d.o.Log, "%s mcp: writing the roots: %v\n", d.o.App, err)
		return
	}
	d.roots.sent = true
}

// unsent marks the roots as not yet with the core: a core the door has not
// leased yet holds none of them.
func (d *door) unsent() {
	d.roots.mu.Lock()
	defer d.roots.mu.Unlock()
	d.roots.sent = false
}

// RootPath is the path a root's file:// URI names, on Windows where windows is
// set: file:///C:/w reads C:\w there, and file://server/share the share
// \\server\share. It answers false for another scheme and for a path that is
// not absolute.
func RootPath(uri string, windows bool) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return "", false
	}
	if !windows {
		if u.Host != "" && u.Host != "localhost" {
			return "", false
		}
		if !strings.HasPrefix(u.Path, "/") {
			return "", false
		}
		return path.Clean(u.Path), true
	}
	p := u.Path // the Windows case builds its path by hand, so it reads the same on every system
	switch {
	case u.Host != "" && u.Host != "localhost":
		p = `\\` + u.Host + strings.ReplaceAll(p, "/", `\`)
	case len(p) >= 3 && p[0] == '/' && p[2] == ':' && isLetter(p[1]):
		p = strings.ReplaceAll(p[1:], "/", `\`)
	default:
		return "", false
	}
	if len(p) == 2 { // C: alone names the drive's current folder
		return "", false
	}
	return windowsClean(p), true
}

func isLetter(b byte) bool { return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' }

// windowsClean drops a trailing separator but the one of a drive's root.
func windowsClean(p string) string {
	for len(p) > 3 && strings.HasSuffix(p, `\`) {
		p = p[:len(p)-1]
	}
	return p
}
