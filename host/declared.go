package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"kern/v4/bus"
	"kern/v4/index"
)

// The waits of the core on a declared component's process.
const (
	// AttachWait is how long a call to a command of a declared instance waits
	// for its process to attach, as one the core just placed does in milliseconds.
	AttachWait = 10 * time.Second
	// StepWait is how long the core waits for word from one step of a
	// declared component's command: a step that says a line or beats on
	// say.<i> waits StepWait again, so a long step runs as long as its process
	// lives. It is the work model's stall rule, ten minutes, so a process
	// that pauses (a long subprocess, a machine under load) is not failed
	// while a session would still wait on it.
	StepWait = 10 * time.Minute
	// VerbWait is how long the core waits for one request on a verb from a
	// declared component's process.
	VerbWait = 60 * time.Second
	// CallBeat is how often the core beats on a streaming call's progress
	// subject while the call runs, and a declared process on say.<i> while
	// its step runs (the Python SDK's runner).
	CallBeat = 5 * time.Second
)

// DeclarationDirs are where, under the checkout, the core finds the
// component.toml of a component no binary carries: components/<name>/ for one
// the application keeps, .se/components/<name>/ for an ad hoc one.
var DeclarationDirs = []string{"components", filepath.Join(".se", "components")}

// declarations reads the component.toml of every component the wiring names
// and no Go component answers, and refuses two instances of one: each
// instance of a declared component is one process.
func declarations(root string, w index.Wiring, compiled []*index.Component) ([]*index.Component, error) {
	have := map[string]bool{}
	for _, c := range compiled {
		have[c.Name()] = true
	}
	read := map[string]int{}
	var out []*index.Component
	for _, in := range w.Instances {
		if have[in.Component] {
			continue
		}
		if line, twice := read[in.Component]; twice {
			return nil, fmt.Errorf("kern serve: wiring line %d: instance %s: component %s is declared by its component.toml, and instance on line %d already runs it: one instance per declared component", in.Line, in.Name, in.Component, line)
		}
		var path string
		for _, dir := range DeclarationDirs {
			p := filepath.Join(root, dir, filepath.FromSlash(in.Component), index.DeclarationFile)
			if _, err := os.Stat(p); err == nil {
				path = p
				break
			}
		}
		if path == "" {
			continue // the catalog check names the missing component
		}
		c, err := index.ReadDeclaration(path)
		if err != nil {
			return nil, fmt.Errorf("kern serve: wiring line %d: instance %s: %w", in.Line, in.Name, err)
		}
		if c.Name() != in.Component {
			return nil, fmt.Errorf("kern serve: wiring line %d: instance %s: %s declares the component %s, not %s", in.Line, in.Name, path, c.Name(), in.Component)
		}
		read[in.Component] = in.Line
		out = append(out, c)
	}
	return out, nil
}

// Catalog answers the catalog the core would serve in the checkout at root
// with the wiring and the compiled components, without serving it: the
// declared components' component.toml read as the start reads them, and the
// catalog check run. A door that offers the core's commands before the core
// stands reads it (package mcp).
func Catalog(root string, w index.Wiring, compiled []*index.Component) (index.Catalog, error) {
	decls, err := declarations(root, w, compiled)
	if err != nil {
		return index.Catalog{}, err
	}
	return index.Collect(w, append(append([]*index.Component{}, compiled...), decls...)...)
}

// remote is a declared instance's process, as the index reaches it over the bus.
type remote struct {
	c    *Core
	inst string
}

func (r remote) Command(ctx context.Context, name string, s index.Step, say func(string)) (index.Answer, error) {
	var a index.Answer
	if err := r.c.waitAttached(r.inst); err != nil {
		return a, err
	}
	data, _ := json.Marshal(s)
	// The step's answer and its call's say.<i>.<call> ride one channel, so the
	// lines said before the answer are read before it, in their order; another
	// call's words ride its own subject, so calls side by side never crowd it.
	heard := make(chan *nats.Msg, 64)
	inbox := r.c.nc.NewRespInbox()
	said := bus.Say + bus.Subject(r.inst) + "." + bus.Token(s.Call)
	for _, subj := range []string{inbox, said} {
		sub, err := r.c.nc.ChanSubscribe(subj, heard)
		if err != nil {
			return a, fmt.Errorf("instance %s: command %q, step %d: %w", r.inst, name, s.Step, err)
		}
		defer func() { _ = sub.Unsubscribe() }()
	}
	if err := r.c.nc.PublishRequest(bus.Cmd+bus.Subject(r.inst)+"."+bus.Token(name), inbox, data); err != nil {
		return a, fmt.Errorf("instance %s: command %q, step %d: %w", r.inst, name, s.Step, err)
	}
	wait := r.c.o.StepWait
	quiet := r.c.o.Clock.After(wait)
	var live []string
	for {
		select {
		case m := <-heard:
			if m.Subject == said {
				var w struct {
					Line    *string `json:"line"`
					Refused string  `json:"refused"`
				}
				if json.Unmarshal(m.Data, &w) != nil {
					continue // no word of a step
				}
				if w.Refused != "" {
					// The process answered, and the bus refused its answer: the
					// step fails at once, never waiting out its step wait.
					err := fmt.Errorf("instance %s: command %q, step %d: the bus refused its answer: %s", r.inst, name, s.Step, w.Refused)
					r.Stop(name, s.Call, err.Error())
					return a, err
				}
				quiet = r.c.o.Clock.After(wait)
				if w.Line != nil {
					live = append(live, *w.Line)
					if say != nil {
						say(*w.Line)
					}
				}
				continue
			}
			if err := json.Unmarshal(m.Data, &a); err != nil {
				return a, fmt.Errorf("instance %s: command %q answers no result: %v", r.inst, name, err)
			}
			a.Lines = live
			return a, nil
		case <-quiet:
			err := fmt.Errorf("instance %s: command %q, step %d: no answer, line or beat within %v", r.inst, name, s.Step, wait)
			r.Stop(name, s.Call, err.Error())
			return a, err
		case <-r.c.done:
			err := fmt.Errorf("instance %s: command %q, step %d: the core ends", r.inst, name, s.Step)
			r.Stop(name, s.Call, err.Error())
			return a, err
		case <-ctx.Done():
			err := fmt.Errorf("instance %s: command %q, step %d: the call is given up: %w", r.inst, name, s.Step, context.Cause(ctx))
			r.Stop(name, s.Call, err.Error())
			return a, err
		}
	}
}

// Stop is the core's stop word for one call: published on the command's
// cmd.<i>.<command> without a reply, {"call", "stop"}, it tells the process
// that the core gave the call up, so what waits on it in the process ends.
func (r remote) Stop(name, call, reason string) {
	data, _ := json.Marshal(StopWord{Call: call, Stop: reason})
	_ = r.c.nc.Publish(bus.Cmd+bus.Subject(r.inst)+"."+bus.Token(name), data)
}

// StopWord is the body of the core's stop word on cmd.<i>.<command>.
type StopWord struct {
	Call string `json:"call"`
	Stop string `json:"stop"`
}

// Serve asks the process for one request on a verb, {"call", "request"},
// and waits VerbWait for its answer, or until ctx is done: the call that
// asked it is given up. Where it stops waiting, it tells the process with the
// stop word on the verb's io.<i>.<verb>, without a reply, {"call", "stop"},
// as Stop tells a command's, so the verb's code in the process ends too.
func (r remote) Serve(ctx context.Context, verb string, req json.RawMessage) (json.RawMessage, error) {
	if err := r.c.waitAttached(r.inst); err != nil {
		return nil, err
	}
	call := fmt.Sprintf("%d", r.c.asks.Add(1))
	data, _ := json.Marshal(map[string]any{"call": call, "request": req})
	ctx, cancel := Within(ctx, r.c.o.Clock, VerbWait)
	defer cancel()
	subject := bus.IOVerb + bus.Subject(r.inst) + "." + bus.Token(verb)
	m, err := r.c.nc.RequestWithContext(ctx, subject, data)
	if err != nil {
		if ctx.Err() != nil {
			why, _ := json.Marshal(StopWord{Call: call, Stop: fmt.Sprintf("instance %s: verb %s: the call is given up: %v", r.inst, verb, context.Cause(ctx))})
			_ = r.c.nc.Publish(subject, why)
		}
		return nil, fmt.Errorf("instance %s: verb %s: %w", r.inst, verb, err)
	}
	var a struct {
		Answer json.RawMessage `json:"answer"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(m.Data, &a); err != nil {
		return nil, fmt.Errorf("instance %s: verb %s answers no JSON: %v", r.inst, verb, err)
	}
	if a.Error != "" {
		return nil, errors.New(a.Error)
	}
	return a.Answer, nil
}

// Attach is what a declared instance's process commits first, on commit.<i>:
// the contract it speaks and its declaration's hash.
type Attach struct {
	Contract int    `json:"contract"`
	Hash     string `json:"hash"`
}

// attach takes a declared instance's attach, and refuses another contract or
// another declaration than the one the core read at its start.
func (c *Core) attach(inst string, a Attach) error {
	comp := c.declared[inst]
	switch {
	case comp == nil:
		return fmt.Errorf("instance %s is compiled in: only a declared component's process attaches", inst)
	case a.Contract != Contract:
		return fmt.Errorf("instance %s attaches with contract %d, and this core speaks contract %d", inst, a.Contract, Contract)
	case a.Hash != comp.DeclarationHash():
		return fmt.Errorf("instance %s attaches with the declaration hash %s, and the core read %s at its start: restart the core with the declaration the process runs", inst, a.Hash, comp.DeclarationHash())
	}
	c.mu.Lock()
	ch := c.attached[inst]
	select {
	case <-ch:
	default:
		close(ch)
	}
	c.mu.Unlock()
	if len(comp.Derivations()) > 0 {
		c.runInstance(inst, c.ix.Snapshot().Revision())
	}
	return nil
}

func (c *Core) isAttached(inst string) bool {
	c.mu.Lock()
	ch, ok := c.attached[inst]
	c.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// waitAttached waits for a declared instance's process to attach, up to AttachWait.
func (c *Core) waitAttached(inst string) error {
	c.mu.Lock()
	ch, ok := c.attached[inst]
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("no declared instance %s", inst)
	}
	select {
	case <-ch:
		return nil
	case <-c.done:
		return errors.New("the core ends")
	case <-c.o.Clock.After(AttachWait):
		return fmt.Errorf("instance %s has not attached within %v", inst, AttachWait)
	}
}

// runInstance tells a declared instance's process that an input moved: run.<i>.
func (c *Core) runInstance(inst string, rev uint64) {
	if !c.isAttached(inst) {
		return // its attach runs it
	}
	data, _ := json.Marshal(map[string]uint64{"revision": rev})
	_ = c.nc.Publish(bus.Run+bus.Subject(inst), data)
}

// inputs answers in.<i>: the instance's inputs by local port at the newest revision.
func (c *Core) inputs(m *nats.Msg) {
	inst := bus.Name(strings.TrimPrefix(m.Subject, bus.In))
	in, rev, err := c.ix.Inputs(inst)
	if err != nil {
		c.reply(m, map[string]string{"error": err.Error()})
		return
	}
	c.reply(m, map[string]any{"revision": rev, "inputs": in})
}

// CallAnswer is what call.<command> answers: the progress lines, the text of
// every step, or why the command failed.
type CallAnswer struct {
	Text  string   `json:"text"`
	Lines []string `json:"lines"`
	Error string   `json:"error,omitempty"`
}

// Progress is what the core publishes on a call's progress subject while the
// call runs: each line as a step says it, or a beat every CallBeat, so the
// caller waits as long as the call lives instead of a fixed time.
type Progress struct {
	Line string `json:"line,omitempty"`
	Beat bool   `json:"beat,omitempty"`
}

// call answers call.<command>: it runs the command with the arguments the
// body names, {"args": [...], "progress"?: <subject>}, and answers its lines
// and text. Where the body names a progress subject, one in the caller's own
// inbox, the core streams each line there as it is said, and beats there
// while the call runs (docs/go-core.md "Progress and long calls"). The call
// runs until it ends, its caller gives it up (call.core.abandon), or the core
// ends; given up, it answers its error at once (docs/go-core.md "A call
// given up").
func (c *Core) call(m *nats.Msg) {
	switch m.Subject {
	case StopSubject:
		return
	case AbandonSubject:
		c.abandon(m)
		return
	case LeaseSubject:
		c.lease(m)
		return
	case GuidanceSubject:
		c.writeGuidance(m)
		return
	case RootsSubject:
		c.writeRoots(m)
		return
	}
	c.event()
	name := bus.Word(strings.TrimPrefix(m.Subject, bus.Call))
	var body struct {
		Args     []string `json:"args"`
		Progress string   `json:"progress"`
	}
	if len(m.Data) > 0 {
		if err := json.Unmarshal(m.Data, &body); err != nil {
			c.reply(m, CallAnswer{Lines: []string{}, Error: fmt.Sprintf("call.%s: the body is no JSON of args: %v", bus.Token(name), err)})
			return
		}
	}
	if body.Progress != "" && !sameInbox(m.Reply, body.Progress) {
		c.reply(m, CallAnswer{Lines: []string{}, Error: fmt.Sprintf("call.%s: the progress subject %q lies outside the caller's inbox, the one its reply %q names", bus.Token(name), body.Progress, m.Reply)})
		return
	}
	ctx, cancel := c.running(m.Reply, name)
	go func() {
		defer cancel(nil)
		var say func(string)
		if body.Progress != "" {
			say = func(line string) { c.progress(body.Progress, Progress{Line: line}) }
		}
		stop := make(chan struct{})
		go c.watchCall(m.Reply, body.Progress, cancel, stop)
		r, err := c.ix.CallContext(ctx, name, say, body.Args...)
		close(stop)
		a := CallAnswer{Text: r.Text, Lines: append([]string{}, r.Lines...)}
		if err != nil {
			a.Error = err.Error()
		} else if ad, ok := c.adhocOf(name); ok {
			recordUse(c.o.Root, ad, c.activeSession(), c.o.Clock.Now())
		}
		cancel(nil) // off the health before its caller hears the answer
		c.reply(m, a)
	}()
}

// ErrCallerGaveUp is the cause of a call its caller gave up.
var ErrCallerGaveUp = errors.New("its caller gave it up")

// ErrCallerGone is the cause of a call whose caller's connection is gone,
// one killed outright among them: no connection hears its reply subject.
var ErrCallerGone = errors.New("its caller is gone: no connection hears its reply subject")

// ErrCoreEnds is the cause of a call the core gave up as it ends.
var ErrCoreEnds = errors.New("the core ends")

// runningCall is one call the core runs: its name, its start and how it is
// given up.
type runningCall struct {
	name    string
	started time.Time
	cancel  context.CancelCauseFunc
}

// running registers a call by its reply subject, with its name and start, so
// its caller can give it up and the health lists it, and ends it once the
// core ends; cancel unregisters it.
func (c *Core) running(reply, name string) (context.Context, context.CancelCauseFunc) {
	ctx, cancel := context.WithCancelCause(context.Background())
	c.mu.Lock()
	if reply != "" {
		c.calls[reply] = runningCall{name: name, started: c.o.Clock.Now(), cancel: cancel}
	}
	c.mu.Unlock()
	go func() {
		select {
		case <-c.done:
			cancel(ErrCoreEnds)
		case <-ctx.Done():
		}
	}()
	return ctx, func(cause error) {
		c.mu.Lock()
		delete(c.calls, reply)
		c.mu.Unlock()
		cancel(cause)
	}
}

// watchCall looks at a running call every CallBeat until stop closes or the
// core ends: it beats on the call's progress subject, where it names one, and
// gives the call up as if its caller had sent call.core.abandon where no
// connection hears its reply subject any more, so a caller killed outright,
// which sends no abandon, ends its call within one CallBeat, inside the lease
// lapse (docs/go-core.md "A call given up").
func (c *Core) watchCall(reply, progress string, cancel context.CancelCauseFunc, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-c.done:
			return
		case <-c.o.Clock.After(c.o.CallBeat):
			if progress != "" {
				c.progress(progress, Progress{Beat: true})
			}
			if reply != "" && c.bus.Unheard(reply, 0, c.o.Clock.Now) {
				cancel(ErrCallerGone)
				return
			}
		}
	}
}

// Abandon is the body of call.core.abandon: the reply subject of the call
// its caller gives up.
type Abandon struct {
	Call string `json:"call"`
}

// Abandoned is what call.core.abandon answers: whether a call of that reply
// subject ran and is now given up, or why the core refuses.
type Abandoned struct {
	Abandoned bool   `json:"abandoned"`
	Error     string `json:"error,omitempty"`
}

// abandon answers call.core.abandon: it gives up the running call whose
// reply subject the body names, one in the asker's own inbox, so a caller
// gives up only its own calls.
func (c *Core) abandon(m *nats.Msg) {
	var a Abandon
	if err := json.Unmarshal(m.Data, &a); err != nil || a.Call == "" {
		c.reply(m, Abandoned{Error: fmt.Sprintf("%s: the body names no call: %s", AbandonSubject, m.Data)})
		return
	}
	if !sameInbox(m.Reply, a.Call) {
		c.reply(m, Abandoned{Error: fmt.Sprintf("%s: the call %q lies outside the asker's inbox, the one its reply %q names", AbandonSubject, a.Call, m.Reply)})
		return
	}
	// Off the health before its asker hears it is given up: the call's own
	// goroutine unregisters it only once it returns.
	c.mu.Lock()
	rc, ok := c.calls[a.Call]
	delete(c.calls, a.Call)
	c.mu.Unlock()
	if ok {
		rc.cancel(ErrCallerGaveUp)
	}
	c.reply(m, Abandoned{Abandoned: ok})
}

func (c *Core) progress(subject string, p Progress) {
	data, _ := json.Marshal(p)
	_ = c.nc.Publish(subject, data)
}

// sameInbox says whether subject lies in the inbox the reply subject names:
// both under its first two tokens, _INBOX.<user in hex>, so a caller streams
// only to itself.
func sameInbox(reply, subject string) bool {
	parts := strings.SplitN(reply, ".", 3)
	if len(parts) < 3 || parts[0] != "_INBOX" {
		return false
	}
	prefix := parts[0] + "." + parts[1] + "."
	return strings.HasPrefix(subject, prefix) && len(subject) > len(prefix) && !strings.ContainsAny(subject, "*> ")
}

// adhocOf is the ad hoc component a command belongs to, where it is one: the
// command's instance is in the ad hoc set (usage.go).
func (c *Core) adhocOf(command string) (adHoc, bool) {
	info, ok := c.ix.Catalog().Command(command)
	if !ok {
		return adHoc{}, false
	}
	ad, ok := c.adhoc[info.Instance]
	return ad, ok
}

// activeSession is the session a call is counted against: the one whose lease
// the core touched last, since a tool's PostToolUse renews it around the call;
// "" where the core knows no session.
func (c *Core) activeSession() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	name, latest := "", time.Time{}
	for s, at := range c.sessions {
		if name == "" || at.After(latest) {
			name, latest = s, at
		}
	}
	return name
}
