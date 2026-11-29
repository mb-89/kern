package hooks

import (
	"fmt"
	"sort"
	"strings"

	"kern/v4/host"
)

// Git is the git door's shell rule: a shell's git SUBCOMMAND that the
// application owns is refused, naming the command it owns it with. kern's git
// door (package git) is a library with no command of its own for an agent,
// so what it refuses is the instance's config git-owns; with none it refuses
// nothing.
type Git struct {
	owns map[string]string
}

// ParseGitOwns reads git-owns, each entry SUBCOMMAND=COMMAND.
func ParseGitOwns(entries []string) (*Git, error) {
	g := &Git{owns: map[string]string{}}
	for _, e := range entries {
		sub, cmd, ok := strings.Cut(e, "=")
		sub, cmd = strings.TrimSpace(sub), strings.TrimSpace(cmd)
		if !ok || sub == "" || cmd == "" || strings.ContainsAny(sub, " \t") {
			return nil, fmt.Errorf("%q is no SUBCOMMAND=COMMAND, such as push=<the application's push command>", e)
		}
		g.owns[sub] = cmd
	}
	return g, nil
}

// DoorName is the git door's name at the switch.
func (g *Git) DoorName() string { return "git" }

// Owns answers the subcommands the door owns, sorted.
func (g *Git) Owns() []string {
	var subs []string
	for s := range g.owns {
		subs = append(subs, s)
	}
	sort.Strings(subs)
	return subs
}

// gitValued are git's global flags that take the next word as their value.
var gitValued = map[string]bool{"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true, "--exec-path": true, "--config-env": true}

// Rule refuses the one segment that runs an owned git subcommand; a segment
// whose program or subcommand is not sure passes.
func (g *Git) Rule(ev *host.Event) host.Refusal {
	if !ev.PreTool() || len(g.owns) == 0 {
		return host.Refusal{}
	}
	return host.RefuseSegments(ev, func(seg host.ShellSegment) string {
		sub, ok := Subcommand(seg, "git", gitValued, 1)
		if !ok {
			return ""
		}
		cmd, owned := g.owns[sub[0]]
		if !owned {
			return ""
		}
		return fmt.Sprintf("kern refuses this git %s: the git door owns it, so it runs through one command the application holds to its rules. Run %s instead.", sub[0], cmd)
	})
}

// Subcommand answers the first n words after program's global flags in seg,
// its program being program: each flag in valued takes the next word, a
// --flag=value its own. It answers false where the program is another, where
// fewer words stand, or where one of them is not sure.
func Subcommand(seg host.ShellSegment, program string, valued map[string]bool, n int) ([]string, bool) {
	if len(seg.Words) == 0 || !seg.Sure[0] || seg.Words[0] != program {
		return nil, false
	}
	var out []string
	for i := 1; i < len(seg.Words) && len(out) < n; i++ {
		w := seg.Words[i]
		if len(out) == 0 && strings.HasPrefix(w, "-") {
			if valued[w] {
				i++
			}
			continue
		}
		if !seg.Sure[i] {
			return nil, false
		}
		out = append(out, w)
	}
	return out, len(out) == n
}
