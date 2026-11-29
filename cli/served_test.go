package cli

import (
	"bytes"
	"strings"
	"testing"

	"kern/v4/host"
	"kern/v4/index"
	"kern/v4/mcp"
)

// queueCatalog is a catalog with one output served as work-queue.
func queueCatalog(t *testing.T) index.Catalog {
	t.Helper()
	comp, err := index.ParseDeclaration([]byte(`name = "queue"
contract = 1
help = "The work queue."

[outputs.open]
type = "github.issues"
builtin = {}
help = "Everything open."
serve = "work-queue"
mcp = "Use it to see what is open."
`))
	if err != nil {
		t.Fatal(err)
	}
	w, err := index.ParseWiring([]byte("[instances.queue]\ncomponent = \"queue\"\n\n[wires]\n\"queue.open\" = \"queue/open\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := index.Collect(w, comp)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A served output is the verb of its name: it reads the name its output is
// wired to and prints it as --role, --head and --json say, its -h naming
// those flags; a value it cannot render exits 2 naming why.
func TestAServedOutputIsTheVerbOfItsName(t *testing.T) {
	sv, ok := servedNamed(queueCatalog(t), "work-queue")
	if !ok || sv.Wired != "queue/open" || sv.Instance != "queue" {
		t.Fatalf("work-queue is served as %+v, %t", sv, ok)
	}
	if _, ok := servedNamed(queueCatalog(t), "queue"); ok {
		t.Fatal("queue, which no output serves, is a served verb")
	}
	value := host.NameValue{Provided: true, Value: mcp.Items{Entries: []mcp.Item{
		{Role: "person", Title: "Decide the deck", Link: "https://example.org/d/1", Next: "answer it"},
		{Role: "worker", Title: "kern#62", Link: "https://example.org/i/62", Next: "deliver"},
		{Role: "worker", Title: "kern#63", Link: "https://example.org/i/63", Next: "start"},
	}}}
	var read []string
	v := servedVerb(sv, func(_ *Call, name string) (host.NameValue, error) {
		read = append(read, name)
		return value, nil
	})
	run := func(args ...string) (string, string, int) {
		var stdout, stderr bytes.Buffer
		code := call("kern", v, args, nil, &stdout, &stderr)
		return stdout.String(), stderr.String(), code
	}
	out, stderr, code := run("--role", "worker", "--head", "1")
	if code != 0 || out != "## worker (1)\n\n- kern#62 https://example.org/i/62\n  next: deliver\n\n1 of 2 shown (--head 1)\n" {
		t.Fatalf("kern work-queue --role worker --head 1 exits %d with %q (stderr %q)", code, out, stderr)
	}
	if out, _, code = run("--json"); code != 0 || !strings.HasPrefix(out, "{\n  \"entries\": [") || strings.Count(out, `"role"`) != 3 {
		t.Fatalf("kern work-queue --json exits %d with %q", code, out)
	}
	if strings.Join(read, " ") != "queue/open queue/open" {
		t.Fatalf("the verb read %v, and wants queue/open once a run", read)
	}
	if out, _, code = run("-h"); code != 0 || !strings.Contains(out, "usage: kern work-queue "+servedArgs) || !strings.Contains(out, "-role") || !strings.Contains(out, "-head") || !strings.Contains(out, "-json") {
		t.Fatalf("kern work-queue -h exits %d with %q", code, out)
	}
	value = host.NameValue{Provided: true, Value: 3}
	if _, stderr, code = run("--role", "worker"); code != 2 || !strings.Contains(stderr, "kern work-queue: work-queue holds no list of entries") {
		t.Fatalf("--role on a plain value exits %d with %q", code, stderr)
	}
}
