// Package cli is the core's command line, the same for the bare core and for
// every application built on it: an application's main registers its
// components (index.Register), may add verbs of its own (Add) and a bare run
// (Bare), and calls Run with its own name. Its verbs are one table (verbs.go),
// which renders the usage, the help (`<name> help`) with every verb and the
// exit codes, and each verb's options (`<name> <verb> -h`).
//
// The root is the checkout the core serves: by default the nearest folder up
// from the working directory that holds .git, else the working directory.
// The home is the application's own folder, where it is installed: a root
// with no wiring of its own is served the home's (Source).
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	// The reader of SE_GIT_DOOR=fake:<state file>, so a test that starts a
	// kern binary reaches the fake it hands it (package git).
	_ "kern/v4/git/gitfake"
	"kern/v4/host"
	"kern/v4/index"
	"kern/v4/mcp"
)

// Greeting are the names and read-only commands the MCP door's greeting tool
// reads, in order: an application's main sets them before Run; none offers no
// greeting tool.
var Greeting []string

// Version is the application's version the MCP door names at initialize: an
// application's main may set it before Run; by default the build's own
// module version, "(devel)" for a binary built from a checkout.
var Version string

// HoldEnv names a file a served core waits for before it stands its bus: a
// test's way to show that `kern start` returns before the core answers.
const HoldEnv = "KERN_HOLD_START"

// StepWaitEnv names a duration that replaces the served core's StepWait, the
// silence it waits out from one step of a declared command: a test's way to
// show that a step that beats outlives it.
const StepWaitEnv = "KERN_STEP_WAIT"

// ReplyWaitEnv names a duration that bounds how long a served core's declared
// process may take to answer one step (host.Options.ReplyWait): a test's way
// to show that an answer the bus refuses fails the step at once.
const ReplyWaitEnv = "KERN_REPLY_WAIT"

// ReplyDefaultEnv names a duration that replaces NATS's own expiry of a reply
// permission that names none, two minutes, in a served core's bus
// (host.Options.ReplyDefault): a test's way to show in under a second that a
// step answers after a local phase longer than that expiry.
const ReplyDefaultEnv = "KERN_REPLY_DEFAULT"

func rootFlag(fs *flag.FlagSet) {
	fs.String("root", "", "the checkout the core serves")
}

func coreFlags(fs *flag.FlagSet) {
	rootFlag(fs)
	fs.String("home", "", "the application's own folder, whose wiring a root without one is served")
	fs.Duration("grace", host.Grace, "how long the core runs on once no session holds a lease")
	fs.Duration("idle", host.Idle, "how long the core runs without any event")
}

func mcpFlags(fs *flag.FlagSet) {
	coreFlags(fs)
	fs.Bool("tools", false, "print the tools the door would serve, as JSON in served order, and exit: starts no core, reads no input")
}

func statusFlags(fs *flag.FlagSet) {
	rootFlag(fs)
	fs.Duration("wait", 0, "how long to wait for a starting core to answer")
	fs.Bool("json", false, "print the health as JSON")
}

func hookFlags(fs *flag.FlagSet) {
	rootFlag(fs)
	fs.Duration("wait", host.HookWait, "how long to wait for the core's answer, a start included")
	fs.Int("unanswered", 0, "the exit code where no command answered the event")
}

// rooted is the checkout c names; where it finds none it says so and
// answers false.
func rooted(c *Call) (string, bool) {
	dir, err := rootOf(c.String("root"))
	if err != nil {
		fmt.Fprintf(c.Stderr, "%s %s: %v\n", c.Name, c.Verb, err)
		return "", false
	}
	return dir, true
}

func runStart(c *Call) int {
	dir, ok := rooted(c)
	if !ok {
		return 2
	}
	bin, err := os.Executable()
	if err != nil {
		fmt.Fprintf(c.Stderr, "%s start: no path to this binary: %v\n", c.Name, err)
		return 2
	}
	got, err := host.Start(host.Wall{}, dir, bin, serveArgs(c.String("home"), c.Duration("grace"), c.Duration("idle"))...)
	if err != nil {
		fmt.Fprintln(c.Stderr, err)
		return 2
	}
	fmt.Fprintf(c.Stdout, "%s: %s in %s\n", c.Name, got, dir)
	return 0
}

func runStatus(c *Call) int {
	dir, ok := rooted(c)
	if !ok {
		return 2
	}
	name, stdout := c.Name, c.Stdout
	st, err := host.WaitRunning(host.Wall{}, dir, c.Duration("wait"))
	if err != nil {
		fmt.Fprintf(c.Stderr, "%s status: %v\n", name, err)
		return 2
	}
	if c.Bool("json") {
		answer := map[string]any{"state": st.State, "health": st.Health}
		if st.Died != "" {
			answer["died"] = st.Died
		}
		data, _ := json.Marshal(answer)
		fmt.Fprintln(stdout, string(data))
	} else if st.Died != "" {
		fmt.Fprintf(stdout, "%s: %s in %s; %s\n", name, st.State, dir, DiedReport(dir, st.Died))
	} else if st.State == host.StateRunning {
		h := st.Health
		fmt.Fprintf(stdout, "%s: running in %s, pid %d, bus %s, %d session(s), %d instance(s), %d placed\n",
			name, dir, h.Pid, h.Bus, len(h.Sessions), len(h.Instances), len(h.Placements))
	} else {
		fmt.Fprintf(stdout, "%s: %s in %s\n", name, st.State, dir)
	}
	if st.State == host.StateStopped {
		return 1
	}
	return 0
}

func runStop(c *Call) int {
	dir, ok := rooted(c)
	if !ok {
		return 2
	}
	pid, err := host.AskStop(host.Wall{}, dir)
	if err != nil {
		fmt.Fprintln(c.Stderr, err)
		return 2
	}
	if pid == 0 {
		fmt.Fprintf(c.Stdout, "%s: not running in %s\n", c.Name, dir)
	} else {
		fmt.Fprintf(c.Stdout, "%s: stopped pid %d in %s\n", c.Name, pid, dir)
	}
	return 0
}

func runServe(c *Call) int {
	dir, ok := rooted(c)
	if !ok {
		return 2
	}
	return serve(c.Name, dir, c.String("home"), c.Duration("grace"), c.Duration("idle"), c.Stdout, c.Stderr)
}

func runMCP(c *Call) int {
	dir, err := rootOf(c.String("root"))
	if c.Bool("tools") {
		return listTools(c.Name, dir, c.String("home"), err, c.Stdout, c.Stderr)
	}
	// The door a host spawns never exits early: what keeps it from a core
	// is every call's answer instead.
	return door(c.Name, dir, c.String("home"), err, c.Duration("grace"), c.Duration("idle"), c.Stderr)
}

// serveArgs are the arguments after `serve --root <root>` that start and the
// door hand the core they start.
func serveArgs(home string, grace, idle time.Duration) []string {
	args := []string{"--grace", grace.String(), "--idle", idle.String()}
	if home != "" {
		args = append(args, "--home", home)
	}
	return args
}

// runHook posts the host's hook JSON, read from stdin, on hook.<event> and
// prints the answer as the host's hook JSON: a guard's deny (DenyOutput),
// the output of the command bound to the event, else the context the
// components told, on an event that carries context (HookOutput). A pass with nothing told prints nothing; so
// does every failure, which goes to stderr alone, with the exit code
// --unanswered names, 0 by default.
func runHook(c *Call) int {
	name, stdin, stdout, stderr := c.Name, c.Stdin, c.Stdout, c.Stderr
	unanswered := c.Int("unanswered")
	event := c.Lead
	if event == "" && c.Flags.NArg() > 0 {
		event = c.Flags.Arg(0)
	}
	dir, err := rootOf(c.String("root"))
	if err != nil {
		fmt.Fprintf(stderr, "%s hook: %v\n", name, err)
		return 0
	}
	payload, err := io.ReadAll(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "%s hook: stdin: %v\n", name, err)
		return 0
	}
	a, err := host.Post(host.Wall{}, dir, event, payload, c.Duration("wait"))
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "%s hook: %v\n", name, err)
		// A core that ended at its start is told once, on the first event
		// that carries context but SessionStart, whose start runs it and
		// whose greeting names it from the status (DiedEvents).
		if errors.Is(err, host.ErrNotRunning) && DiedEvents[event] {
			if said := host.TakeDied(dir); said != "" {
				out := HookOutput(event, host.HookAnswer{Context: name + ": failed: " + DiedReport(dir, said)})
				stdout.Write(append(out, '\n'))
				return 0
			}
		}
		// A core that stood and ended without its end, killed or crashed, is
		// told once too, with the last lines of its log.
		if errors.Is(err, host.ErrVanished) && DiedEvents[event] {
			if said, ok := host.TakeVanished(dir); ok {
				out := HookOutput(event, host.HookAnswer{Context: fmt.Sprintf(
					"%s: failed: the core ended without its end; the last lines of %s:\n%s", name, host.LogPath(dir), said)})
				stdout.Write(append(out, '\n'))
				return 0
			}
		}
	case a.Effect == host.Deny:
		stdout.Write(append(DenyOutput(event, payload, a.Reason), '\n'))
		fmt.Fprintln(stderr, a.Reason)
		return DenyExit
	case a.Effect == host.Output:
		if a.Output != "" {
			fmt.Fprintln(stdout, strings.TrimRight(a.Output, "\n"))
		}
		return 0
	case a.Error != "":
		fmt.Fprintf(stderr, "%s hook: %s\n", name, a.Error)
	default:
		if out := HookOutput(event, a); out != nil {
			stdout.Write(append(out, '\n'))
			return 0
		}
	}
	return unanswered
}

// ContextEvents are the host's events whose hook output hands the agent
// context: Claude Code reads hookSpecificOutput.additionalContext on these.
var ContextEvents = map[string]bool{"PostToolUse": true, "UserPromptSubmit": true, "SessionStart": true}

// DiedEvents are the events whose hook tells the session of a core that ended
// at its start: ContextEvents but SessionStart, which the start posts itself
// and whose output it does not show.
var DiedEvents = map[string]bool{"PostToolUse": true, "UserPromptSubmit": true}

// DiedReport says that the core ended at its start, the first lines it said
// and where its log holds the rest.
func DiedReport(root, said string) string {
	return fmt.Sprintf("the core ended at its start; it said:\n%s\n(%s holds all it said)", said, host.LogPath(root))
}

// DenyExit is the exit code of a hook the core denies. Every host reads exit
// code 2 of a PreToolUse hook as a refusal of the tool call: Claude Code then
// takes the JSON's reason, the Copilot CLI denies on it whatever JSON it reads,
// and VS Code hands the model the standard error, which holds the reason.
const DenyExit = 2

// DenyOutput is the host's hook JSON that denies the tool call of payload with
// reason, in the shape the payload's own field names say its host reads.
//   - Claude Code, VS Code and the Copilot CLI's VS Code compatible format
//     (a PascalCase event, snake_case fields such as tool_name) read
//     hookSpecificOutput's permissionDecision and permissionDecisionReason.
//   - The Copilot CLI's camelCase format (fields such as toolName) reads both
//     at the top level.
func DenyOutput(event string, payload []byte, reason string) []byte {
	if host.ParseToolCall(payload).Camel {
		out, _ := json.Marshal(map[string]string{"permissionDecision": "deny", "permissionDecisionReason": reason})
		return out
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": event, "permissionDecision": "deny", "permissionDecisionReason": reason}})
	return out
}

// HookOutput is the host's hook JSON for the core's answer to event: the
// context the components told, on an event that carries it; nil for none.
func HookOutput(event string, a host.HookAnswer) []byte {
	if a.Context == "" || !ContextEvents[event] {
		return nil
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": event, "additionalContext": a.Context}})
	return out
}

// serve runs the core until it ends: no session holds a lease, it is idle,
// it is asked to stop, or the process is interrupted.
func serve(name, root, home string, grace, idle time.Duration, stdout, stderr io.Writer) int {
	// Every run starts its lines in the core's log with its start, its boot
	// and its pid, so a report quotes the lines of its own run alone.
	fmt.Fprintln(stdout, host.StartLine(name, time.Now(), host.Boot(), os.Getpid()))
	if hold := os.Getenv(HoldEnv); hold != "" {
		for {
			if _, err := os.Stat(hold); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	// A core that ends at its start says why in its log and in the died file,
	// before it gives up the start's claim, so the status that waits on the
	// claim and the next hook find the cause (host.RecordDied).
	die := func(said string) int {
		fmt.Fprintln(stderr, said)
		_ = host.RecordDied(root, said)
		_ = os.Remove(host.ClaimPath(root))
		return 2
	}
	source := Source(root, home)
	w, err := Wiring(source)
	if err != nil {
		return die(fmt.Sprintf("%s serve: %v", name, err))
	}
	var stepWait time.Duration
	if v := os.Getenv(StepWaitEnv); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return die(fmt.Sprintf("%s serve: %s=%q is no duration, such as 60s", name, StepWaitEnv, v))
		}
		stepWait = d
	}
	var replyWait time.Duration
	if v := os.Getenv(ReplyWaitEnv); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return die(fmt.Sprintf("%s serve: %s=%q is no duration, such as 60s", name, ReplyWaitEnv, v))
		}
		replyWait = d
	}
	var replyDefault time.Duration
	if v := os.Getenv(ReplyDefaultEnv); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return die(fmt.Sprintf("%s serve: %s=%q is no duration, such as 60s", name, ReplyDefaultEnv, v))
		}
		replyDefault = d
	}
	core, err := host.Serve(host.Options{
		Root: root, Home: homeOf(root, source), Wiring: w, Components: index.Registered(), Grace: grace, Idle: idle, Log: stderr,
		StepWait: stepWait, ReplyWait: replyWait, ReplyDefault: replyDefault,
	})
	if err != nil {
		return die(err.Error())
	}
	fmt.Fprintf(stdout, "%s: serving %s, pid %d, bus %s\n", name, root, os.Getpid(), core.Health().Bus)
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	select {
	case <-core.Ended():
	case <-interrupt:
		core.Stop("interrupted")
		<-core.Ended()
	}
	fmt.Fprintf(stdout, "%s: ended, %s\n", name, core.Reason())
	return 0
}

// Wiring is the wiring a core serves in the checkout at root: wiring.toml
// where it has one, with the ad hoc overlay, .se/wiring.toml, which holds the
// instances `se component add` placed under the ignored .se/ (index.ReadWiring
// comment on Merge), read after it and merged into it.
func Wiring(root string) (index.Wiring, error) {
	var w index.Wiring
	path := filepath.Join(root, index.WiringFile)
	if _, err := os.Stat(path); err == nil {
		if w, err = index.ReadWiring(path); err != nil {
			return w, err
		}
	}
	overlay := filepath.Join(root, ".se", index.WiringFile)
	if _, err := os.Stat(overlay); err == nil {
		o, err := index.ReadWiring(overlay)
		if err != nil {
			return w, err
		}
		w.Merge(o)
	}
	return w, nil
}

// Source answers the folder whose wiring the core serves for the checkout at
// root: root itself where it has a wiring of its own (wiring.toml or the ad
// hoc overlay, Wiring), else home where it is given and has a wiring.toml, so
// an application installed in home serves its commands to a project that
// keeps none, else root.
func Source(root, home string) string {
	for _, own := range []string{filepath.Join(root, index.WiringFile), filepath.Join(root, ".se", index.WiringFile)} {
		if _, err := os.Stat(own); err == nil {
			return root
		}
	}
	if home == "" {
		return root
	}
	if abs, err := filepath.Abs(home); err == nil {
		if _, err := os.Stat(filepath.Join(abs, index.WiringFile)); err == nil {
			return abs
		}
	}
	return root
}

// homeOf is the core's Home: source where it is not root, else none.
func homeOf(root, source string) string {
	if source == root {
		return ""
	}
	return source
}

// door serves the MCP door over stdio until the client hangs up: the catalog
// the core would serve, read without it, and the core started detached, with
// grace and idle, or attached to, beside the protocol. A root it could not
// find (rooted) or no path to this binary leaves it serving, each call
// answering why it starts no core.
func door(name, root, home string, rooted error, grace, idle time.Duration, stderr io.Writer) int {
	o := doorOptions(name, root, home, rooted, stderr)
	bin, err := os.Executable()
	if err != nil {
		o.NoStart = fmt.Sprintf("no path to this binary: %v", err)
	}
	o.Core = mcp.Host{Root: root, Bin: bin, Args: serveArgs(home, grace, idle)}
	// SIGTERM, as a host ends its server, ends the door as EOF does: it returns the lease.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := mcp.Serve(ctx, o, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(stderr, "%s mcp: %v\n", name, err)
		return 2
	}
	return 0
}

// listTools prints the tools the door would serve for root, as tools/list
// answers them (mcp.Listed), indented JSON in served order, and answers 0:
// it starts no core, takes no lease and reads no input. A root it could not
// find answers 2. A catalog the check
// refuses is said on stderr, as the door says it, and its tools listed all
// the same.
func listTools(name, root, home string, rooted error, stdout, stderr io.Writer) int {
	if rooted != nil {
		fmt.Fprintf(stderr, "%s mcp --tools: %v\n", name, rooted)
		return 2
	}
	o := doorOptions(name, root, home, rooted, stderr)
	tools, err := mcp.Listed(context.Background(), o)
	if err == nil {
		var data []byte
		if data, err = json.MarshalIndent(map[string]any{"tools": tools}, "", "  "); err == nil {
			_, err = fmt.Fprintf(stdout, "%s\n", data)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s mcp --tools: %v\n", name, err)
		return 2
	}
	return 0
}

// doorOptions are the door's options for root without its core: the
// application, the checkout and the catalog the core would serve.
func doorOptions(name, root, home string, rooted error, stderr io.Writer) mcp.Options {
	version := Version
	if info, ok := debug.ReadBuildInfo(); ok && version == "" {
		version = info.Main.Version
	}
	o := mcp.Options{App: name, Version: version, Root: root, Greeting: Greeting, Log: stderr}
	if rooted != nil {
		o.NoStart = rooted.Error()
	} else if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		o.Checkout = true
	}
	source := Source(root, home)
	w, err := Wiring(source)
	if err == nil {
		o.Catalog, err = host.Catalog(source, w, index.Registered())
	}
	o.CatalogErr = err
	return o
}

// rootOf answers the checkout: the folder given, else the nearest one up from
// the working directory that holds .git, else the working directory.
func rootOf(given string) (string, error) {
	if given != "" {
		abs, err := filepath.Abs(given)
		if err != nil {
			return "", err
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return "", fmt.Errorf("--root %s is no folder", given)
		}
		return abs, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for dir := wd; ; {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		up := filepath.Dir(dir)
		if up == dir {
			return wd, nil
		}
		dir = up
	}
}
