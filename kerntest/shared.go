package kerntest

import (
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
