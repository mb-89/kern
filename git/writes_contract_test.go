package git_test

// The writes' contract: fetch, merge and push between repositories, and
// config, held against the fake, the fake behind a state file (every command
// read from the file and written back, as SE's processes share it) and real
// git, each case comparing what the repositories hold after.

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"kern/v4/git"
	"kern/v4/git/gitfake"
)

// writes runs a case against the fake, the state file and real git.
func writes(t *testing.T, c func(t *testing.T, d door)) {
	for _, kind := range []string{"fake", "state", "real"} {
		t.Run(kind, func(t *testing.T) {
			var b git.Backend = gitfake.New()
			switch kind {
			case "state":
				file := filepath.Join(t.TempDir(), "git-door.json")
				if err := gitfake.New().Save(file); err != nil {
					t.Fatal(err)
				}
				b = git.FromEnvironment("fake:" + file)
			case "real":
				b = isolated(t)
			}
			c(t, door{t, b})
		})
	}
}

// code runs git in dir and answers its exit code, failing the case where git
// says nothing of why it refused.
func (d door) code(dir string, args ...string) int {
	d.t.Helper()
	_, err := d.run(dir, nil, args...)
	var refused *git.Error
	if errors.As(err, &refused) {
		return refused.Code
	}
	if err != nil {
		d.t.Fatal(err)
	}
	return 0
}

// tree answers the id of the tree rev holds.
func (d door) tree(dir, rev string) string {
	d.t.Helper()
	return strings.TrimSpace(d.must(dir, "rev-parse", rev+"^{tree}"))
}

// commit answers the commit rev names.
func (d door) commit(dir, rev string) string {
	d.t.Helper()
	return strings.TrimSpace(d.must(dir, "rev-parse", rev))
}

// refs answers the refs dir holds, each by the tree its commit holds.
func (d door) refs(dir string) map[string]string {
	d.t.Helper()
	got := map[string]string{}
	for _, name := range split(d.must(dir, "for-each-ref", "--format=%(refname)")) {
		got[name] = d.tree(dir, name)
	}
	return got
}

// remotes answers a bare origin and a project src that pushes to it: a
// commit on main with a.txt, as SE's checkouts hold their remote.
func (d door) remotes() (origin, src string) {
	parent := d.t.TempDir()
	origin = filepath.Join(parent, "origin.git")
	d.must(parent, "init", "-q", "--bare", "-b", "main", "origin.git")
	src = d.project(map[string]string{"a.txt": "a\n"})
	d.must(src, "config", "remote.origin.url", origin)
	d.must(src, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	d.must(src, "config", "user.name", "alice")
	d.must(src, "config", "user.email", "alice@example.com")
	return origin, src
}

// next commits a change of name in dir.
func (d door) next(dir, name, text string) string {
	write(d.t, dir, name, text)
	d.must(dir, "add", "-A")
	d.must(dir, "commit", "-q", "-m", "change "+name)
	return d.commit(dir, "HEAD")
}

// push moves the remote's branch and tag: -u names the upstream, a branch
// new or fast-forwarded, its remote-tracking ref along; a move that is no
// fast-forward, a tag that exists, a lease that does not hold and the
// checked-out branch of a repository with a working tree are refused with
// exit code 1, the remote unchanged, and a deletion of what is not there
// changes nothing; +, a lease that holds and a deletion move it.
func TestPushMovesTheRemotesRefsAsGitDoes(t *testing.T) {
	writes(t, func(t *testing.T, d door) {
		origin, src := d.remotes()
		d.must(src, "push", "-q", "-u", "origin", "main")
		one := d.commit(src, "main")
		if got := d.commit(origin, "refs/heads/main"); got != one {
			t.Fatalf("origin's main is %q after the push, want %q", got, one)
		}
		if got := d.commit(src, "refs/remotes/origin/main"); got != one {
			t.Errorf("src's origin/main is %q, want %q", got, one)
		}
		for key, want := range map[string]string{"branch.main.remote": "origin", "branch.main.merge": "refs/heads/main"} {
			if got := strings.TrimSpace(d.must(src, "config", "--get", key)); got != want {
				t.Errorf("config %s is %q after push -u, want %q", key, got, want)
			}
		}
		d.must(src, "tag", "v1")
		d.must(src, "push", "-q", "origin", "v1")
		parent := t.TempDir()
		d.must(parent, "clone", "-q", origin, "k")
		k := filepath.Join(parent, "k")
		d.must(k, "config", "user.name", "bob")
		d.must(k, "config", "user.email", "bob@example.com")

		two := d.next(src, "a.txt", "a\ntwo\n")
		d.must(src, "push", "-q", "origin", "main")
		kOne := d.next(k, "b.txt", "b\n")
		before := d.refs(origin)
		if code := d.code(k, "push", "-q", "origin", "main"); code != 1 {
			t.Errorf("a push that is no fast-forward exits %d, want 1", code)
		}
		if code := d.code(k, "push", "-q", "--force-with-lease=refs/heads/main:"+one, "origin", "main"); code != 1 {
			t.Errorf("a push whose lease no longer holds exits %d, want 1", code)
		}
		d.must(src, "update-ref", "refs/tags/v1", "HEAD")
		if code := d.code(src, "push", "-q", "origin", "v1"); code != 1 {
			t.Errorf("a push of a tag that exists exits %d, want 1", code)
		}
		if code := d.code(k, "push", "-q", "origin", ":refs/heads/nothing"); code != 0 {
			t.Errorf("a deletion of a branch the remote lacks exits %d, want 0: git warns", code)
		}
		if got := d.refs(origin); !reflect.DeepEqual(got, before) {
			t.Errorf("refused pushes changed origin from %v to %v", before, got)
		}
		d.must(k, "push", "-q", "--force-with-lease=refs/heads/main:"+two, "origin", "main")
		if got := d.commit(origin, "refs/heads/main"); got != kOne {
			t.Errorf("a push whose lease holds left origin's main at %q, want %q", got, kOne)
		}
		d.must(src, "push", "-q", "origin", "+main:refs/heads/main")
		if got := d.commit(origin, "refs/heads/main"); got != two {
			t.Errorf("a forced push left origin's main at %q, want %q", got, two)
		}
		d.must(src, "push", "-q", "origin", "main:refs/heads/feat")
		d.must(src, "push", "-q", "origin", ":refs/heads/feat")
		if _, there := d.refs(origin)["refs/heads/feat"]; there {
			t.Error("a deleted branch is still on origin")
		}
		if _, there := d.refs(src)["refs/remotes/origin/feat"]; there {
			t.Error("a deleted branch is still src's remote-tracking ref")
		}
		d.must(k, "config", "remote.src.url", src)
		if code := d.code(k, "push", "-q", "src", "HEAD:main"); code != 1 {
			t.Errorf("a push to the checked-out branch of a working tree exits %d, want 1", code)
		}
		if got := d.commit(src, "main"); got != two {
			t.Errorf("the refused push moved src's main to %q", got)
		}
	})
}

// fetch brings the remote's branches to their remote-tracking refs and the
// tags of what it fetched; a branch the remote deleted stays until --prune;
// a refspec places a branch where it says, + moving it however it moved; a
// ref fetched without a place is FETCH_HEAD, its remote-tracking ref moved
// too. A ref or remote that is none fails with exit code 128, as does
// --unshallow of a whole clone.
func TestFetchBringsTheRemotesRefsAsGitDoes(t *testing.T) {
	writes(t, func(t *testing.T, d door) {
		origin, src := d.remotes()
		d.must(src, "push", "-q", "origin", "main", "main:refs/heads/feat")
		parent := t.TempDir()
		d.must(parent, "clone", "-q", origin, "k")
		k := filepath.Join(parent, "k")
		two := d.next(src, "a.txt", "a\ntwo\n")
		d.must(src, "tag", "v2")
		d.must(src, "push", "-q", "origin", "main", "main:refs/heads/side", "v2", ":refs/heads/feat")
		d.must(k, "fetch", "-q", "origin")
		for ref, want := range map[string]string{"refs/remotes/origin/main": two, "refs/remotes/origin/side": two, "refs/tags/v2": two} {
			if got := d.commit(k, ref); got != want {
				t.Errorf("after fetch %s is %q, want %q", ref, got, want)
			}
		}
		if _, kept := d.refs(k)["refs/remotes/origin/feat"]; !kept {
			t.Error("fetch without --prune deleted origin/feat")
		}
		d.must(k, "fetch", "-q", "--prune", "origin")
		if _, kept := d.refs(k)["refs/remotes/origin/feat"]; kept {
			t.Error("fetch --prune kept origin/feat, which origin deleted")
		}
		three := d.next(src, "a.txt", "a\nthree\n")
		d.must(src, "push", "-q", "origin", "+main:refs/heads/side")
		d.must(k, "fetch", "-q", "origin", "+refs/heads/side:refs/remotes/origin/side")
		if got := d.commit(k, "refs/remotes/origin/side"); got != three {
			t.Errorf("fetch of a refspec left origin/side at %q, want %q", got, three)
		}
		d.must(src, "push", "-q", "origin", "main")
		d.must(k, "fetch", "-q", "origin", "refs/heads/main")
		if got, tracking := d.commit(k, "FETCH_HEAD"), d.commit(k, "refs/remotes/origin/main"); got != three || tracking != three {
			t.Errorf("fetch of a branch left FETCH_HEAD at %q and origin/main at %q, want %q", got, tracking, three)
		}
		if _, listed := d.refs(k)["FETCH_HEAD"]; listed {
			t.Error("for-each-ref lists FETCH_HEAD")
		}
		for name, args := range map[string][]string{
			"a ref that is none":       {"fetch", "-q", "origin", "refs/heads/nothing"},
			"a remote that is none":    {"fetch", "-q", "nothing"},
			"--unshallow of the whole": {"fetch", "-q", "--unshallow", "origin"},
		} {
			if code := d.code(k, args...); code != 128 {
				t.Errorf("fetch of %s exits %d, want 128", name, code)
			}
		}
		if got := strings.TrimSpace(d.must(k, "rev-parse", "--is-shallow-repository")); got != "false" {
			t.Errorf("a whole clone says it is shallow: %q", got)
		}
	})
}

// fiveLines is a file whose lines each side of a merge changes.
const fiveLines = "one\ntwo\nthree\nfour\nfive\n"

// merge of a branch HEAD has is already up to date; of one HEAD is behind
// moves HEAD forward, or with --no-ff makes a commit; of one apart from HEAD
// merges the two sides' lines into a commit on both, --ff-only refusing it
// with exit code 128. Changes to the same line conflict: exit code 1, the
// path conflicted until --abort, the working tree as it was after. A merge
// that would overwrite a local change, or an untracked file, is refused,
// changing nothing.
func TestMergeJoinsTheSidesAsGitDoes(t *testing.T) {
	writes(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{"f.txt": fiveLines})
		d.must(root, "config", "user.name", "alice")
		d.must(root, "config", "user.email", "alice@example.com")
		branch := func(name string) {
			d.must(root, "update-ref", "refs/heads/"+name, "HEAD")
			d.must(root, "checkout", "-q", name)
		}
		branch("feat")
		ahead := d.next(root, "f.txt", strings.Replace(fiveLines, "five", "FIVE", 1))
		d.must(root, "checkout", "-q", "main")
		d.must(root, "merge", "-q", "--ff-only", "feat")
		if got := d.commit(root, "main"); got != ahead {
			t.Fatalf("a fast-forward left main at %q, want feat's %q", got, ahead)
		}
		if got := d.must(root, "merge", "--no-edit", "feat"); got != "Already up to date.\n" {
			t.Errorf("a merge of what HEAD has says %q", got)
		}
		branch("other")
		d.next(root, "g.txt", "g\n")
		d.must(root, "checkout", "-q", "main")
		d.must(root, "merge", "-q", "--no-ff", "--no-edit", "other")
		noFF := d.commit(root, "main")
		if noFF == d.commit(root, "other") || d.tree(root, "main") != d.tree(root, "other") {
			t.Errorf("merge --no-ff did not make a commit holding other's tree")
		}
		d.next(root, "f.txt", strings.Replace(d.must(root, "show", "HEAD:f.txt"), "one", "ONE", 1))
		d.must(root, "checkout", "-q", "feat")
		d.next(root, "f.txt", strings.Replace(d.must(root, "show", "HEAD:f.txt"), "three", "THREE", 1))
		d.must(root, "checkout", "-q", "main")
		mainBefore, featTip := d.commit(root, "main"), d.commit(root, "feat")
		if code := d.code(root, "merge", "-q", "--ff-only", "feat"); code != 128 {
			t.Errorf("merge --ff-only of a side apart exits %d, want 128", code)
		}
		d.must(root, "merge", "-q", "--no-edit", "feat")
		merged := d.commit(root, "main")
		for _, side := range []string{mainBefore, featTip} {
			if d.code(root, "merge-base", "--is-ancestor", side, merged) != 0 || side == merged {
				t.Errorf("the merge commit %s does not descend from %s", merged, side)
			}
		}
		want := "ONE\ntwo\nTHREE\nfour\nFIVE\n"
		if got := d.must(root, "show", "main:f.txt"); got != want {
			t.Errorf("the merge holds f.txt %q, want %q", got, want)
		}
		if got := files(t, root)["f.txt"]; got != want {
			t.Errorf("the merge left f.txt %q on disk, want %q", got, want)
		}

		d.next(root, "f.txt", strings.Replace(want, "two", "main's", 1))
		d.must(root, "checkout", "-q", "feat")
		d.next(root, "f.txt", strings.Replace(want, "two", "feat's", 1))
		d.must(root, "checkout", "-q", "main")
		before, onDisk := d.commit(root, "main"), files(t, root)
		if code := d.code(root, "merge", "-q", "--no-edit", "feat"); code != 1 {
			t.Errorf("a conflicting merge exits %d, want 1", code)
		}
		if got := split(d.must(root, "diff", "--name-only", "--diff-filter=U")); !reflect.DeepEqual(got, []string{"f.txt"}) {
			t.Errorf("the conflicted paths are %v", got)
		}
		d.must(root, "merge", "--abort")
		if got := d.commit(root, "main"); got != before || !reflect.DeepEqual(files(t, root), onDisk) {
			t.Errorf("after merge --abort main is %q, the files %v; want %q, %v", got, files(t, root), before, onDisk)
		}
		if code := d.code(root, "merge", "--abort"); code != 128 {
			t.Errorf("merge --abort with no merge exits %d, want 128", code)
		}

		d.must(root, "checkout", "-q", "other")
		d.next(root, "f.txt", strings.Replace(want, "four", "other's", 1))
		d.next(root, "h.txt", "h\n")
		d.must(root, "checkout", "-q", "main")
		write(t, root, "f.txt", "a local change\n")
		if code := d.code(root, "merge", "-q", "--no-edit", "other"); code == 0 {
			t.Error("a merge over a local change succeeded")
		}
		write(t, root, "f.txt", d.must(root, "show", "HEAD:f.txt"))
		write(t, root, "h.txt", "untracked\n")
		if code := d.code(root, "merge", "-q", "--no-edit", "other"); code == 0 {
			t.Error("a merge over an untracked file succeeded")
		}
		if got := d.commit(root, "main"); got != before {
			t.Errorf("refused merges moved main to %q", got)
		}
	})
}

// config <key> <value> sets a key the next command reads, through the state
// file too.
func TestConfigSetsAKeyTheNextCommandReads(t *testing.T) {
	writes(t, func(t *testing.T, d door) {
		root := t.TempDir()
		d.must(root, "init", "-q", "-b", "main")
		d.must(root, "config", "branch.main.remote", "origin")
		if got := strings.TrimSpace(d.must(root, "config", "--get", "branch.main.remote")); got != "origin" {
			t.Errorf("config --get answers %q", got)
		}
	})
}
