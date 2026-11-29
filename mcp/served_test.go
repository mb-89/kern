package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"kern/v4/host"
	"kern/v4/index"
)

// servedCatalog is a core's catalog with one output served under one name,
// work-queue, beside a read-only command of the instance queue.
func servedCatalog(t *testing.T, serve string) index.Catalog {
	t.Helper()
	comp, err := index.ParseDeclaration([]byte(`name = "queue"
contract = 1
help = "The work queue."

[outputs.open]
type = "github.issues"
builtin = {}
help = "Everything open, each entry with its role, link and next step."
serve = "` + serve + `"
mcp = "Use it to see what is open and who it waits for."

[commands."queue list"]
usage = "queue list"
summary = "list the queue"
group = "Queue"
help = "list the queue"
class = "interactive"
read-only = true
mcp = "Lists the queue."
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

// queue is a served list as a work queue writes it.
var queue = host.NameValue{Name: "queue/open", Provided: true, Value: map[string]any{
	"read": "2026-11-29T13:00:00Z",
	"entries": []any{
		map[string]any{"role": "person", "title": "Decide the deck", "link": "https://example.org/d/1", "next": "answer the decision"},
		map[string]any{"role": "worker", "title": "kern#62", "link": "https://example.org/i/62", "next": "deliver", "branch": "one-command-lists-open"},
		map[string]any{"role": "worker", "title": "kern#63", "link": "https://example.org/i/63", "next": "start"},
		map[string]any{"role": "backlog", "title": "kern#70", "link": "https://example.org/i/70"},
	},
}}

// A served output is one tool of its name in snake_case, read-only, whose
// arguments are role, head, json and page; a call reads the output's name and
// answers it grouped by role, each entry with its link and next step.
func TestAServedOutputIsOneToolOfItsName(t *testing.T) {
	tools, err := Tools("app", servedCatalog(t, "work-queue"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, " ") != "status queue work_queue" {
		t.Fatalf("the tools are %v, and want status, queue and work_queue", names)
	}
	core := &fakeCore{running: true, names: map[string]host.NameValue{"queue/open": queue}}
	c := open(t, options(core, servedCatalog(t, "work-queue")))
	c.initialize()
	var list listed
	if err := json.Unmarshal(c.ask("tools/list", map[string]any{}), &list); err != nil {
		t.Fatal(err)
	}
	for _, tl := range list.Tools {
		if tl.Name != "work_queue" {
			continue
		}
		props, _ := tl.InputSchema["properties"].(map[string]any)
		if len(props) != 4 || props["role"] == nil || props["head"] == nil || props["json"] == nil || props["page"] == nil || !tl.Annotations.ReadOnly {
			t.Fatalf("work_queue takes %v, read-only %t, and wants role, head, json and page, read-only", props, tl.Annotations.ReadOnly)
		}
		if !strings.Contains(tl.Description, "Use it to see what is open") {
			t.Fatalf("work_queue is described %q, and wants its mcp line", tl.Description)
		}
	}
	r := c.call("work_queue", map[string]any{})
	want := "## person (1)\n\n- Decide the deck https://example.org/d/1\n  next: answer the decision\n\n## worker (2)\n\n- kern#62 https://example.org/i/62\n  next: deliver\n- kern#63 https://example.org/i/63\n  next: start\n\n## backlog (1)\n\n- kern#70 https://example.org/i/70"
	if r.IsError || r.Content[0].Text != want {
		t.Fatalf("work_queue answers %q, and wants\n%s", r.Content[0].Text, want)
	}
	r = c.call("work_queue", map[string]any{"role": "worker", "head": 1})
	if r.IsError || r.Content[0].Text != "## worker (1)\n\n- kern#62 https://example.org/i/62\n  next: deliver\n\n1 of 2 shown (--head 1)" {
		t.Fatalf("work_queue for one worker answers %q", r.Content[0].Text)
	}
	r = c.call("work_queue", map[string]any{"role": "worker", "json": true})
	var got struct {
		Read    string           `json:"read"`
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal([]byte(r.Content[0].Text), &got); err != nil || got.Read == "" || len(got.Entries) != 2 || got.Entries[0]["branch"] != "one-command-lists-open" {
		t.Fatalf("work_queue as JSON answers %q, %v, and wants the value with the workers' two entries, every key kept", r.Content[0].Text, err)
	}
	if _, calls := core.record(); len(calls) != 0 {
		t.Fatalf("the core saw the calls %v, and wants the name read alone", calls)
	}
	c.hangUp()
}

// A value that holds no list of entries is answered as its JSON, and refuses
// role and head; one nothing provides says so; a negative head is refused.
func TestAServedValueIsRendered(t *testing.T) {
	sv := Served{Name: "work-queue", Wired: "queue/open"}
	plain := host.NameValue{Provided: true, Value: map[string]any{"due": 3}}
	if got, err := Render(sv, plain, View{}); err != nil || got != "{\n  \"due\": 3\n}" {
		t.Fatalf("a plain value renders %q, %v", got, err)
	}
	if _, err := Render(sv, plain, View{Role: "worker"}); err == nil || !strings.Contains(err.Error(), "holds no list of entries") {
		t.Fatalf("--role on a plain value answers %v", err)
	}
	if _, err := Render(sv, queue, View{Head: -1}); err == nil {
		t.Fatal("--head -1 is taken")
	}
	empty := host.NameValue{Value: map[string]any{"entries": []any{}}}
	if got, err := Render(sv, empty, View{Role: "integrator"}); err != nil || got != "Built-in: nothing is provided yet.\n\nwork-queue: no entries for integrator" {
		t.Fatalf("a built-in list renders %q, %v", got, err)
	}
	if _, err := Render(sv, host.NameValue{Error: "no name queue/open"}, View{}); err == nil || !strings.Contains(err.Error(), "reads queue/open") {
		t.Fatalf("a name the core lacks answers %v", err)
	}
	// The Go shape a component writes is the shape that is read.
	typed := host.NameValue{Provided: true, Value: Items{Entries: []Item{{Role: "worker", Title: "kern#62"}}}}
	if got, err := Render(sv, typed, View{}); err != nil || got != "## worker (1)\n\n- kern#62" {
		t.Fatalf("Items render %q, %v", got, err)
	}
}

// A served name whose tool takes another tool's name is refused by the
// catalog check, as is the index's refusal of a family served under one name.
func TestTheCatalogCheckRefusesAServedNameTaken(t *testing.T) {
	if _, err := Tools("app", servedCatalog(t, "queue"), nil); err == nil || !strings.Contains(err.Error(), `output open of instance queue is served as queue, and "queue" is no tool name of its own, it is instance queue's read-only tool's`) {
		t.Fatalf("a served name that takes the instance's tool answers %v", err)
	}
	if _, err := Tools("app", servedCatalog(t, "status"), nil); err == nil || !strings.Contains(err.Error(), "it is the door's own's") {
		t.Fatalf("a served name that takes the status tool answers %v", err)
	}
}
