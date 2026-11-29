package host

// Event is one hook event the bridgehead posts, read once for every door's
// rules: the tool call it names and, for a shell call, its command cut into
// segments (ParseShell), so no door parses the payload or the command again
// (docs/mcp.md "The hooks door").
type Event struct {
	// Name is the host's event, such as PreToolUse or Stop.
	Name string
	// Payload is the event's JSON as the host gave it.
	Payload []byte
	// Call is the tool call it names; a call without a Name where it names
	// none.
	Call ToolCall
	// Shell is a shell call's command (Bash, the Copilot CLI's bash and
	// powershell) cut into its segments; nil for any other call.
	Shell []ShellSegment
}

// ParseEvent reads a posted hook event once: its tool call and, where the
// call is a shell's, its command's segments, each resolved against the call's
// working directory, else root.
func ParseEvent(name string, payload []byte, root string) *Event {
	ev := &Event{Name: name, Payload: payload, Call: ParseToolCall(payload)}
	if ev.Call.Tool == "Bash" {
		cwd := ev.Call.Cwd
		if cwd == "" {
			cwd = root
		}
		ev.Shell = ParseShell(ev.Call.String("command"), cwd)
	}
	return ev
}

// PreTool says whether the event is the one before a tool runs, in either
// field style.
func (ev *Event) PreTool() bool { return ev.Name == PreToolUse || ev.Name == PreToolUseCamel }

// Door is a door that contributes rules to the hooks door: each event is
// handed to every door's Rule, and the first refusal answers it. A rule reads
// only what the event's parse is sure of, so a target it cannot read passes.
type Door interface {
	// DoorName is the door's name, as the hooks door's switch turns its
	// refusals off by it.
	DoorName() string
	// Rule answers the door's refusal of the event, or the zero Refusal to
	// let it pass.
	Rule(ev *Event) Refusal
}

// Refusal is what one door's rule answers: Text, which names the door's own
// command to use instead, empty to pass; Hold, a refusal of a Stop the agent
// is held at rather than a tool call refused; and Segment, for a shell call,
// the index in Event.Shell of the one segment that breaks the rule, -1 where
// it is the whole call.
type Refusal struct {
	Text    string
	Hold    bool
	Segment int
}

// Refused says whether the refusal refuses anything.
func (r Refusal) Refused() bool { return r.Text != "" }

// Whole is the refusal of a whole call with text.
func Whole(text string) Refusal { return Refusal{Text: text, Segment: -1} }

// RefuseSegments answers the first segment of ev's shell command that rule
// refuses, with its index: rule reads one segment and answers its text, ""
// to pass. A call that is no shell's refuses nothing.
func RefuseSegments(ev *Event, rule func(seg ShellSegment) string) Refusal {
	for i, seg := range ev.Shell {
		if text := rule(seg); text != "" {
			return Refusal{Text: text, Segment: i}
		}
	}
	return Refusal{}
}

// Fronted is a door that also refuses on its own, through its index.Guards,
// where no hooks door runs, so a wiring without one keeps its refusals. The
// hooks door's start calls Front on each such door it holds, and from then on
// the door's own guard passes: its rules answer once, through the hooks door
// and behind its switch.
type Fronted interface {
	Front()
}
