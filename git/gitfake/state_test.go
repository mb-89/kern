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

// The state file SE's Python fake writes (testdata/state, which SE's
// tests/test_git_door.py holds to what that fake writes) is answered by the
// backend SE_GIT_DOOR=fake:<state file> names as the Python fake answers it
// (answers.json), so the two readers hold to one format.
func TestTheStateFileThePythonFakeWritesAnswersAlike(t *testing.T) {
	folder := filepath.Join("testdata", "state")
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
	commit := git.Command{Dir: filepath.Join(folder, "repo"), Args: []string{"-c", "user.name=alice", "commit", "-m", "x"}}
	var refused *git.Error
	if _, err := door.Run(context.Background(), commit); !errors.As(err, &refused) || refused.Code != 129 ||
		!strings.Contains(refused.Stderr, "changes nothing") {
		t.Errorf("a commit through the state file answers %v", err)
	}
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
	t.Setenv(git.Variable, "fake:"+filepath.Join("testdata", "state", "git-door.json"))
	out, err := git.Run(context.Background(), filepath.Join("testdata", "state", "repo"), "rev-parse", "HEAD")
	if err != nil || len(strings.TrimSpace(out)) != 40 {
		t.Fatalf("the door under the variable answers %q, %v", out, err)
	}
}

// A state file's history of merges answers merge-base, diff of a range,
// ls-tree and show through the backend SE_GIT_DOOR=fake:<state file> names:
// a merge reaches both its parents, two merges of the same pair have the
// newer of the two as their base, histories without a common commit have
// none, and a linked worktree's --git-common-dir is its repository's .git.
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
	}
	for _, c := range cases {
		if out, code := run(c.dir, c.args...); out != c.out || code != c.code {
			t.Errorf("git %v in %s answers %q, exit code %d; want %q, %d", c.args, c.dir, out, code, c.out, c.code)
		}
	}
	for _, dir := range []string{"repo", "wt"} {
		out, _ := run(dir, "rev-parse", "--git-common-dir")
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
