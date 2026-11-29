package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"kern/v4/host"
	"kern/v4/index"
)

// Served is one output a component serves under one name (index.Port.Serve):
// the command line verb `<app> <name>` and the door's tool of that name in
// snake_case both read the name it is wired to, with the flags View holds.
type Served struct {
	// Name is the one name it is served under: work-queue.
	Name string
	// Instance and Port are the instance and the output that serve it.
	Instance, Port string
	// Wired is the name the wiring binds the output to, which is read.
	Wired string
	// Help is the output's help line, MCP when an agent reads it.
	Help, MCP string
}

// ServedOf answers the outputs the catalog's switched-on instances serve,
// by name; a served output the wiring binds to no name is served nowhere.
func ServedOf(c index.Catalog) []Served {
	var out []Served
	for _, in := range c.Instances {
		if !in.Enabled {
			continue
		}
		for _, p := range in.Outputs {
			if p.Serve == "" || p.Name == "" {
				continue
			}
			out = append(out, Served{Name: p.Serve, Instance: in.Name, Port: p.Port.Port, Wired: p.Name, Help: p.Help, MCP: p.ServeMCP})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// View is how a served output is read, the flags both its verb and its tool take.
type View struct {
	// Head keeps the first Head entries, after Role; 0 keeps every one.
	Head int `json:"head"`
	// Role keeps the entries whose role it is; empty keeps every role.
	Role string `json:"role"`
	// JSON prints the value as JSON, its entries kept as Head and Role keep them.
	JSON bool `json:"json"`
}

// Item is one entry of a served list: who is needed (its role, such as
// person, integrator, worker or backlog), what, its link and the one next
// step. A served value that holds a list of entries is an object with the key
// "entries" (Items); each entry may carry more keys, which the JSON keeps.
type Item struct {
	Role  string `json:"role"`
	Title string `json:"title"`
	Link  string `json:"link,omitempty"`
	Next  string `json:"next,omitempty"`
}

// Items is the shape of a served list, which --role and --head filter.
type Items struct {
	Entries []Item `json:"entries"`
}

// Render answers a served output's value as view reads it. A value holding
// a list of entries ("entries", each an object with its "role") is grouped
// by role in the order the roles first come, each entry with its link and
// its next step, and filtered by Role, then cut to Head, which the text says;
// any other value is its JSON, and refuses Role and Head.
func Render(s Served, v host.NameValue, view View) (string, error) {
	if v.Error != "" {
		return "", fmt.Errorf("%s reads %s: %s", s.Name, s.Wired, v.Error)
	}
	if view.Head < 0 {
		return "", fmt.Errorf("%s: --head %d keeps no entries; give 0 for every one", s.Name, view.Head)
	}
	var note string
	switch {
	case !v.Provided:
		note = "Built-in: nothing is provided yet."
	case v.Stale:
		note = "Stale: its writer stopped beating."
	}
	value, entries, listed := entriesOf(v.Value)
	if !listed && (view.Role != "" || view.Head > 0) {
		return "", fmt.Errorf("%s holds no list of entries, each naming its role: --role and --head filter only such a list", s.Name)
	}
	total := len(entries)
	if listed {
		kept := []map[string]any{}
		for _, e := range entries {
			if role, _ := e["role"].(string); view.Role == "" || role == view.Role {
				kept = append(kept, e)
			}
		}
		total = len(kept)
		if view.Head > 0 && len(kept) > view.Head {
			kept = kept[:view.Head]
		}
		entries = kept
		list := make([]any, len(kept))
		for i, e := range kept {
			list[i] = e
		}
		value["entries"] = list
	}
	if view.JSON || !listed {
		var data []byte
		var err error
		if listed {
			data, err = json.MarshalIndent(value, "", "  ")
		} else {
			data, err = json.MarshalIndent(v.Value, "", "  ")
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", s.Name, err)
		}
		if view.JSON {
			return string(data), nil
		}
		return strings.TrimSpace(note + "\n" + string(data)), nil
	}
	return grouped(s, note, entries, total, view), nil
}

// entriesOf answers a value as an object and its entries, where it holds a
// list of entries each an object.
func entriesOf(v any) (map[string]any, []map[string]any, bool) {
	var m map[string]any
	if err := index.Recode(v, &m); err != nil || m == nil {
		return nil, nil, false
	}
	raw, ok := m["entries"].([]any)
	if !ok {
		return nil, nil, false
	}
	entries := make([]map[string]any, 0, len(raw))
	for _, e := range raw {
		em, ok := e.(map[string]any)
		if !ok {
			return nil, nil, false
		}
		entries = append(entries, em)
	}
	return m, entries, true
}

// grouped is the text of a served list: a heading per role with its count,
// each entry with its link and next step, and a last line where Head cut it.
func grouped(s Served, note string, entries []map[string]any, total int, view View) string {
	var b strings.Builder
	if note != "" {
		b.WriteString(note + "\n\n")
	}
	var roles []string
	byRole := map[string][]map[string]any{}
	for _, e := range entries {
		role, _ := e["role"].(string)
		if _, seen := byRole[role]; !seen {
			roles = append(roles, role)
		}
		byRole[role] = append(byRole[role], e)
	}
	if len(entries) == 0 {
		what := "no entries"
		if view.Role != "" {
			what = "no entries for " + view.Role
		}
		fmt.Fprintf(&b, "%s: %s\n", s.Name, what)
	}
	for _, role := range roles {
		name := role
		if name == "" {
			name = "(no role)"
		}
		fmt.Fprintf(&b, "## %s (%d)\n\n", name, len(byRole[role]))
		for _, e := range byRole[role] {
			str := func(k string) string { v, _ := e[k].(string); return strings.TrimSpace(v) }
			line := "- " + str("title")
			if link := str("link"); link != "" {
				line += " " + link
			}
			b.WriteString(line + "\n")
			if next := str("next"); next != "" {
				b.WriteString("  next: " + next + "\n")
			}
		}
		b.WriteString("\n")
	}
	if len(entries) < total {
		fmt.Fprintf(&b, "%d of %d shown (--head %d)\n", len(entries), total, view.Head)
	}
	return strings.TrimSpace(b.String())
}
