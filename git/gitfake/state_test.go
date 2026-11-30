package gitfake_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"kern/v4/git"
	_ "kern/v4/git/gitfake" // registers the state-file reader
)

// stateCopy answers a copy of testdata/state: the commands through a state
// file write it back.
func stateCopy(t *testing.T) string {
	t.Helper()
	folder := t.TempDir()
	from := filepath.Join("testdata", "state")
	err := filepath.WalkDir(from, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		if e.IsDir() {
			return os.MkdirAll(filepath.Join(folder, rel), 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(folder, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

// The state file SE's Python fake writes (testdata/state, which SE's
// tests/test_git_door.py holds to what that fake writes) is answered by the
// backend SE_GIT_DOOR=fake:<state file> names as the Python fake answers it
// (answers.json), so the two readers hold to one format. A write through it
// lands in the file: the next command, and a fresh read, see it, and what the
// fake keeps as it found it stays.
func TestTheStateFileThePythonFakeWritesAnswersAlike(t *testing.T) {
	folder := stateCopy(t)
	data, err := os.ReadFile(filepath.Join(folder, "answers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var answers []struct {
		Args []string `json:"args"`
		Out  string   `json:"out"`
	}
	if err := json.Unmarshal(data, &answers); err != nil || len(answers) == 0 {
		t.Fatalf("answers.json: %v", err)
	}
	door := git.FromEnvironment("fake:" + filepath.Join(folder, "git-door.json"))
	for _, a := range answers {
		out, err := door.Run(context.Background(), git.Command{Dir: filepath.Join(folder, "repo"), Args: a.Args})
		if err != nil || out != a.Out {
			t.Errorf("git %s answers %q, %v; the Python fake answers %q", strings.Join(a.Args, " "), out, err, a.Out)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := door.Run(context.Background(), git.Command{Dir: filepath.Join(folder, "repo"), Args: args})
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	before := run("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(folder, "repo", "c.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "c.txt")
	run("-c", "user.name=alice", "-c", "user.email=alice@example.com", "commit", "-m", "add c.txt")
	after := run("rev-parse", "HEAD")
	if after == before {
		t.Fatalf("a commit through the state file left HEAD at %q", after)
	}
	if got := run("ls-tree", "-r", "--name-only", "HEAD"); got != "a.txt\nc.txt\ndir/b.txt\n" {
		t.Errorf("the commit holds %q", got)
	}
	if _, code := runCode(door, filepath.Join(folder, "repo"), "merge-base", "--is-ancestor", strings.TrimSpace(before), "HEAD"); code != 0 {
		t.Errorf("the commit's parent is not the HEAD before it")
	}
	var state map[string]json.RawMessage
	data, err = os.ReadFile(filepath.Join(folder, "git-door.json"))
	if err != nil || json.Unmarshal(data, &state) != nil {
		t.Fatalf("the written state: %v", err)
	}
	for _, kept := range []string{"format", "repositories", "trees", "commits", "declining", "calls"} {
		if _, ok := state[kept]; !ok {
			t.Errorf("the written state lacks %s", kept)
		}
	}
	var calls [][]string
	if json.Unmarshal(state["calls"], &calls) != nil || len(calls) != len(answers)+6 {
		t.Errorf("the written state's calls are %d, want each command run, %d", len(calls), len(answers)+6)
	}
}

// The testdata state keys each commit's tree by the id git gives it, the id the
// fake answers for <commit>^{tree}: SE's Python fake and kern's agree on it, so
// the state file stores no id of its own. The tree of a.txt alone is git's
// 08585692ce06452da6f82ae66b90d98b55536fca.
func TestTheStateFileKeysEachTreeByGitsTreeID(t *testing.T) {
	folder := stateCopy(t)
	data, err := os.ReadFile(filepath.Join(folder, "git-door.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Commits map[string]struct {
			Tree string `json:"tree"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(data, &state); err != nil || len(state.Commits) == 0 {
		t.Fatalf("git-door.json: %v", err)
	}
	door := git.FromEnvironment("fake:" + filepath.Join(folder, "git-door.json"))
	for id, c := range state.Commits {
		out, err := door.Run(context.Background(), git.Command{Dir: filepath.Join(folder, "repo"), Args: []string{"rev-parse", id + "^{tree}"}})
		if err != nil || strings.TrimSpace(out) != c.Tree {
			t.Errorf("commit %s keys its tree %s; git's tree id is %q, %v", id, c.Tree, out, err)
		}
	}
	out, err := door.Run(context.Background(), git.Command{Dir: filepath.Join(folder, "repo"), Args: []string{"rev-parse", "origin/main^{tree}"}})
	if err != nil || strings.TrimSpace(out) != "08585692ce06452da6f82ae66b90d98b55536fca" {
		t.Errorf("the tree of a.txt alone is %q, %v; git's is 08585692ce06452da6f82ae66b90d98b55536fca", out, err)
	}
}

// runCode runs git through b in dir, answering its output and exit code.
func runCode(b git.Backend, dir string, args ...string) (string, int) {
	out, err := b.Run(context.Background(), git.Command{Dir: dir, Args: args})
	var refused *git.Error
	if errors.As(err, &refused) {
		return out, refused.Code
	}
	return out, 0
}

// The variable names real git, a refusal, or the fake; anything else is
// refused, naming the variable.
func TestTheVariableNamesTheBackend(t *testing.T) {
	if reflect.TypeOf(git.FromEnvironment("real")) != reflect.TypeOf(git.Real{}) || git.FromEnvironment("") != nil {
		t.Fatal("real and unset are not real git and the default")
	}
	for value, says := range map[string]string{"refused": "may not run git", "other": "none of real"} {
		_, err := git.FromEnvironment(value).Run(context.Background(), git.Command{Args: []string{"status"}})
		var refused *git.Error
		if !errors.As(err, &refused) || !strings.Contains(refused.Stderr, says) {
			t.Errorf("%s=%s answers %v", git.Variable, value, err)
		}
	}
	folder := stateCopy(t)
	t.Setenv(git.Variable, "fake:"+filepath.Join(folder, "git-door.json"))
	out, err := git.Run(context.Background(), filepath.Join(folder, "repo"), "rev-parse", "HEAD")
	if err != nil || len(strings.TrimSpace(out)) != 40 {
		t.Fatalf("the door under the variable answers %q, %v", out, err)
	}
}

// A state file's history of merges answers merge-base, diff of a range,
// ls-tree and show through the backend SE_GIT_DOOR=fake:<state file> names:
// a merge reaches both its parents, two merges of the same pair have the
// newer of the two as their base, histories without a common commit have
// none, a linked worktree's --git-common-dir is its repository's .git, and
// each names its own top and HEAD's branch, a HEAD symbolic-ref sets kept.
func TestAStateFilesMergesAnswerTheReads(t *testing.T) {
	folder := t.TempDir()
	for _, dir := range []string{"repo", "wt"} {
		if err := os.Mkdir(filepath.Join(folder, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	trees := map[string]map[string]string{
		"t-r":  {"a.txt": b64("a\n")},
		"t-x":  {"a.txt": b64("a\n"), "x.txt": b64("x\n")},
		"t-y":  {"a.txt": b64("a\n"), "y.txt": b64("y\n")},
		"t-xy": {"a.txt": b64("a\n"), "x.txt": b64("x\n"), "y.txt": b64("y\n")},
		"t-z":  {"z.txt": b64("z\n")},
	}
	id := func(n byte) string { return strings.Repeat(string(n), 40) }
	commit := func(tree, when string, parents ...string) map[string]any {
		return map[string]any{"tree": tree, "parents": parents, "message": "m\n", "author": []string{"alice", "a@example.com"},
			"committer": []string{"alice", "a@example.com"}, "committer_date": when}
	}
	r, x, y, m, n, z := id('1'), id('2'), id('3'), id('4'), id('5'), id('6')
	state := map[string]any{
		"format": "se-git-door-state/1",
		"repositories": []map[string]any{
			{"path": "repo", "head": "refs/heads/main", "index": map[string]string{},
				"refs": map[string]string{"refs/heads/main": m, "refs/heads/cross": n, "refs/heads/side": y,
					"refs/heads/x": x, "refs/heads/other": z}},
			{"path": "wt", "head": "refs/heads/side", "index": map[string]string{}, "main": "repo"},
		},
		"trees": trees,
		"commits": map[string]any{
			r: commit("t-r", "2026-01-01T00:00:00Z"),
			x: commit("t-x", "2026-01-02T00:00:00Z", r),
			y: commit("t-y", "2026-01-03T00:00:00Z", r),
			m: commit("t-xy", "2026-01-04T00:00:00Z", x, y),
			n: commit("t-xy", "2026-01-04T00:00:00Z", y, x),
			z: commit("t-z", "2026-01-01T00:00:00Z"),
		},
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "git-door.json")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	door := git.FromEnvironment("fake:" + file)
	run := func(dir string, args ...string) (string, int) {
		out, err := door.Run(context.Background(), git.Command{Dir: filepath.Join(folder, dir), Args: args})
		var refused *git.Error
		if errors.As(err, &refused) {
			return out, refused.Code
		}
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out, 0
	}
	cases := []struct {
		dir  string
		args []string
		out  string
		code int
	}{
		{"repo", []string{"merge-base", "--is-ancestor", "side", "main"}, "", 0}, // through the merge's second parent
		{"repo", []string{"merge-base", "--is-ancestor", "main", "side"}, "", 1},
		{"repo", []string{"merge-base", "main", "side"}, y + "\n", 0},
		{"repo", []string{"merge-base", "main", "cross"}, y + "\n", 0}, // x and y are both best; y is newer
		{"repo", []string{"merge-base", "main", "other"}, "", 1},
		{"repo", []string{"diff", "--name-status", "x...side"}, "A\ty.txt\n", 0},
		{"repo", []string{"diff", "--name-status", "main..other"}, "D\ta.txt\nD\tx.txt\nD\ty.txt\nA\tz.txt\n", 0},
		{"repo", []string{"diff", "--name-status", "main...other"}, "", 128},
		{"repo", []string{"ls-tree", "-r", "--name-only", "main"}, "a.txt\nx.txt\ny.txt\n", 0},
		{"repo", []string{"show", "main:y.txt"}, "y\n", 0},
		{"wt", []string{"merge-base", "--is-ancestor", "x", "HEAD"}, "", 1},
		{"wt", []string{"branch", "--show-current"}, "side\n", 0}, // a linked worktree's own HEAD
		{"wt", []string{"rev-parse", "--abbrev-ref", "HEAD"}, "side\n", 0},
		{"wt", []string{"symbolic-ref", "HEAD"}, "refs/heads/side\n", 0},
		{"repo", []string{"symbolic-ref", "HEAD", "refs/heads/x"}, "", 0}, // kept in the state file
		{"repo", []string{"branch", "--show-current"}, "x\n", 0},
		{"wt", []string{"branch", "--show-current"}, "side\n", 0},
	}
	for _, c := range cases {
		if out, code := run(c.dir, c.args...); out != c.out || code != c.code {
			t.Errorf("git %v in %s answers %q, exit code %d; want %q, %d", c.args, c.dir, out, code, c.out, c.code)
		}
	}
	for _, dir := range []string{"repo", "wt"} {
		out, _ := run(dir, "rev-parse", "--show-toplevel")
		if got, want := filepath.FromSlash(strings.TrimSpace(out)), filepath.Join(canonical(t, folder), dir); got != want {
			t.Errorf("rev-parse --show-toplevel in %s answers %q, want %q", dir, got, want)
		}
		out, _ = run(dir, "rev-parse", "--git-common-dir")
		if got, want := filepath.FromSlash(strings.TrimSpace(out)), filepath.Join(canonical(t, folder), "repo", ".git"); got != want {
			t.Errorf("rev-parse --git-common-dir in %s answers %q, want %q", dir, got, want)
		}
	}
}

// canonical answers dir with its links resolved, as git names it (a
// temporary folder on macOS lies behind one).
func canonical(t *testing.T, dir string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}
