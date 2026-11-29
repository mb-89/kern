// Package kerntest is the fake core a component is tested against without the
// index running: the test seeds the inputs and config the component reads, by
// local name, hands each request port its answers, runs a derivation or a
// command, and reads the outputs it committed and the requests it made. It
// speaks the component contract and nothing more. A call it runs with Begin
// or BeginServe the test gives up as the core does (docs/go-core.md "A call
// given up"): Abandon as call.core.abandon, Gone as the dead-caller check.
//
// Expecting answers a component's tests from its own expectation file
// instead of seeds and answerers (docs/tests.md "Expectations"), so no test fakes
// the component on the other side; Module.Meet holds a writer to the pooled
// expectations it claims, and Check holds a wiring's components to every one.
package kerntest

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"kern/v4/host"
	"kern/v4/index"
)

// Answerer answers one request on a request port, as the I/O verb the wiring binds it to would.
type Answerer func(req any) (any, error)

// Fake holds one component's inputs, committed outputs and requests, by local
// name. Calls may run side by side, each in its own goroutine, as the core runs them.
type Fake struct {
	mu       sync.Mutex
	c        *index.Component
	inputs   map[string]index.Port
	outputs  map[string]index.Port
	requests map[string]index.RequestDecl
	seeded   map[string]any
	out      map[string]any
	answers  map[string]Answerer
	// instance is the instance the fake last started, which hears the host's
	// events; watchers are told each write it commits.
	instance string
	watchers []func(index.Write)
	asked    []index.Ask
	lines    []string
	// expect, where set, answers the inputs and requests: the component's
	// own expectations, under the givens its test names.
	expect *Expectations
	givens map[string]bool
	// recorded are the hot tests' recordings beside the expectation file,
	// by the place of the expectation each answers, and stale the lines
	// naming those older than their set age.
	recorded map[int]Recording
	stale    []string
}

// New takes a component, and refuses a broken declaration as the index's start would.
func New(c *index.Component) (*Fake, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	f := &Fake{
		c: c, inputs: map[string]index.Port{}, outputs: map[string]index.Port{}, requests: map[string]index.RequestDecl{},
		seeded: map[string]any{}, out: map[string]any{}, answers: map[string]Answerer{},
	}
	for _, p := range c.Inputs() {
		f.inputs[p.Port] = p
	}
	for _, k := range c.Config() {
		f.seeded[index.ConfigPrefix+k.Port] = k.Builtin
	}
	for _, p := range c.Outputs() {
		f.outputs[p.Port] = p
	}
	for _, r := range c.Requests() {
		f.requests[r.Port] = r
	}
	return f, nil
}

// Expecting takes a component and its expectation file, path, and answers
// its tests from that file alone: each input port reads the value its
// expectation states, and each request gets the answer or the refusal of the
// expectation whose ask it matches, under the givens Given names. Seed and
// Answer are refused, so no test fakes the component on the other side.
//
// Where an I/O module's hot test recorded the real answer to an expectation
// beside path (RecordingsFile), the fake answers with the recording instead
// of the value the expectation states; it refuses a recording that no longer
// fits its expectation, and Stale names each older than MaxAge (docs/tests.md
// "Hot tests").
func Expecting(c *index.Component, path string, opts ...Option) (*Fake, error) {
	o := options{now: time.Now, maxAge: RecordingAge}
	for _, opt := range opts {
		opt(&o)
	}
	f, err := New(c)
	if err != nil {
		return nil, err
	}
	x, err := ReadExpectations(path)
	if err != nil {
		return nil, err
	}
	if err := x.Check(c); err != nil {
		return nil, err
	}
	recs, err := ReadRecordings(x)
	if err != nil {
		return nil, err
	}
	f.expect, f.recorded, f.stale = &x, recs, staleOf(x, recs, o.now(), o.maxAge)
	return f, f.Given()
}

// stated answers what e states the port reads or the request is answered:
// its recording's where a hot test recorded one, else its own.
func (f *Fake) stated(e Expectation) any {
	if r, ok := f.recorded[e.N]; ok {
		if e.Port != "" {
			return r.Value
		}
		return r.Answer
	}
	if e.Port != "" {
		return e.Value
	}
	return e.Answer
}

// Given names the preconditions the test runs under: each input port reads
// the value of its expectation of one of these givens, else of the one with
// none, else its type's zero value; a request is answered by a matching
// expectation of these givens first, then by one with none. A given no
// expectation names is refused.
func (f *Fake) Given(givens ...string) error {
	if f.expect == nil {
		return fmt.Errorf("the fake of component %s reads no expectations: make it with Expecting", f.c.Name())
	}
	file := f.expect.File
	known := map[string]bool{}
	for _, e := range f.expect.Expect {
		known[e.Given] = true
	}
	active := map[string]bool{}
	for _, g := range givens {
		if g == "" || !known[g] {
			return fmt.Errorf("%s: no expectation is given %q", file, g)
		}
		active[g] = true
	}
	from := map[string]Expectation{}
	for _, e := range f.expect.Expect {
		if e.Port == "" {
			continue
		}
		prev, ok := from[e.Port]
		switch {
		case e.Given == "" && !ok:
			from[e.Port] = e
		case e.Given != "" && active[e.Given]:
			if ok && prev.Given != "" {
				return fmt.Errorf("%s: %s and %s both read port %s: name one of their givens", file, prev, e, e.Port)
			}
			from[e.Port] = e
		}
	}
	seeds := map[string]any{}
	for port, e := range from {
		v, err := convert(f.stated(e), f.inputs[port].Type)
		if err != nil {
			return fmt.Errorf("%s: %s: value: %w", file, e, err)
		}
		seeds[port] = v
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for port := range f.inputs {
		if !strings.HasPrefix(port, index.ConfigPrefix) {
			delete(f.seeded, port)
		}
	}
	for port, v := range seeds {
		f.seeded[port] = v
	}
	f.givens = active
	return nil
}

// Seed sets the value an input port reads; one it never seeds reads its
// type's zero value. A fake made with Expecting refuses it: the value is
// stated in the expectation file.
func (f *Fake) Seed(port string, v any) error {
	if f.expect != nil {
		return fmt.Errorf("component %s is answered from %s: state what port %s reads there", f.c.Name(), f.expect.File, port)
	}
	return f.seed(port, v)
}

func (f *Fake) seed(port string, v any) error {
	p, ok := f.inputs[port]
	switch {
	case !ok:
		return fmt.Errorf("component %s reads no input %q", f.c.Name(), port)
	case !index.Fits(v, p.Type):
		return fmt.Errorf("input %s takes %s, not %T", port, p.Type, v)
	}
	f.mu.Lock()
	f.seeded[port] = v
	f.mu.Unlock()
	return nil
}

// Config sets a config key's value; one it never sets is the key's built-in
// value. A key the component declares and no command reads is set too, for
// its inlet (Start).
func (f *Fake) Config(key string, v any) error {
	port := index.ConfigPrefix + key
	if _, ok := f.inputs[port]; !ok {
		for _, k := range f.c.Config() {
			if k.Port == key {
				if !index.Fits(v, k.Type) {
					return fmt.Errorf("config %s takes %s, not %T", key, k.Type, v)
				}
				f.mu.Lock()
				f.seeded[port] = v
				f.mu.Unlock()
				return nil
			}
		}
	}
	return f.seed(port, v)
}

// Answer hands a request port the answerer of every request made on it. A
// fake made with Expecting refuses it: the answer is stated in the
// expectation file.
func (f *Fake) Answer(port string, a Answerer) error {
	if f.expect != nil {
		return fmt.Errorf("component %s is answered from %s: state what request port %s is answered there", f.c.Name(), f.expect.File, port)
	}
	if _, ok := f.requests[port]; !ok {
		return fmt.Errorf("component %s has no request port %q", f.c.Name(), port)
	}
	f.mu.Lock()
	f.answers[port] = a
	f.mu.Unlock()
	return nil
}

// Start runs the component's inlet as the core's start does, for instance:
// it reads the fake's config, and what it commits joins the fake's outputs,
// held to its declaration. An I/O module's setup starts it so.
func (f *Fake) Start(instance string) error {
	f.mu.Lock()
	f.instance = instance
	f.mu.Unlock()
	return f.c.Start(instance, f.read, func(writes ...index.Write) error {
		if err := f.c.CheckWrites(writes); err != nil {
			return err
		}
		f.mu.Lock()
		for _, w := range writes {
			if w.Gone {
				delete(f.out, at(w.Port, w.Key))
				continue
			}
			f.out[at(w.Port, w.Key)] = w.Value
		}
		watchers := append([]func(index.Write){}, f.watchers...)
		f.mu.Unlock()
		for _, w := range writes {
			for _, fn := range watchers {
				fn(w)
			}
		}
		return nil
	})
}

// OnWrite tells fn each write the started component commits, once it holds
// it, in the order committed: an I/O module's setup answers what its
// component asks of the outside on it, such as a step the GitHub component's
// relay stands in its outbox. fn runs in the commit, so it may Hear, Out
// and Call, and a commit it makes is told too.
func (f *Fake) OnWrite(fn func(index.Write)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watchers = append(f.watchers, fn)
}

// Hear hands a host's event, such as a session's PostToolUse, to the
// instance the fake started, as the core's hook does, and answers what it
// refused.
func (f *Fake) Hear(event string, payload []byte) error {
	f.mu.Lock()
	instance := f.instance
	f.mu.Unlock()
	if instance == "" {
		return fmt.Errorf("component %s hears no event before it is started (Fake.Start)", f.c.Name())
	}
	return f.c.Hear(instance, event, payload)
}

// React runs the component's reaction for instance on the fake's inputs as
// they stand, as the core does after a commit that changes one: a test seeds
// the input it reacts to, such as the clock's second, then calls React.
func (f *Fake) React(instance string) error { return f.c.React(instance, f.read) }

// Derive runs the derivation of an output and commits what it answers.
func (f *Fake) Derive(port string) error {
	v, err := f.c.Derive(port, f.read)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.out[port] = v
	f.mu.Unlock()
	return nil
}

// Call runs a command with its arguments: it commits what each step writes,
// answers each request with its port's answerer, in order, and hands the
// answers to the continuation, as the core does. A failed answer stops the
// command with its reason. It answers every step's text, one line each.
func (f *Fake) Call(name string, args ...string) (string, error) {
	return f.CallSaying(name, nil, args...)
}

// CallSaying runs a command as Call does, and hands say each line the call
// says, as the core hands its caller the lines of its own call alone.
func (f *Fake) CallSaying(name string, say func(line string), args ...string) (string, error) {
	return f.callContext(context.Background(), name, say, args...)
}

// Running is a call the fake runs in its own goroutine, which the test gives
// up as the core gives a call up: Abandon as call.core.abandon does, Gone as
// the core's dead-caller check does once no connection hears the call's reply.
type Running struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{}
	answer any
	err    error
}

// Begin runs a command as CallSaying does, in its own goroutine: between its
// steps, and while one of its requests waits for its answerer, it ends once
// the call is given up, with the cause the core names, as index.CallContext.
func (f *Fake) Begin(name string, say func(line string), args ...string) *Running {
	return begin(func(ctx context.Context) (any, error) { return f.callContext(ctx, name, say, args...) })
}

// BeginServe serves one request on a verb of the component, an I/O
// component's, in its own goroutine, handing the verb the call's context, so
// a verb that waits lets go once the call is given up. A request the verb
// asks on its component's own request ports is answered as a command's is
// (Answer, or the expectation file).
func (f *Fake) BeginServe(verb string, req any) *Running {
	return begin(func(ctx context.Context) (any, error) {
		return f.c.Serve(index.Asking(ctx, func(port string, v any) (any, error) {
			r, ok := f.requests[port]
			switch {
			case !ok:
				return nil, fmt.Errorf("component %s has no request port %q", f.c.Name(), port)
			case !index.Fits(v, r.Req):
				return nil, fmt.Errorf("component %s: request port %s sends %s, not %T", f.c.Name(), port, r.Req, v)
			}
			a := index.Ask{Port: port, Value: v}
			ans, err := f.answerWithin(ctx, a)
			if err == nil {
				f.mu.Lock()
				f.asked = append(f.asked, a)
				f.mu.Unlock()
			}
			return ans, err
		}), verb, req)
	})
}

func begin(run func(context.Context) (any, error)) *Running {
	ctx, cancel := context.WithCancelCause(context.Background())
	r := &Running{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		r.answer, r.err = run(ctx)
		if ctx.Err() != nil { // given up: its answer, or the verb's own error, is dropped
			r.answer, r.err = nil, given(ctx)
		}
	}()
	return r
}

// Abandon gives the call up as call.core.abandon does, with
// host.ErrCallerGaveUp; it answers whether the call still ran, as the core's
// answer does.
func (r *Running) Abandon() bool { return r.end(host.ErrCallerGaveUp) }

// Gone gives the call up as the core's dead-caller check does once its
// caller's connection is gone, with host.ErrCallerGone.
func (r *Running) Gone() { r.end(host.ErrCallerGone) }

func (r *Running) end(cause error) bool {
	select {
	case <-r.done:
		return false
	default:
	}
	if r.ctx.Err() != nil {
		return false
	}
	r.cancel(cause)
	return true
}

// Wait answers the call's answer once it ended: a command's text, a verb's
// answer, or why it was given up, wrapping the cause.
func (r *Running) Wait() (any, error) {
	<-r.done
	if r.err != nil {
		return nil, r.err
	}
	return r.answer, nil
}

// given is the error of a call whose ctx is done, naming its cause, as the
// index names it; nil while it runs.
func given(ctx context.Context) error {
	if ctx.Err() == nil {
		return nil
	}
	return fmt.Errorf("kerntest: the call is given up: %w", context.Cause(ctx))
}

func (f *Fake) callContext(ctx context.Context, name string, say func(line string), args ...string) (string, error) {
	r, err := f.c.RunContext(ctx, name, f.read, args, nil)
	var text []string
	for {
		if err != nil {
			return strings.Join(text, "\n"), err
		}
		f.mu.Lock()
		f.lines = append(f.lines, r.Lines...)
		for _, w := range r.Writes {
			if w.Gone {
				delete(f.out, at(w.Port, w.Key))
				continue
			}
			f.out[at(w.Port, w.Key)] = w.Value
		}
		f.mu.Unlock()
		if say != nil {
			for _, l := range r.Lines {
				say(l)
			}
		}
		if r.Text != "" {
			text = append(text, r.Text)
		}
		answers := make([]any, 0, len(r.Requests))
		for i, a := range r.Requests {
			ans, err := f.answerWithin(ctx, a)
			if err != nil {
				r.Stopped(err.Error())
				return strings.Join(text, "\n"), fmt.Errorf("%s: request %d of %d, on %s, failed: %w", name, i+1, len(r.Requests), a.Port, err)
			}
			f.mu.Lock()
			f.asked = append(f.asked, a)
			f.mu.Unlock()
			answers = append(answers, ans)
		}
		if r.Then == nil {
			return strings.Join(text, "\n"), nil
		}
		if err := given(ctx); err != nil {
			r.Stopped(err.Error())
			return strings.Join(text, "\n"), err
		}
		r, err = r.Then(answers)
	}
}

// answerWithin answers a request with its port's answerer, and stops waiting
// for it once ctx is done, as the core stops waiting for a verb.
func (f *Fake) answerWithin(ctx context.Context, a index.Ask) (any, error) {
	if ctx.Done() == nil {
		return f.answer(a)
	}
	if err := given(ctx); err != nil {
		return nil, err
	}
	type answered struct {
		v   any
		err error
	}
	got := make(chan answered, 1)
	go func() {
		v, err := f.answer(a)
		got <- answered{v, err}
	}()
	select {
	case g := <-got:
		return g.v, g.err
	case <-ctx.Done():
		return nil, given(ctx)
	}
}

func (f *Fake) answer(a index.Ask) (any, error) {
	if f.expect != nil {
		return f.expected(a)
	}
	f.mu.Lock()
	ans, ok := f.answers[a.Port]
	f.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("request port %s has no answer: hand it one with Answer", a.Port)
	}
	v, err := ans(a.Value)
	if err != nil {
		return nil, err
	}
	if want := f.requests[a.Port].Ans; !index.Fits(v, want) {
		return nil, fmt.Errorf("request port %s reads %s, and its answerer gave %T", a.Port, want, v)
	}
	return v, nil
}

// expected answers a request from the fake's expectations: the first whose
// ask the request matches, one that holds its ask exact before one matched
// by type, and within each, of the test's givens before one of none.
func (f *Fake) expected(a index.Ask) (any, error) {
	f.mu.Lock()
	givens := f.givens
	f.mu.Unlock()
	for _, tier := range []struct{ exact, given bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
		for _, e := range f.expect.Expect {
			mine := e.Given == "" && !tier.given || e.Given != "" && tier.given && givens[e.Given]
			if e.Request != a.Port || !mine || exactAsk(e) != tier.exact || Match("ask", e.Ask, a.Value, e.Exact) != nil {
				continue
			}
			if e.Refused {
				return nil, fmt.Errorf("refused, as %s of %s expects", e, f.expect.File)
			}
			return convert(f.stated(e), f.requests[a.Port].Ans)
		}
	}
	return nil, fmt.Errorf("%s: no expectation answers the request %s on port %s: state it there", f.expect.File, show(a.Value), a.Port)
}

// exactAsk says whether e holds some of its ask exact.
func exactAsk(e Expectation) bool {
	for _, p := range e.Exact {
		if p == "ask" || strings.HasPrefix(p, "ask.") || strings.HasPrefix(p, "ask[") {
			return true
		}
	}
	return false
}

// Lines answers the progress lines every command run so far said, in order.
func (f *Fake) Lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.lines...)
}

// Requests answers the requests the component made and that were answered, in order.
func (f *Fake) Requests() []index.Ask {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]index.Ask{}, f.asked...)
}

// Out answers what the component committed to an output, or its built-in value while it committed nothing.
func (f *Fake) Out(port string) (index.Value, error) { return f.OutAt(port, "") }

// OutAt answers what the component committed to a family output at key, or its
// built-in value while it committed nothing there.
func (f *Fake) OutAt(port, key string) (index.Value, error) {
	p, ok := f.outputs[port]
	switch {
	case !ok:
		return index.Value{}, fmt.Errorf("component %s writes no output %q", f.c.Name(), port)
	case p.Family != (key != ""):
		return index.Value{}, fmt.Errorf("output %s of component %s: a family is read at a key, and only a family", port, f.c.Name())
	}
	f.mu.Lock()
	v, ok := f.out[at(port, key)]
	f.mu.Unlock()
	if ok {
		return index.Value{V: v, Provided: true}, nil
	}
	return index.Value{V: p.Builtin}, nil
}

// at is where a write to port at key stands among the fake's outputs.
func at(port, key string) string {
	if key == "" {
		return port
	}
	return port + "/" + key
}

func (f *Fake) read(port string) any {
	f.mu.Lock()
	v, ok := f.seeded[port]
	f.mu.Unlock()
	if ok {
		return v
	}
	if p, ok := f.inputs[port]; ok {
		return reflect.Zero(p.Type).Interface()
	}
	return nil
}
