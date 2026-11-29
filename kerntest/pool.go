package kerntest

import (
	"errors"
	"fmt"
	"strings"

	"kern/v4/index"
)

// Pool is the expectations of every reader whose file it read, by the name
// each pools under: no key names a component.
type Pool map[string][]Expectation

// ReadPool reads the expectation files at paths into one pool, each against
// the base BaseVariable names, if any: an expectation that base does not hold
// is new, and pending until its claimer meets it.
func ReadPool(paths ...string) (Pool, error) {
	return ReadPoolSince(environmentBase(), paths...)
}

// ReadPoolSince is ReadPool against base; a nil base holds every expectation.
func ReadPoolSince(base Base, paths ...string) (Pool, error) {
	p := Pool{}
	for _, path := range paths {
		x, err := ReadExpectations(path)
		if err != nil {
			return nil, err
		}
		if x, err = since(base, x); err != nil {
			return nil, err
		}
		p.add(x)
	}
	return p, nil
}

func (p Pool) add(x Expectations) {
	for _, e := range x.Expect {
		p[e.Name] = append(p[e.Name], e)
	}
}

// Setup sets up one given precondition in the claimer's own fake, as its own
// tests set its state up: it seeds the claimer's inputs and config, runs its
// commands, or prepares what its verbs reach.
type Setup func(f *Fake) error

// Module is a component as the pool sees it: its expectation file, which
// holds what it expects and what it claims, and the setup of each given
// precondition of an expectation it claims.
type Module struct {
	Component *index.Component
	// File is its expectation file; "" where it expects and claims nothing.
	File  string
	Given map[string]Setup
	// Start, where set, sets each fresh fake up to reach what the module
	// reaches, before the setup of the expectation's given: an I/O module's
	// config set and the component started (Fake.Start), against its fake
	// service in its tests and the real one in its hot test.
	Start Setup
	// Starts, where it holds an expectation's given, sets the fresh fake
	// up and starts it in place of Start, before the given's own setup, if
	// any: for a given that needs the module reached another way, such as
	// the GitHub component on its relay, which starts once.
	Starts map[string]Setup
	// Fresh, where set, makes the component each expectation is met by,
	// one of its own each time: for a component whose state lives in it,
	// such as an I/O module that starts once. Component is its declaration.
	Fresh func() *index.Component
}

func (m Module) read() (Expectations, error) {
	if m.File == "" {
		return Expectations{}, nil
	}
	x, err := ReadExpectations(m.File)
	if err != nil {
		return Expectations{}, err
	}
	return x, x.Check(m.Component)
}

// Meet holds m to every expectation in pool on the names it claims: each in a
// fake of its own, after the setup of its given. It answers each one m does
// not meet, naming the name, the expectation and the reader's file, except a
// new one, which is pending and fails nothing (MeetPending).
func (m Module) Meet(pool Pool) error {
	_, err := m.MeetPending(pool)
	return err
}

// MeetPending is Meet that also answers the pending expectations, for the
// writer's test to report, and appends each to ReportVariable's file, where
// it is set.
func (m Module) MeetPending(pool Pool) ([]Pending, error) {
	x, err := m.read()
	if err != nil {
		return nil, err
	}
	var pending []Pending
	var errs []error
	for _, cl := range x.Claims {
		for _, e := range pool[cl.Name] {
			err := m.meet(cl, e)
			switch {
			case err == nil:
			case e.New:
				p := Pending{Expectation: e, Claimer: m.Component.Name(), Why: err}
				pending = append(pending, p)
				errs = append(errs, report(p))
			default:
				errs = append(errs, unmet(m, e, err))
			}
		}
	}
	return pending, errors.Join(errs...)
}

func unmet(m Module, e Expectation, err error) error {
	return fmt.Errorf("unmet: name %q: %s does not meet %s of %s: %w", e.Name, m.Component.Name(), e, e.File, err)
}

// meet runs one expectation against the claim that claims it.
func (m Module) meet(cl Claim, e Expectation) error {
	_, err := m.answer(cl, e, reach{})
	return err
}

// answer runs one expectation against the claim that claims it, reaching
// what r sets up, and answers what met it, as JSON reads it: the value read
// or the answer given, after r's answer; nil where it met a refusal.
func (m Module) answer(cl Claim, e Expectation, r reach) (any, error) {
	c := m.Component
	if m.Fresh != nil {
		c = m.Fresh()
	}
	f, err := New(c)
	if err != nil {
		return nil, err
	}
	start, starts := m.Starts[e.Given]
	if !starts || e.Given == "" {
		start = m.Start
	}
	if start != nil {
		if err := start(f); err != nil {
			return nil, fmt.Errorf("starting it: %w", err)
		}
	}
	if e.Given != "" {
		setup, ok := m.Given[e.Given]
		switch {
		case !ok && !starts:
			return nil, fmt.Errorf("it sets up no given %q", e.Given)
		case ok:
			if err := setup(f); err != nil {
				return nil, fmt.Errorf("setting up given %q: %w", e.Given, err)
			}
		}
	}
	seen := func(v any) (any, error) {
		g, err := generic(v)
		if err != nil {
			return nil, err
		}
		if r.answer != nil {
			g = r.answer(g)
		}
		return g, nil
	}
	if e.Port != "" {
		if cl.Port == "" {
			return nil, fmt.Errorf("it claims the name with verb %s, and the expectation is a value read", cl.Verb)
		}
		v, err := f.written(cl.Port)
		if err != nil {
			return nil, err
		}
		got, err := seen(v)
		if err != nil {
			return nil, err
		}
		return got, Match("value", e.Value, got, e.Exact)
	}
	if cl.Verb == "" {
		return nil, fmt.Errorf("it claims the name on output %s, and the expectation is a request", cl.Port)
	}
	var verb index.VerbDecl
	for _, v := range m.Component.Verbs() {
		if v.Verb == cl.Verb {
			verb = v
		}
	}
	asked := plain(e.Ask)
	if r.ask != nil {
		if asked, err = generic(asked); err != nil {
			return nil, err
		}
		asked = r.ask(asked)
	}
	ask, err := convert(asked, verb.Req)
	if err != nil {
		return nil, fmt.Errorf("its verb %s cannot take the ask: %w", cl.Verb, err)
	}
	ans, err := f.BeginServe(cl.Verb, ask).Wait()
	switch {
	case e.Refused && err == nil:
		return nil, fmt.Errorf("its verb %s answers %s, and the expectation is a refusal", cl.Verb, show(ans))
	case e.Refused:
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("its verb %s refuses: %w", cl.Verb, err)
	}
	got, err := seen(ans)
	if err != nil {
		return nil, err
	}
	return got, Match("answer", e.Answer, got, e.Exact)
}

// written answers what output port reads once the setup ran: a derived
// output derived on the fake's inputs, a family as every key it holds.
func (f *Fake) written(port string) (any, error) {
	p, ok := f.outputs[port]
	if !ok {
		return nil, fmt.Errorf("component %s writes no output %q", f.c.Name(), port)
	}
	if p.Derived {
		if err := f.Derive(port); err != nil {
			return nil, err
		}
	}
	if !p.Family {
		v, err := f.Out(port)
		return v.V, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := map[string]any{}
	for at, v := range f.out {
		if key, ok := strings.CutPrefix(at, port+"/"); ok {
			keys[key] = v
		}
	}
	return keys, nil
}
