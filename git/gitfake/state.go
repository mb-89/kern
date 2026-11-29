package gitfake

// The state file: the fake as SE's Python door shares it with the processes
// a test starts (SE_GIT_DOOR=fake:<state file>, written by SE's
// tests/fake_git.py StateFile). Each command reads the state, runs, and
// writes it back, under the lock SE's StateFile takes (<file>.flock), so a
// test, the processes it starts and kern's binary change one git. The
// testdata state, which the Python fake writes and both fakes answer alike,
// holds the two to one format.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kern/v4/git"
)

// StateFormat is the format a state file names.
const StateFormat = "se-git-door-state/1"

type stateRepository struct {
	Path      string            `json:"path"`
	Bare      bool              `json:"bare"`
	Head      string            `json:"head"`
	Index     map[string]string `json:"index"`
	Conflicts []string          `json:"conflicts"`
	Refs      map[string]string `json:"refs,omitempty"`
	Config    map[string]string `json:"config,omitempty"`
	Main      string            `json:"main,omitempty"`
}

type stateCommit struct {
	Tree          string   `json:"tree"`
	Parents       []string `json:"parents"`
	Message       string   `json:"message"`
	Author        []string `json:"author"`
	Committer     []string `json:"committer"`
	AuthorDate    string   `json:"author_date"`
	CommitterDate string   `json:"committer_date"`
}

// The fields of a state file the fake reads; what else it holds is kept as it is.
var stateFields = map[string]bool{"format": true, "repositories": true, "trees": true, "commits": true,
	"declining": true, "calls": true}

func init() {
	git.RegisterStateFile(func(path string) git.Backend { return stateFile{path} })
}

// stateDate is how a state file writes a date: Python's isoformat.
const stateDate = "2006-01-02T15:04:05-07:00"

// Load answers the fake a state file holds; its paths are relative to the
// file's folder, or absolute, slash-separated either way.
func Load(path string) (*Fake, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var format string
	if err := json.Unmarshal(fields["format"], &format); err != nil || format != StateFormat {
		return nil, fmt.Errorf("%s: git door state is %q, not %q", path, format, StateFormat)
	}
	var repositories []stateRepository
	var trees map[string]map[string]string
	declining, calls := map[string]string{}, [][]string{}
	for name, into := range map[string]any{"repositories": &repositories, "trees": &trees, "declining": &declining, "calls": &calls} {
		if raw, ok := fields[name]; ok {
			if err := json.Unmarshal(raw, into); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, name, err)
			}
		}
	}
	ids, commits, err := orderedCommits(fields["commits"])
	if err != nil {
		return nil, fmt.Errorf("%s: commits: %w", path, err)
	}
	folder := filepath.Dir(canonical(path))
	blobs := func(in map[string]string) (map[string]string, error) {
		out := map[string]string{}
		for name, blob := range in {
			content, err := base64.StdEncoding.DecodeString(blob)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, name, err)
			}
			out[name] = string(content)
		}
		return out, nil
	}
	f := New()
	f.calls = calls
	if trees != nil {
		f.trees = trees
	}
	for name, raw := range fields {
		if !stateFields[name] {
			f.extra[name] = raw
		}
	}
	for _, id := range ids {
		c := commits[id]
		tree, err := blobs(trees[c.Tree])
		if err != nil {
			return nil, err
		}
		when, err := time.Parse(time.RFC3339, c.CommitterDate)
		if err != nil {
			return nil, fmt.Errorf("%s: commit %s: %w", path, id, err)
		}
		authored := when
		if c.AuthorDate != "" {
			if authored, err = time.Parse(time.RFC3339, c.AuthorDate); err != nil {
				return nil, fmt.Errorf("%s: commit %s: %w", path, id, err)
			}
		}
		cm := &commit{tree: tree, parents: c.Parents, message: c.Message, when: when, authored: authored, treeKey: c.Tree}
		copy(cm.author[:], c.Author)
		copy(cm.committer[:], c.Committer)
		f.commits[id] = cm
		f.order = append(f.order, id)
	}
	for _, sr := range repositories {
		index, err := blobs(sr.Index)
		if err != nil {
			return nil, err
		}
		root := statePlace(folder, sr.Path)
		f.repos[root] = &repository{root: root, head: sr.Head, refs: orEmpty(sr.Refs), sym: map[string]string{},
			index: index, config: orEmpty(sr.Config), bare: sr.Bare, conflicts: sr.Conflicts}
	}
	for _, sr := range repositories { // a linked worktree shares its repository's refs and config
		if sr.Main != "" {
			main, ok := f.repos[statePlace(folder, sr.Main)]
			if !ok {
				return nil, fmt.Errorf("%s: %s names a repository the state lacks", path, sr.Path)
			}
			linked := f.repos[statePlace(folder, sr.Path)]
			linked.refs, linked.config, linked.common = main.refs, main.config, main.root
		}
	}
	for p, message := range declining {
		f.declining[statePlace(folder, p)] = message
	}
	return f, nil
}

// orderedCommits answers a state file's commits in the order it names them:
// the order they were made, which SE's Python fake counts on.
func orderedCommits(raw json.RawMessage) ([]string, map[string]stateCommit, error) {
	commits := map[string]stateCommit{}
	if len(raw) == 0 {
		return nil, commits, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, nil, fmt.Errorf("not an object")
	}
	var ids []string
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, nil, err
		}
		id, _ := t.(string)
		var c stateCommit
		if err := d.Decode(&c); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", id, err)
		}
		ids = append(ids, id)
		commits[id] = c
	}
	return ids, commits, nil
}

// statePlace answers the folder a state file's path names.
func statePlace(folder, p string) string {
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(folder, p)
	}
	return canonical(p)
}

// stateName answers how a state file names root: relative to its folder
// where root lies in it, so a state and its working trees move together;
// else absolute. Slash-separated either way.
func stateName(folder, root string) string {
	if rel, err := filepath.Rel(folder, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(root)
}

// Save writes the fake to a state file in the format Load reads and SE's
// Python fake reads, replacing the file whole.
func (f *Fake) Save(path string) error {
	folder := filepath.Dir(canonical(path))
	encode := func(files map[string]string) map[string]string {
		out := map[string]string{}
		for name, data := range files {
			out[name] = base64.StdEncoding.EncodeToString([]byte(data))
		}
		return out
	}
	trees := map[string]map[string]string{}
	for key, files := range f.trees {
		trees[key] = files
	}
	var commits bytes.Buffer
	commits.WriteString("{")
	for i, id := range f.order {
		cm := f.commits[id]
		key := cm.treeKey
		if key == "" {
			key = treeID(cm.tree, "")
		}
		if _, ok := trees[key]; !ok {
			trees[key] = encode(cm.tree)
		}
		parents := cm.parents
		if parents == nil {
			parents = []string{}
		}
		entry, err := json.Marshal(stateCommit{Tree: key, Parents: parents, Message: cm.message,
			Author: cm.author[:], Committer: cm.committer[:], AuthorDate: cm.authored.Format(stateDate),
			CommitterDate: cm.when.Format(stateDate)})
		if err != nil {
			return err
		}
		if i > 0 {
			commits.WriteString(",")
		}
		name, _ := json.Marshal(id)
		commits.Write(name)
		commits.WriteString(":")
		commits.Write(entry)
	}
	commits.WriteString("}")
	var roots []string
	for root := range f.repos {
		roots = append(roots, root)
	}
	sort.Strings(roots)
	repositories := []stateRepository{}
	for _, root := range roots {
		r := f.repos[root]
		conflicts := r.conflicts
		if conflicts == nil {
			conflicts = []string{}
		}
		sr := stateRepository{Path: stateName(folder, root), Bare: r.bare, Head: r.head, Index: encode(r.index), Conflicts: conflicts}
		if r.common != "" {
			sr.Main = stateName(folder, r.common)
		} else {
			sr.Refs, sr.Config = orEmpty(r.refs), orEmpty(r.config)
		}
		repositories = append(repositories, sr)
	}
	declining := map[string]string{}
	for root, message := range f.declining {
		declining[stateName(folder, root)] = message
	}
	calls := f.calls
	if calls == nil {
		calls = [][]string{}
	}
	fields := map[string]any{"format": StateFormat, "repositories": repositories, "trees": trees,
		"commits": json.RawMessage(commits.Bytes()), "declining": declining, "calls": calls}
	for name, raw := range f.extra {
		fields[name] = raw
	}
	data, err := json.MarshalIndent(fields, "", " ")
	if err != nil {
		return err
	}
	temporary := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(temporary, data, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// stateFile is the backend SE_GIT_DOOR=fake:<path> names: under the file's
// lock it reads the state, runs the command and writes the state back, the
// command among its calls.
type stateFile struct{ path string }

func (s stateFile) Run(ctx context.Context, c git.Command) (string, error) {
	fail := func(err error) error {
		return &git.Error{Command: c, Code: 128, Err: err, Stderr: err.Error() + "\n"}
	}
	held, err := os.OpenFile(s.path+".flock", os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return "", fail(err)
	}
	defer held.Close()
	if err := lock(held); err != nil {
		return "", fail(fmt.Errorf("%s: %w", held.Name(), err))
	}
	f, err := Load(s.path)
	if err != nil {
		return "", fail(err)
	}
	out, ran := f.Run(ctx, c)
	if err := f.Save(s.path); err != nil {
		return "", fail(err)
	}
	return out, ran
}
