package github

import (
	"fmt"
	"strings"

	"kern/v4/host"
)

// owned are the gh commands the GitHub component has a command of its own
// for, and that command: a shell's gh issue create or gh issue comment is
// refused, naming it (docs/mcp.md "The hooks door").
var owned = map[string]string{
	"issue create":  "github issue-create",
	"issue comment": "github issue-comment",
}

// ghValued are gh's flags before its command that take the next word.
var ghValued = map[string]bool{"-R": true, "--repo": true, "--hostname": true}

// DoorName is the component's name as a door of the hooks door (host.Door).
func (g *GitHub) DoorName() string { return Name }

// Rule refuses the one segment of a shell command that runs a gh command the
// component owns, naming its own; a segment whose program or command words
// are not sure passes, as does every other tool call.
func (g *GitHub) Rule(ev *host.Event) host.Refusal {
	if !ev.PreTool() {
		return host.Refusal{}
	}
	return host.RefuseSegments(ev, func(seg host.ShellSegment) string {
		if len(seg.Words) < 3 || !seg.Sure[0] || seg.Words[0] != "gh" {
			return ""
		}
		var words []string
		for i := 1; i < len(seg.Words) && len(words) < 2; i++ {
			w := seg.Words[i]
			if strings.HasPrefix(w, "-") {
				if ghValued[w] {
					i++
				}
				continue
			}
			if !seg.Sure[i] {
				return ""
			}
			words = append(words, w)
		}
		cmd, ok := owned[strings.Join(words, " ")]
		if !ok {
			return ""
		}
		return fmt.Sprintf("kern refuses this gh %s: the GitHub door owns it, and writes GitHub only from a filled template. Run kern's command %q instead (the MCP tool of the github component), with --filled, the template component's fill answer.", strings.Join(words, " "), cmd)
	})
}
