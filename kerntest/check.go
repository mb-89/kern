package kerntest

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"kern/v4/index"
)

// Check is the completeness check over a wiring: among the components the
// wiring loads (its switched-on instances), every expectation of a loaded
// component is claimed by exactly one loaded component, and met by it, and
// every recording beside a loaded component's file still fits its
// expectation (ReadRecordings). It answers each expectation that is
// unclaimed, claimed twice or unmet, and each misfit recording, each
// with its own message naming the name, the expectation and the reader's
// file. Two components that claim one name pass where no wiring loads both.
// mods are the components the check may find loaded; one the wiring does not
// load is left out, its expectations and its claims with it.
//
// Each reader's file is read against the base BaseVariable names, if any. A
// new expectation its claimer does not meet is pending: the check refuses it
// as such, naming the claimer that must meet it, and appends it to
// ReportVariable's file, where it is set.
func Check(w index.Wiring, mods ...Module) error {
	return CheckSince(environmentBase(), w, mods...)
}

// CheckSince is Check against base; a nil base holds every expectation.
func CheckSince(base Base, w index.Wiring, mods ...Module) error {
	loaded := map[string]bool{}
	for _, in := range w.Instances {
		if in.Enabled {
			loaded[in.Component] = true
		}
	}
	byName := map[string]Module{}
	for _, m := range mods {
		n := m.Component.Name()
		if _, dup := byName[n]; dup {
			return fmt.Errorf("the check takes component %s twice", n)
		}
		if loaded[n] {
			byName[n] = m
		}
	}
	type claimer struct {
		m  Module
		cl Claim
	}
	pool := Pool{}
	claims := map[string][]claimer{}
	var misfit []error
	for _, n := range sortedKeys(byName) {
		m := byName[n]
		x, err := m.read()
		if err != nil {
			return err
		}
		// A recording is of the reader's file as it stands, pending or not:
		// a misfit refuses either way.
		if _, err := ReadRecordings(x); err != nil {
			misfit = append(misfit, err)
		}
		if x, err = since(base, x); err != nil {
			return err
		}
		pool.add(x)
		for _, cl := range x.Claims {
			claims[cl.Name] = append(claims[cl.Name], claimer{m, cl})
		}
	}
	var all []Expectation
	for _, es := range pool {
		all = append(all, es...)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].File != all[j].File {
			return all[i].File < all[j].File
		}
		return all[i].N < all[j].N
	})
	errs := misfit
	for _, e := range all {
		cs := claims[e.Name]
		switch len(cs) {
		case 0:
			errs = append(errs, fmt.Errorf("unclaimed: name %q: no loaded component claims %s of %s", e.Name, e, e.File))
		case 1:
			err := cs[0].m.meet(cs[0].cl, e)
			switch {
			case err == nil:
			case e.New:
				p := Pending{Expectation: e, Claimer: cs[0].m.Component.Name(), Why: err}
				errs = append(errs, p, report(p))
			default:
				errs = append(errs, unmet(cs[0].m, e, err))
			}
		default:
			names := make([]string, len(cs))
			for i, c := range cs {
				names[i] = c.m.Component.Name()
			}
			errs = append(errs, fmt.Errorf("claimed twice: name %q: %s, all loaded, claim %s of %s: exactly one may",
				e.Name, strings.Join(names, " and "), e, e.File))
		}
	}
	return errors.Join(errs...)
}
