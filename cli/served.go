package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"kern/v4/host"
	"kern/v4/index"
	"kern/v4/mcp"
)

// servedFlags are a served output's verb's flags: the core's, how long to
// wait for it, and how the value is read (mcp.View).
func servedFlags(fs *flag.FlagSet) {
	coreFlags(fs)
	fs.Duration("wait", LintWait, "how long to wait for the core to run, a start included")
	fs.Int("head", 0, "keep the first N entries, after --role; 0 keeps every one")
	fs.String("role", "", "keep the entries of this role alone, as the entries name it")
	fs.Bool("json", false, "print the value as JSON, its entries kept as --role and --head keep them")
}

// servedGetWait bounds the read of a served output's name once the core runs.
const servedGetWait = 30 * time.Second

// servedArgs is the arguments text of a served output's verb.
const servedArgs = "[--root DIR] [--home DIR] [--wait D] [--head N] [--role ROLE] [--json]"

// getter reads one name of the core a call names.
type getter func(c *Call, name string) (host.NameValue, error)

// servedVerb is the verb of one served output (mcp.Served): it reads the
// name the output is wired to through get and prints it as its flags say
// (mcp.Render). It exits 0 with the value, 2 where it cannot read or render it.
func servedVerb(sv mcp.Served, get getter) Verb {
	return Verb{Name: sv.Name, Args: servedArgs, Doc: sv.Help, Exit: "2 where the value cannot be read or does not take --role or --head",
		Flags: servedFlags, Run: func(c *Call) int {
			v, err := get(c, sv.Wired)
			if err != nil {
				fmt.Fprintf(c.Stderr, "%s %s: %v\n", c.Name, sv.Name, err)
				return 2
			}
			out, err := mcp.Render(sv, v, mcp.View{Head: c.Int("head"), Role: c.String("role"), JSON: c.Bool("json")})
			if err != nil {
				fmt.Fprintf(c.Stderr, "%s %s: %v\n", c.Name, sv.Name, err)
				return 2
			}
			fmt.Fprintln(c.Stdout, out)
			return 0
		}}
}

// servedNamed answers the output the catalog serves under verb, where one does.
func servedNamed(c index.Catalog, verb string) (mcp.Served, bool) {
	for _, sv := range mcp.ServedOf(c) {
		if sv.Name == verb {
			return sv, true
		}
	}
	return mcp.Served{}, false
}

// runServed runs verb as the output the checkout's catalog serves under it,
// where one does, and answers false where none does: the table's verbs come
// first, so a served name a verb of the table takes is served by the MCP
// door alone. The root and the home are read from args as the verb reads
// them; a flag the verb does not take leaves it to the verb to refuse.
func runServed(name, verb string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, bool) {
	probe := flag.NewFlagSet(verb, flag.ContinueOnError)
	probe.SetOutput(io.Discard)
	servedFlags(probe)
	_ = probe.Parse(args)
	root, err := rootOf(probe.Lookup("root").Value.String())
	if err != nil {
		return 0, false
	}
	source := Source(root, probe.Lookup("home").Value.String())
	w, err := Wiring(source)
	if err != nil {
		return 0, false
	}
	cat, err := host.Catalog(source, w, index.Registered())
	if err != nil {
		return 0, false
	}
	sv, ok := servedNamed(cat, verb)
	if !ok {
		return 0, false
	}
	return call(name, servedVerb(sv, coreGet), args, stdin, stdout, stderr), true
}

// coreGet starts the core or attaches to it, waits for it to run, and reads
// one name.
func coreGet(c *Call, name string) (host.NameValue, error) {
	root, err := rootOf(c.String("root"))
	if err != nil {
		return host.NameValue{}, err
	}
	bin, err := os.Executable()
	if err != nil {
		return host.NameValue{}, fmt.Errorf("no path to this binary: %w", err)
	}
	if _, err := host.Start(host.Wall{}, root, bin, serveArgs(c.String("home"), c.Duration("grace"), c.Duration("idle"))...); err != nil {
		return host.NameValue{}, err
	}
	st, err := host.WaitRunning(host.Wall{}, root, c.Duration("wait"))
	switch {
	case err != nil:
		return host.NameValue{}, err
	case st.State != host.StateRunning:
		if st.Died != "" {
			return host.NameValue{}, fmt.Errorf("the core ended at its start; it said:\n%s", st.Died)
		}
		return host.NameValue{}, fmt.Errorf("the core is %s after %s", st.State, c.Duration("wait"))
	}
	ctx, cancel := host.Within(context.Background(), host.Wall{}, servedGetWait)
	defer cancel()
	return mcp.Host{Root: root}.Get(ctx, name)
}
