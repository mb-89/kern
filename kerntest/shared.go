package kerntest

import (
	"errors"
	"fmt"
	"strings"

	"kern/v4/index"
)

// Shared is one name two instances share in a wiring, as the components'
// declarations and the wiring's wires bind it: a switched-on reader's input
// bound to another switched-on instance's output, or its request port bound
// to another instance's verb. Nothing lists them by hand: SharedNames
// derives them from the catalog the index builds.
type Shared struct {
	// Reader and Writer are the two instances, ReaderComponent and
	// WriterComponent their components.
	Reader, ReaderComponent, Writer, WriterComponent string
	// Port is the reader's input port, or its request port where Request is
	// set; Out is the writer's output port, or its verb.
	Port, Out string
	Request   bool
	// Name is the name the wire binds: the output's name, or the verb as instance.verb.
	Name string
}

func (s Shared) String() string {
	if s.Request {
		return fmt.Sprintf("%s.%s asks %s.%s", s.Reader, s.Port, s.Writer, s.Out)
	}
	return fmt.Sprintf("%s.%s reads %s, which %s.%s writes", s.Reader, s.Port, s.Name, s.Writer, s.Out)
}

// SharedNames derives every name two switched-on instances of w share from
// the components' declarations and the wiring, in the catalog's order. It
// refuses a wiring the index refuses.
func SharedNames(w index.Wiring, components ...*index.Component) ([]Shared, error) {
	cat, err := index.Collect(w, components...)
	if err != nil {
		return nil, err
	}
	insts := map[string]index.InstanceInfo{}
	for _, in := range cat.Instances {
		insts[in.Name] = in
	}
	var out []Shared
	for _, in := range cat.Instances {
		if !in.Enabled {
			continue
		}
		for _, p := range in.Inputs {
			inst, port, ok := cut(p.Writer)
			if w, found := insts[inst]; ok && found && w.Enabled && inst != in.Name {
				out = append(out, Shared{Reader: in.Name, ReaderComponent: in.Component, Writer: inst, WriterComponent: w.Component,
					Port: p.Port.Port, Out: port, Name: p.Name})
			}
		}
		for _, r := range in.Requests {
			inst, verb, ok := cut(r.Verb)
			if w, found := insts[inst]; ok && found && w.Enabled && inst != in.Name {
				out = append(out, Shared{Reader: in.Name, ReaderComponent: in.Component, Writer: inst, WriterComponent: w.Component,
					Port: r.Port, Out: verb, Request: true, Name: r.Verb})
			}
		}
	}
	return out, nil
}

// cut splits instance.port at its last dot: a nested instance holds slashes, never a dot.
func cut(s string) (inst, port string, ok bool) {
	i := strings.LastIndexByte(s, '.')
	if i <= 0 || i == len(s)-1 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

// CheckShared is Check over a complete wiring that also holds every name
// its switched-on instances share to the pool (SharedNames): the reader's
// file states an expectation on the port or request port the wire binds,
// and the writer's file claims that expectation's name on the output or verb
// the wire binds it to. So no reader reads a shared name its writer's test
// never meets. It answers each shared name that is not so pooled as
// unpooled, naming the wire, beside what Check answers. mods are every
// component the wiring names.
func CheckShared(w index.Wiring, mods ...Module) error {
	return CheckSharedSince(environmentBase(), w, mods...)
}

// CheckSharedSince is CheckShared against base; a nil base holds every expectation.
func CheckSharedSince(base Base, w index.Wiring, mods ...Module) error {
	comps := make([]*index.Component, len(mods))
	byName := map[string]Module{}
	for i, m := range mods {
		comps[i] = m.Component
		byName[m.Component.Name()] = m
	}
	shared, err := SharedNames(w, comps...)
	if err != nil {
		return err
	}
	files := map[string]Expectations{}
	read := func(component string) (Expectations, error) {
		if x, ok := files[component]; ok {
			return x, nil
		}
		x, err := byName[component].read()
		files[component] = x
		return x, err
	}
	var errs []error
	for _, s := range shared {
		if err := pooled(s, byName, read); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, CheckSince(base, w, mods...))
	return errors.Join(errs...)
}

// pooled answers why s is not pooled, or nil where it is.
func pooled(s Shared, byName map[string]Module, read func(string) (Expectations, error)) error {
	rx, err := read(s.ReaderComponent)
	if err != nil {
		return err
	}
	wx, err := read(s.WriterComponent)
	if err != nil {
		return err
	}
	what := "port"
	if s.Request {
		what = "request port"
	}
	names := map[string]bool{}
	for _, e := range rx.Expect {
		if (!s.Request && e.Port == s.Port) || (s.Request && e.Request == s.Port) {
			names[e.Name] = true
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("unpooled: %s, and %s states no expectation on its %s %s", s, fileOf(byName[s.ReaderComponent], s.ReaderComponent), what, s.Port)
	}
	out := "port"
	if s.Request {
		out = "verb"
	}
	for _, cl := range wx.Claims {
		if ((!s.Request && cl.Port == s.Out) || (s.Request && cl.Verb == s.Out)) && names[cl.Name] {
			delete(names, cl.Name)
		}
	}
	var errs []error
	for _, n := range sortedKeys(names) {
		errs = append(errs, fmt.Errorf("unpooled: %s, and %s claims no name %q on its %s %s", s, fileOf(byName[s.WriterComponent], s.WriterComponent), n, out, s.Out))
	}
	return errors.Join(errs...)
}

func fileOf(m Module, component string) string {
	if m.File == "" {
		return component + ", with no expectation file,"
	}
	return m.File
}
