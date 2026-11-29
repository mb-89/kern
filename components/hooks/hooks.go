// Package hooks is kern's hooks door: the one component behind which every
// agent tool call the bridgehead posts, a shell command's included, is
// answered by the doors' rules: pass, refuse naming the door's own command,
// or hold. A shell command is parsed once (host.ParseEvent), each door's rule
// (host.Door) reads that parse, and a chain is refused on the one segment
// that breaks a rule. A switch the door holds turns every refusal off, or one
// door's, and every answer reports it. README.md beside this file is its
// contract.
package hooks

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"

	"kern/v4/host"
	"kern/v4/index"
)

// Name is the component's name, which the wiring's instances name.
const Name = "hooks"

// All names every door at the switch: god mode, every refusal off.
const All = "all"

// The effects an answer carries.
const (
	// Pass lets the call run, or the agent stop.
	Pass = "pass"
	// Refuse refuses the tool call; the text names the door's command to use.
	Refuse = "refuse"
	// Hold holds the agent at its Stop; the text names what it still owes.
	Hold = "hold"
)

// Posted is a hook event as the bridgehead posts it: the host's event, the
// tool's name and input, and the folder it runs in. Payload, where given, is
// the event's JSON as the host wrote it, read in place of the other fields,
// so either field style of either host is read as host.ParseToolCall reads it.
type Posted struct {
	Event   string         `json:"event"`
	Tool    string         `json:"tool_name,omitempty"`
	Input   map[string]any `json:"tool_input,omitempty"`
	Cwd     string         `json:"cwd,omitempty"`
	Payload string         `json:"payload,omitempty"`
}

// Answer is what the door answers a posted event.
type Answer struct {
	// Effect is Pass, Refuse or Hold.
	Effect string `json:"effect"`
	// Text, for a refusal or a hold, says why and names the door's own
	// command; for a pass a switch waived, it names the refusal it waived.
	Text string `json:"text,omitempty"`
	// Door is the door whose rule refused, held or was waived.
	Door string `json:"door,omitempty"`
	// Segment, for a shell command, is the one segment that broke the rule.
	Segment string `json:"segment,omitempty"`
	// Switch is the switch's state, in every answer (Switch.String).
	Switch string `json:"switch"`
}

// String is the answer as one line: pass, refuse <text> or hold <text>.
func (a Answer) String() string {
	if a.Effect == Pass {
		return Pass
	}
	return a.Effect + " " + a.Text
}

// Switch is the door's switch: All turns every refusal off, Off the named
// doors' alone.
type Switch struct {
	All bool     `json:"all"`
	Off []string `json:"off"`
}

// String says the switch's state as every answer reports it.
func (s Switch) String() string {
	switch {
	case s.All:
		return "on: god mode, every door's refusals are off"
	case len(s.Off) > 0:
		return "on: the refusals of " + strings.Join(s.Off, ", ") + " are off"
	}
	return "off: every door refuses"
}

// waives says whether the switch turns door's refusals off.
func (s Switch) waives(door string) bool {
	if s.All {
		return true
	}
	for _, d := range s.Off {
		if d == door {
			return true
		}
	}
	return false
}

// Flip is a change of the switch: each door in Off is turned off, each in On
// back on; All in either names every door.
type Flip struct {
	Off []string `json:"off,omitempty"`
	On  []string `json:"on,omitempty"`
}

// Options are what the door reaches the outside with. Their zero value
// reaches nothing: the root is the core's working directory, read at start.
type Options struct {
	// Root is the checkout's root, against which a call that names no
	// working directory resolves its paths.
	Root string
}

// Hooks is the component and its state: one instance per core.
type Hooks struct {
	// Component is what the index, the wiring and the catalog see.
	Component *index.Component
	o         Options
	doors     []host.Door

	mu       sync.Mutex
	instance string
	root     string
	sw       Switch
	commit   index.Commit
	git      *Git
}

// The door's request ports, each bound to its own verb where the wiring
// binds it to nothing, so the bridgehead and the commands ask them.
var (
	answerPort = index.Request[Posted, Answer]("hook-answer", "Answers a posted hook event, its tool name and input, with pass, refuse or hold, through the verb answer.").Self("answer")
	switchPort = index.Request[Flip, Switch]("hook-switch", "Turns the hooks door's refusals off or on, every door's or one door's, through the verb switch.").Self("switch")
)

var switchOut = index.Output("state", Switch{}, "The switch's state: whether every door's refusals are off (god mode), or which doors' are.")

// New makes the door with its outside reached through o, asking doors' rules
// in their order; the git door (Git), whose owned commands the instance's
// config names, is asked after them.
func New(o Options, doors ...host.Door) *Hooks {
	h := &Hooks{o: o, doors: doors, git: &Git{}}
	h.Component = index.Declare(Name, "The hooks door: answers every posted hook event, a shell command's included, by the doors' rules with pass, refuse or hold, behind one switch.",
		index.IO(), switchOut,
		index.Config("off", []string{}, "The doors whose refusals are off at the start, by name, or all for god mode; the command hooks switch changes it while the core runs."),
		index.Config("git-owns", []string{}, "The git commands the application owns, each SUBCOMMAND=COMMAND, such as push=<its push command>: the git door refuses a shell's git SUBCOMMAND, naming COMMAND."),
		index.Inlet(h.start),
		index.Guards(h.guard),
		index.Verb("answer", "Answers a posted hook event with pass, refuse or hold, by the doors' rules, and the switch's state.", func(_ context.Context, p Posted) (Answer, error) {
			return h.Answer(p), nil
		}),
		index.Verb("switch", "Turns doors' refusals off or on, all for every door, and answers the switch's state.", func(_ context.Context, f Flip) (Switch, error) {
			return h.Flip(f)
		}),
		answerPort, switchPort,
		index.Command(index.CommandDecl{
			Name: "hooks switch", Usage: "hooks switch [--off DOOR|all]... [--on DOOR|all]...",
			Summary: "Turn the hooks door's refusals off or on.", Group: "Hooks", Class: index.Interactive, Writes: true,
			Help: "Turns the refusals of DOOR off (--off) or back on (--on), all for every door (god mode), and prints the switch's state; without a flag it prints the state alone. Every answer of the door reports it.",
			MCP:  "Turns kern's hooks door's refusals off or on, one door's or all of them (god mode), and answers the switch's state; with no flag it answers the state alone.",
		}, func(_ struct{}, args []string) (index.Result, error) {
			fs := flag.NewFlagSet("hooks switch", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			var f Flip
			fs.Func("off", "a door whose refusals turn off, or all", func(v string) error { f.Off = append(f.Off, v); return nil })
			fs.Func("on", "a door whose refusals turn on again, or all", func(v string) error { f.On = append(f.On, v); return nil })
			if err := fs.Parse(args); err != nil {
				return index.Result{}, fmt.Errorf("hooks switch: %v", err)
			}
			if fs.NArg() > 0 {
				return index.Result{}, fmt.Errorf("hooks switch takes no argument %q: name a door with --off or --on", fs.Arg(0))
			}
			return index.Result{Requests: []index.Ask{switchPort.Ask(f)}, Then: func(ans []any) (index.Result, error) {
				return index.Result{Text: "the switch is " + switchPort.Answer(ans[0]).String()}, nil
			}}, nil
		}),
	)
	return h
}

// start reads the instance's config, takes the doors' refusals over from
// their own guards (host.Fronted) and writes the switch.
func (h *Hooks) start(instance string, read index.Reader, commit index.Commit) error {
	off, _ := read(index.ConfigPrefix + "off").([]string)
	owns, _ := read(index.ConfigPrefix + "git-owns").([]string)
	git, err := ParseGitOwns(owns)
	if err != nil {
		return fmt.Errorf("config git-owns: %w", err)
	}
	root := h.o.Root
	if root == "" {
		if root, err = os.Getwd(); err != nil {
			return fmt.Errorf("hooks: the root: %w", err)
		}
	}
	h.mu.Lock()
	if h.instance != "" {
		h.mu.Unlock()
		return fmt.Errorf("component %s runs one instance per core, and %s is one already", Name, h.instance)
	}
	h.instance, h.root, h.commit, h.git = instance, root, commit, git
	h.mu.Unlock()
	for _, d := range h.doors {
		if f, ok := d.(host.Fronted); ok {
			f.Front()
		}
	}
	_, err = h.Flip(Flip{Off: off})
	return err
}

// doorNames are the names the switch knows: every door's, and the git door's.
func (h *Hooks) doorNames() []string {
	names := []string{h.git.DoorName()}
	for _, d := range h.doors {
		names = append(names, d.DoorName())
	}
	sort.Strings(names)
	return names
}

// Flip changes the switch and answers its state; a door the door does not
// hold is refused, naming those it does.
func (h *Hooks) Flip(f Flip) (Switch, error) {
	known := map[string]bool{All: true}
	for _, n := range h.doorNames() {
		known[n] = true
	}
	for _, d := range append(append([]string{}, f.Off...), f.On...) {
		if !known[d] {
			return h.state(), fmt.Errorf("hooks switch: no door %s: the doors are %s, or all", d, strings.Join(h.doorNames(), ", "))
		}
	}
	h.mu.Lock()
	off := map[string]bool{}
	for _, d := range h.sw.Off {
		off[d] = true
	}
	for _, d := range f.On {
		if d == All {
			h.sw.All, off = false, map[string]bool{}
		}
		delete(off, d)
	}
	for _, d := range f.Off {
		if d == All {
			h.sw.All = true
		} else {
			off[d] = true
		}
	}
	h.sw.Off = nil
	for d := range off {
		h.sw.Off = append(h.sw.Off, d)
	}
	sort.Strings(h.sw.Off)
	sw, commit := h.copySwitch(), h.commit
	h.mu.Unlock()
	if commit != nil {
		if err := commit(switchOut.Set(sw)); err != nil {
			return sw, err
		}
	}
	return sw, nil
}

func (h *Hooks) state() Switch {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.copySwitch()
}

// copySwitch answers the switch, its list its own. The caller holds the lock.
func (h *Hooks) copySwitch() Switch {
	return Switch{All: h.sw.All, Off: append([]string{}, h.sw.Off...)}
}

// guard answers the host's event as the core's guard (index.Guards): a
// refusal or a hold denies it with the answer's text.
func (h *Hooks) guard(_, event string, payload []byte) string {
	h.mu.Lock()
	started := h.instance != ""
	h.mu.Unlock()
	if !started {
		return ""
	}
	a := h.Answer(Posted{Event: event, Payload: string(payload)})
	if a.Effect == Pass {
		return ""
	}
	return a.Text
}

// Answer answers one posted event by the doors' rules: the first door that
// refuses or holds it answers, unless the switch turns that door's refusals
// off, when the event passes and the answer names what was waived.
func (h *Hooks) Answer(p Posted) Answer {
	h.mu.Lock()
	root, sw, git := h.root, h.copySwitch(), h.git
	h.mu.Unlock()
	if root == "" {
		root = h.o.Root
	}
	ev := host.ParseEvent(p.Event, p.payload(), root)
	a := Answer{Effect: Pass, Switch: sw.String()}
	for _, d := range append(append([]host.Door{}, h.doors...), git) {
		r := d.Rule(ev)
		if !r.Refused() {
			continue
		}
		a.Door = d.DoorName()
		text := r.Text
		if r.Segment >= 0 && r.Segment < len(ev.Shell) {
			a.Segment = ev.Shell[r.Segment].Text
			if len(ev.Shell) > 1 {
				text = fmt.Sprintf("segment %d of %d, %q: %s", r.Segment+1, len(ev.Shell), a.Segment, text)
			}
		}
		if sw.waives(a.Door) {
			a.Text = "the switch waives the " + a.Door + " door's refusal: " + text
			return a
		}
		a.Effect, a.Text = Refuse, text
		if r.Hold {
			a.Effect = Hold
		}
		if sw.All || len(sw.Off) > 0 {
			a.Text += " (the switch is " + a.Switch + ")"
		}
		return a
	}
	return a
}

// payload is the event's JSON: as posted where given, else built from its
// fields in Claude Code's field style.
func (p Posted) payload() []byte {
	if p.Payload != "" {
		return []byte(p.Payload)
	}
	b, _ := json.Marshal(map[string]any{"hook_event_name": p.Event, "tool_name": p.Tool, "tool_input": p.Input, "cwd": p.Cwd})
	return b
}
