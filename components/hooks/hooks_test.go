package hooks_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kern/v4/components/files"
	"kern/v4/components/github"
	"kern/v4/components/hooks"
	"kern/v4/host"
	"kern/v4/index"
	"kern/v4/kerntest"
)

// door is one started hooks door over root, asking a started files
// instance's rules (managing docs/), the GitHub component's, the git door's
// and any extra door's, all on the fake core.
type door struct {
	t     *testing.T
	root  string
	hooks *hooks.Hooks
	files *files.Files
	fake  *kerntest.Fake
}

func started(t *testing.T, config map[string]any, extra ...host.Door) *door {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "a.md"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := &door{t: t, root: root}
	d.files = files.New(files.Options{Root: root})
	ff, err := kerntest.New(d.files.Component)
	if err != nil {
		t.Fatal(err)
	}
	if err := ff.Config("folders", []string{"docs"}); err != nil {
		t.Fatal(err)
	}
	if err := ff.Start("files"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.files.Stop)
	doors := append([]host.Door{d.files, github.New(github.Options{})}, extra...)
	d.hooks = hooks.New(hooks.Options{Root: root}, doors...)
	if d.fake, err = kerntest.New(d.hooks.Component); err != nil {
		t.Fatal(err)
	}
	for k, v := range config {
		if err := d.fake.Config(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.fake.Start("hooks"); err != nil {
		t.Fatal(err)
	}
	// The switch's port is bound to the door's own verb, as the core binds it
	// where the wiring binds it to nothing.
	if err := d.fake.Answer("hook-switch", func(req any) (any, error) { return d.hooks.Flip(req.(hooks.Flip)) }); err != nil {
		t.Fatal(err)
	}
	return d
}

// bash posts a Bash call of command, run in the checkout's root.
func (d *door) bash(command string) hooks.Answer {
	return d.hooks.Answer(hooks.Posted{Event: host.PreToolUse, Tool: "Bash", Input: map[string]any{"command": command}, Cwd: d.root})
}

// A shell redirect into a managed file is refused on its one segment, naming
// the files door's command; the answer reports the switch.
func TestAShellRedirectIntoAManagedFileIsRefusedNamingTheFilesCommand(t *testing.T) {
	t.Parallel()
	d := started(t, nil)
	a := d.bash("ls docs && echo x > docs/a.md; echo done")
	t.Logf("answer: %s", a)
	if a.Effect != hooks.Refuse || a.Door != "files" || a.Segment != "echo x > docs/a.md" {
		t.Fatalf("a redirect into docs/a.md answers %+v, and wants files to refuse its second segment", a)
	}
	for _, want := range []string{`segment 2 of 3, "echo x > docs/a.md"`, "docs/a.md", "files read", "files edit", "files write"} {
		if !strings.Contains(a.Text, want) {
			t.Errorf("the refusal %q names no %q", a.Text, want)
		}
	}
	if a.Switch != "off: every door refuses" {
		t.Errorf("the answer reports the switch as %q", a.Switch)
	}
	if !strings.HasPrefix(a.String(), "refuse segment 2 of 3") {
		t.Errorf("the answer's line is %q, and wants refuse <text>", a.String())
	}
}

// With the switch on, every door's (god mode) or the files door's alone, the
// same command passes, and the answer says the switch is on and what it
// waived; turned back on, it is refused again.
func TestWithTheSwitchOnTheSameCommandPasses(t *testing.T) {
	t.Parallel()
	d := started(t, nil)
	const cmd = "echo x > docs/a.md"
	out, err := d.fake.Call("hooks switch", "--off", "all")
	if err != nil || out != "the switch is on: god mode, every door's refusals are off" {
		t.Fatalf("hooks switch --off all answers %q, %v", out, err)
	}
	a := d.bash(cmd)
	t.Logf("answer with god mode: %s, switch %q, %s", a, a.Switch, a.Text)
	if a.Effect != hooks.Pass || !strings.HasPrefix(a.Switch, "on: god mode") || !strings.Contains(a.Text, "the switch waives the files door's refusal") {
		t.Fatalf("with god mode %s answers %+v, and wants a pass that says the switch is on", cmd, a)
	}
	if v, err := d.fake.Out("state"); err != nil || !v.V.(hooks.Switch).All {
		t.Errorf("the output state reads %+v, %v, and wants god mode", v, err)
	}
	if _, err := d.fake.Call("hooks switch", "--on", "all", "--off", "files"); err != nil {
		t.Fatal(err)
	}
	if a := d.bash(cmd); a.Effect != hooks.Pass || a.Switch != "on: the refusals of files are off" {
		t.Errorf("with files off %s answers %+v", cmd, a)
	}
	if a := d.bash("gh issue create --title x"); a.Effect != hooks.Refuse || !strings.Contains(a.Text, "the switch is on: the refusals of files are off") {
		t.Errorf("with files alone off, the GitHub door's refusal answers %+v, and wants it refused, reporting the switch", a)
	}
	if _, err := d.fake.Call("hooks switch", "--on", "files"); err != nil {
		t.Fatal(err)
	}
	if a := d.bash(cmd); a.Effect != hooks.Refuse {
		t.Errorf("with the switch off again %s answers %+v", cmd, a)
	}
	if _, err := d.fake.Call("hooks switch", "--off", "nosuch"); err == nil || !strings.Contains(err.Error(), "the doors are files, git, github, or all") {
		t.Errorf("a switch of no door answers %v", err)
	}
}

// The config off sets the switch at the start.
func TestTheConfigSetsTheSwitchAtStart(t *testing.T) {
	t.Parallel()
	d := started(t, map[string]any{"off": []string{"all"}})
	if a := d.bash("echo x > docs/a.md"); a.Effect != hooks.Pass || !strings.HasPrefix(a.Switch, "on: god mode") {
		t.Fatalf("started with off = [all], a managed write answers %+v", a)
	}
}

// A target the parse cannot read passes: a variable, a glob, a command
// substitution, a heredoc's body, and a program or command word it cannot be
// sure of.
func TestAnUnreadableTargetPasses(t *testing.T) {
	t.Parallel()
	d := started(t, map[string]any{"git-owns": []string{"push=app push"}})
	for _, cmd := range []string{
		`echo x > "$F"`,
		`echo x > docs/*.md`,
		`echo x > $(echo docs/a.md)`,
		`echo x > ~/docs/a.md`,
		"cat <<EOF > /tmp/x\necho y > docs/a.md\nEOF",
		`$GH issue create --title x`,
		`gh issue "$VERB" --title x`,
		`git "$SUB" origin`,
		`echo x > notes.md`,
	} {
		a := d.bash(cmd)
		t.Logf("%q: %s", cmd, a)
		if a.Effect != hooks.Pass || a.Text != "" {
			t.Errorf("%q answers %+v, and wants a pass", cmd, a)
		}
	}
}

// The GitHub door refuses the gh commands it owns, naming its own command;
// the git door refuses the subcommands git-owns names, naming the
// application's command, and refuses none without it.
func TestTheGitAndGitHubDoorsRefuseWhatTheyOwn(t *testing.T) {
	t.Parallel()
	d := started(t, map[string]any{"git-owns": []string{"push=app push"}})
	for cmd, want := range map[string]string{
		"gh issue create --title x --body y":          `"github issue-create"`,
		"gh -R o/r issue comment 3 --body y":          `"github issue-comment"`,
		"git status && git -C sub push origin HEAD":   "Run app push instead",
		"cd sub; sudo git -c a=b push --force origin": "Run app push instead",
	} {
		a := d.bash(cmd)
		t.Logf("%q: %s", cmd, a)
		if a.Effect != hooks.Refuse || !strings.Contains(a.Text, want) {
			t.Errorf("%q answers %+v, and wants a refusal naming %s", cmd, a, want)
		}
	}
	for _, cmd := range []string{"gh issue list", "gh pr view 3", "git status", "git log --oneline"} {
		if a := d.bash(cmd); a.Effect != hooks.Pass {
			t.Errorf("%q answers %+v, and wants a pass", cmd, a)
		}
	}
	bare := started(t, nil)
	if a := bare.bash("git push origin"); a.Effect != hooks.Pass {
		t.Errorf("without git-owns, git push answers %+v", a)
	}
}

// git-owns that is no SUBCOMMAND=COMMAND refuses the start, naming the entry.
func TestAMalformedGitOwnsRefusesTheStart(t *testing.T) {
	t.Parallel()
	h := hooks.New(hooks.Options{Root: t.TempDir()})
	fake, err := kerntest.New(h.Component)
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.Config("git-owns", []string{"push"}); err != nil {
		t.Fatal(err)
	}
	if err := fake.Start("hooks"); err == nil || !strings.Contains(err.Error(), `"push" is no SUBCOMMAND=COMMAND`) {
		t.Fatalf("git-owns [push] starts with %v", err)
	}
}

// holder holds every Stop, as a door that owes the agent's work holds it.
type holder struct{}

func (holder) DoorName() string { return "work" }
func (holder) Rule(ev *host.Event) host.Refusal {
	if ev.Name != "Stop" {
		return host.Refusal{}
	}
	return host.Refusal{Text: "the work owes its field report", Hold: true, Segment: -1}
}

// A door's hold answers hold with its text, and the guard denies the Stop
// with it; a native write into a managed file is refused whole, with no
// segment.
func TestAHoldAndAWholeRefusal(t *testing.T) {
	t.Parallel()
	d := started(t, nil, holder{})
	stop := d.hooks.Answer(hooks.Posted{Event: "Stop"})
	if stop.Effect != hooks.Hold || stop.String() != "hold the work owes its field report" || stop.Door != "work" {
		t.Fatalf("a Stop answers %+v", stop)
	}
	if reason := d.hooks.Component.Guard("hooks", "Stop", []byte(`{"hook_event_name":"Stop"}`)); reason != "the work owes its field report" {
		t.Errorf("the guard answers the Stop %q", reason)
	}
	w := d.hooks.Answer(hooks.Posted{Event: host.PreToolUse, Tool: "Write", Input: map[string]any{"file_path": filepath.Join(d.root, "docs", "a.md")}, Cwd: d.root})
	if w.Effect != hooks.Refuse || w.Door != "files" || w.Segment != "" || strings.HasPrefix(w.Text, "segment") {
		t.Errorf("a Write of a managed file answers %+v", w)
	}
}

// The host's own payload is read in either field style, through the posted
// payload and through the guard alike, and the started door fronts the files
// door: its own guard passes, so the refusal answers once, behind the switch.
func TestThePayloadAndTheGuardAnswerAsThePortAndTheFilesGuardStepsAside(t *testing.T) {
	t.Parallel()
	d := started(t, nil)
	args, _ := json.Marshal(map[string]any{"command": "echo x >> docs/a.md"})
	camel, _ := json.Marshal(map[string]any{"toolName": "bash", "toolArgs": string(args), "cwd": d.root})
	if a := d.hooks.Answer(hooks.Posted{Event: host.PreToolUseCamel, Payload: string(camel)}); a.Effect != hooks.Refuse || a.Door != "files" {
		t.Fatalf("the Copilot CLI's camelCase payload answers %+v", a)
	}
	if reason := d.hooks.Component.Guard("hooks", host.PreToolUseCamel, camel); !strings.Contains(reason, "docs/a.md") {
		t.Errorf("the guard answers %q", reason)
	}
	if reason := d.files.Component.Guard("files", host.PreToolUseCamel, camel); reason != "" {
		t.Errorf("the fronted files guard answers %q, and wants to pass", reason)
	}
	if _, err := d.fake.Call("hooks switch", "--off", "all"); err != nil {
		t.Fatal(err)
	}
	if reason := d.hooks.Component.Guard("hooks", host.PreToolUseCamel, camel); reason != "" {
		t.Errorf("with god mode the guard answers %q", reason)
	}
}

// A door no instance started answers nothing through the guard.
func TestAnUnstartedDoorGuardsNothing(t *testing.T) {
	t.Parallel()
	h := hooks.New(hooks.Options{Root: t.TempDir()}, holder{})
	if reason := h.Component.Guard("hooks", "Stop", []byte(`{}`)); reason != "" {
		t.Fatalf("an unstarted door answers %q", reason)
	}
}

// The door starts on a real index: its catalog holds, and its answer and
// switch ports are bound to its own verbs where the wiring binds them to
// nothing, so the bridgehead and the command reach them through the core.
func TestTheDoorStartsOnARealIndex(t *testing.T) {
	t.Parallel()
	h := hooks.New(hooks.Options{Root: t.TempDir()}, holder{})
	w, err := index.ParseWiring([]byte("[instances.hooks]\ncomponent = \"hooks\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Start(w, h.Component)
	if err != nil {
		t.Fatalf("the hooks door does not start on a real index: %v", err)
	}
	out, err := ix.Call("hooks switch", "--off", "work")
	if err != nil || out.Text != "the switch is on: the refusals of work are off" {
		t.Fatalf("hooks switch --off work answers %q, %v", out.Text, err)
	}
	if a := h.Answer(hooks.Posted{Event: "Stop"}); a.Effect != hooks.Pass || a.Door != "work" {
		t.Errorf("with work off a Stop answers %+v", a)
	}
}
