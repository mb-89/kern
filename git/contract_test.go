package git_test

// The door's contract: what kern and SE's Go components rely on git to do,
// held once against real git and against the fake every other Go test uses
// (gitfake), as SE's tests/test_git_door.py holds SE's Python door. This file
// is the only Go test that runs real git on purpose; its real run sets its own
// home, global config and identity, so a runner's bare git config cannot
// change what it sees. Values git formats differently across versions (a UTC
// date as Z or +00:00) are compared parsed.

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"kern/v4/git"
	"kern/v4/git/gitfake"
)

var identity = []string{"-c", "user.name=alice", "-c", "user.email=alice@example.com"}

// isolated is real git with nothing of the machine's configuration: like a
// bare CI runner it knows no identity, and it may not guess one.
func isolated(t *testing.T) git.Backend {
	home := t.TempDir()
	config := filepath.Join(home, "gitconfig")
	text := "[user]\n\tuseConfigOnly = true\n[maintenance]\n\tauto = false\n[gc]\n\tauto = 0\n" +
		"[commit]\n\tgpgsign = false\n[core]\n\tautocrlf = false\n"
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return git.Real{Env: []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + config, "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME",
		"GIT_COMMITTER_EMAIL", "GIT_AUTHOR_DATE", "GIT_COMMITTER_DATE", "EMAIL", "GIT_DIR", "GIT_WORK_TREE"}}
}

// contract runs a case against the fake and against real git.
func contract(t *testing.T, c func(t *testing.T, d door)) {
	for _, kind := range []string{"fake", "real"} {
		t.Run(kind, func(t *testing.T) {
			b := git.Backend(gitfake.New())
			if kind == "real" {
				b = isolated(t)
			}
			c(t, door{t, b})
		})
	}
}

type door struct {
	t *testing.T
	b git.Backend
}

// run runs git in dir, answering its output and error.
func (d door) run(dir string, env []string, args ...string) (string, error) {
	return d.b.Run(context.Background(), git.Command{Dir: dir, Args: args, Env: env})
}

// must runs git in dir and fails the case where git refuses.
func (d door) must(dir string, args ...string) string {
	d.t.Helper()
	out, err := d.run(dir, nil, args...)
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// project answers a repository on main with files committed in one commit.
func (d door) project(files map[string]string) string {
	root := d.t.TempDir()
	d.must(root, "init", "-q", "-b", "main")
	for rel, text := range files {
		write(d.t, root, rel, text)
	}
	d.must(root, "add", "-A")
	d.must(root, append(identity, "commit", "-q", "-m", "first")...)
	return root
}

func split(out string) []string {
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line != "" {
			names = append(names, line)
		}
	}
	return names
}

// A commit without an identity is refused, naming it; one named with -c, or
// set in the repository's config, commits.
func TestACommitWithoutAnIdentityIsRefused(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := t.TempDir()
		d.must(root, "init", "-q", "-b", "main")
		write(t, root, "a.txt", "a\n")
		d.must(root, "add", "-A")
		_, err := d.run(root, nil, "commit", "-q", "-m", "first")
		var refused *git.Error
		if !errors.As(err, &refused) || refused.Code == 0 || !strings.Contains(strings.ToLower(refused.Stderr), "identity") {
			t.Fatalf("a commit without an identity answers %v", err)
		}
		d.must(root, append(identity, "commit", "-q", "-m", "first")...)
		d.must(root, "config", "user.name", "bob")
		d.must(root, "config", "user.email", "bob@example.com")
		write(t, root, "b.txt", "b\n")
		d.must(root, "add", "-A")
		d.must(root, "commit", "-q", "-m", "second")
		if got := strings.TrimSpace(d.must(root, "config", "--get", "user.name")); got != "bob" {
			t.Fatalf("config --get user.name answers %q", got)
		}
	})
}

// remote get-url answers the URL a remote's config sets, and fails with exit
// code 2 for a remote that is not set.
func TestRemoteGetURLAnswersTheConfiguredURL(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := t.TempDir()
		d.must(root, "init", "-q", "-b", "main")
		_, err := d.run(root, nil, "remote", "get-url", "origin")
		var refused *git.Error
		if !errors.As(err, &refused) || refused.Code != 2 {
			t.Fatalf("remote get-url without an origin answers %v", err)
		}
		d.must(root, "config", "remote.origin.url", "https://example.com/alice/project.git")
		if got := strings.TrimSpace(d.must(root, "remote", "get-url", "origin")); got != "https://example.com/alice/project.git" {
			t.Fatalf("remote get-url origin answers %q", got)
		}
	})
}

// Outside a repository a command fails with git's exit code 128.
func TestACommandOutsideARepositoryFails(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		_, err := d.run(t.TempDir(), nil, "ls-files", "--others", "--exclude-standard")
		var refused *git.Error
		if !errors.As(err, &refused) || refused.Code != 128 {
			t.Fatalf("ls-files outside a repository answers %v", err)
		}
	})
}

// rev-parse names the folder's prefix under the root (none at the root) and
// verifies a tag's commit, failing quietly with exit code 1 for a missing one.
func TestRevParseNamesThePrefixAndVerifiesATag(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{"app/lib/a.go": "package lib\n"})
		if got := d.must(root, "rev-parse", "--show-prefix"); strings.TrimSpace(got) != "" {
			t.Fatalf("the root's prefix is %q", got)
		}
		if got := d.must(filepath.Join(root, "app", "lib"), "rev-parse", "--show-prefix"); strings.TrimSpace(got) != "app/lib/" {
			t.Fatalf("app/lib's prefix is %q", got)
		}
		d.must(root, "tag", "app-v0.1.0")
		head := strings.TrimSpace(d.must(root, "rev-parse", "HEAD"))
		if got := strings.TrimSpace(d.must(root, "rev-parse", "-q", "--verify", "refs/tags/app-v0.1.0^{commit}")); got != head || len(got) != 40 {
			t.Fatalf("the tag's commit is %q, HEAD %q", got, head)
		}
		out, err := d.run(root, nil, "rev-parse", "-q", "--verify", "refs/tags/app-v0.2.0^{commit}")
		var refused *git.Error
		if !errors.As(err, &refused) || refused.Code != 1 || strings.TrimSpace(out+refused.Stderr) != "" {
			t.Fatalf("a missing tag answers %q, %v", out, err)
		}
	})
}

// diff --name-only against a tag names, from the root and from any folder,
// the tracked files changed or deleted since and those added to the index,
// sorted; files git does not track are not named.
func TestDiffAgainstATagNamesTheTrackedFilesChangedSince(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{"app/go.mod": "module app\n", "app/lib/a.go": "package lib\n",
			"app/lib/b.go": "package lib\n", "README.md": "# r\n"})
		d.must(root, "tag", "v1")
		write(t, root, "app/lib/a.go", "package lib\n// changed\n")
		if err := os.Remove(filepath.Join(root, "app", "lib", "b.go")); err != nil {
			t.Fatal(err)
		}
		write(t, root, "app/lib/new.go", "package lib\n")
		write(t, root, "app/staged.go", "package app\n")
		d.must(root, "add", "app/staged.go")
		want := []string{"app/lib/a.go", "app/lib/b.go", "app/staged.go"}
		for _, dir := range []string{root, filepath.Join(root, "app")} {
			if got := split(d.must(dir, "diff", "--name-only", "--no-renames", "v1", "--")); !reflect.DeepEqual(got, want) {
				t.Fatalf("diff in %s names %v, want %v", dir, got, want)
			}
		}
	})
}

// ls-files --others --exclude-standard names the files under the folder git
// neither tracks nor the root .gitignore ignores: relative to the folder, or
// from the root with --full-name, narrowed by a path after --; a name beyond
// ASCII quoted.
func TestLsFilesOthersNamesTheUntrackedFilesNotIgnored(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{".gitignore": "build/\n*.log\n", "scripts/tracked.py": "print(1)\n"})
		write(t, root, "scripts/adhoc.py", "print(2)\n")
		write(t, root, "scripts/run.log", "x\n")
		write(t, root, "build/out.py", "x\n")
		write(t, root, "other/x.py", "x\n")
		write(t, root, "other/ü.py", "x\n")
		cases := []struct {
			dir  string
			args []string
			want []string
		}{
			{root, nil, []string{"other/x.py", `"other/\303\274.py"`, "scripts/adhoc.py"}},
			{filepath.Join(root, "scripts"), nil, []string{"adhoc.py"}},
			{filepath.Join(root, "scripts"), []string{"--full-name"}, []string{"scripts/adhoc.py"}},
			{root, []string{"--", "scripts/adhoc.py"}, []string{"scripts/adhoc.py"}},
			{root, []string{"--", "scripts/tracked.py"}, nil},
			{root, []string{"--", "build/out.py"}, nil},
		}
		for _, c := range cases {
			got := split(d.must(c.dir, append([]string{"ls-files", "--others", "--exclude-standard"}, c.args...)...))
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ls-files in %s with %v names %v, want %v", c.dir, c.args, got, c.want)
			}
		}
		// -C names the folder as Dir does.
		got := split(d.must("", "-C", root, "ls-files", "--others", "--exclude-standard", "--", "scripts/adhoc.py"))
		if !reflect.DeepEqual(got, []string{"scripts/adhoc.py"}) {
			t.Fatalf("ls-files with -C names %v", got)
		}
	})
}

// for-each-ref names the refs under a prefix, sorted, with lstrip and the
// committer date the commit was made at; a symbolic ref names its target's.
func TestForEachRefNamesTheRefsWithTheirCommitterDate(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := t.TempDir()
		d.must(root, "init", "-q", "-b", "main")
		dated := func(when string) []string {
			return []string{"GIT_COMMITTER_DATE=" + when, "GIT_AUTHOR_DATE=" + when}
		}
		if _, err := d.run(root, dated("2026-11-13T09:00:00Z"), append(identity, "commit", "-q", "--allow-empty", "-m", "one")...); err != nil {
			t.Fatal(err)
		}
		d.must(root, "update-ref", "refs/remotes/origin/feat/x", "HEAD")
		if _, err := d.run(root, dated("2026-11-13T10:30:00+02:00"), append(identity, "commit", "-q", "--allow-empty", "-m", "two")...); err != nil {
			t.Fatal(err)
		}
		d.must(root, "update-ref", "refs/remotes/origin/main", "HEAD")
		d.must(root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
		d.must(root, "update-ref", "refs/remotes/upstream/main", "HEAD")
		out := d.must(root, "for-each-ref", "--format=%(refname:lstrip=3)%09%(committerdate:iso-strict)", "refs/remotes/origin/")
		got := map[string]time.Time{}
		var order []string
		for _, line := range split(out) {
			name, when, _ := strings.Cut(line, "\t")
			at, err := time.Parse(time.RFC3339, when)
			if err != nil {
				t.Fatalf("for-each-ref line %q: %v", line, err)
			}
			got[name] = at
			order = append(order, name)
		}
		if !reflect.DeepEqual(order, []string{"HEAD", "feat/x", "main"}) {
			t.Fatalf("for-each-ref names %v", order)
		}
		one, two := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 13, 8, 30, 0, 0, time.UTC)
		if !got["feat/x"].Equal(one) || !got["main"].Equal(two) || !got["HEAD"].Equal(two) {
			t.Fatalf("for-each-ref dates %v", got)
		}
	})
}

// archive --format=tar names a tag's tracked files with their content as the
// tag holds them, by their path in the repository, or by their path in a
// folder with <tag>:<folder>; a file changed since or not tracked is not in it.
func TestArchiveHoldsATagsFilesAsItHoldsThem(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{"go.mod": "module app\n", "lib/a.go": "package lib\n"})
		d.must(root, "tag", "v1")
		write(t, root, "lib/a.go", "package lib\n// changed\n")
		write(t, root, "lib/new.go", "package lib\n")
		for rev, want := range map[string]map[string]string{
			"v1":     {"go.mod": "module app\n", "lib/a.go": "package lib\n"},
			"v1:lib": {"a.go": "package lib\n"},
		} {
			got := map[string]string{}
			r := tar.NewReader(strings.NewReader(d.must(root, "archive", "--format=tar", rev)))
			for {
				h, err := r.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if h.Typeflag != tar.TypeReg {
					continue
				}
				data, err := io.ReadAll(r)
				if err != nil {
					t.Fatal(err)
				}
				got[h.Name] = string(data)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("archive %s holds %v, want %v", rev, got, want)
			}
		}
	})
}

// samePath says whether two paths name one folder, however git spells it
// (unclean, slash-separated, behind a link).
func samePath(a, b string) bool {
	clean := func(p string) string {
		p, _ = filepath.Abs(filepath.FromSlash(p))
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	return clean(a) == clean(b)
}

// files answers the files under root as a repository's working tree holds
// them, by their slash-separated path, without .git.
func files(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(root, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && e.Name() == ".git" {
			return filepath.SkipDir
		}
		if e.Type().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			got[filepath.ToSlash(rel)] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// clone --quiet --no-checkout copies a repository: its branches as origin's,
// its tags, its current branch as the clone's, origin's URL the source; the
// working tree and the index stay empty, so diff names every file deleted. checkout --quiet --detach <tag> then
// holds the tag's files, a file it lacks gone, and HEAD names the tag's commit
// alone: a commit there moves HEAD, no branch.
func TestCloneWithoutCheckoutThenCheckoutDetached(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		src := d.project(map[string]string{"go.mod": "module app\n", "lib/a.go": "package lib\n"})
		d.must(src, "tag", "v1")
		v1 := strings.TrimSpace(d.must(src, "rev-parse", "HEAD"))
		write(t, src, "lib/a.go", "package lib\n// two\n")
		write(t, src, "lib/new/b.go", "package new\n")
		d.must(src, "add", "-A")
		d.must(src, append(identity, "commit", "-q", "-m", "two")...)
		d.must(src, "update-ref", "refs/heads/feat", "HEAD")
		two := strings.TrimSpace(d.must(src, "rev-parse", "HEAD"))

		parent := t.TempDir()
		if out := d.must(parent, "clone", "--quiet", "--no-checkout", src, "k"); out != "" {
			t.Fatalf("a quiet clone says %q", out)
		}
		k := filepath.Join(parent, "k")
		refs := map[string]string{}
		for _, line := range split(d.must(k, "for-each-ref", "--format=%(refname) %(objectname)")) {
			name, id, _ := strings.Cut(line, " ")
			refs[name] = id
		}
		want := map[string]string{"refs/heads/main": two, "refs/remotes/origin/HEAD": two,
			"refs/remotes/origin/feat": two, "refs/remotes/origin/main": two, "refs/tags/v1": v1}
		if !reflect.DeepEqual(refs, want) {
			t.Fatalf("the clone's refs are %v, want %v", refs, want)
		}
		if got := strings.TrimSpace(d.must(k, "rev-parse", "HEAD")); got != two {
			t.Fatalf("the clone's HEAD is %q, want %q", got, two)
		}
		if url := strings.TrimSpace(d.must(k, "remote", "get-url", "origin")); !samePath(url, src) {
			t.Fatalf("the clone's origin is %q, not %s", url, src)
		}
		if got := files(t, k); len(got) != 0 {
			t.Fatalf("a clone without checkout holds %v", got)
		}
		if got, want := split(d.must(k, "diff", "--name-only", "HEAD", "--")), []string{"go.mod", "lib/a.go", "lib/new/b.go"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("a clone without checkout differs from HEAD in %v, want %v: every file deleted", got, want)
		}

		d.must(k, "-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", two)
		if got, want := files(t, k), map[string]string{"go.mod": "module app\n",
			"lib/a.go": "package lib\n// two\n", "lib/new/b.go": "package new\n"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("checkout of the second commit holds %v, want %v", got, want)
		}
		d.must(k, "-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", "v1")
		if got, want := files(t, k), map[string]string{"go.mod": "module app\n", "lib/a.go": "package lib\n"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("checkout of v1 holds %v, want %v", got, want)
		}
		if _, err := os.Stat(filepath.Join(k, "lib", "new")); !os.IsNotExist(err) {
			t.Fatalf("the folder checkout emptied is still there: %v", err)
		}
		if got := strings.TrimSpace(d.must(k, "rev-parse", "HEAD")); got != v1 {
			t.Fatalf("HEAD after checkout of v1 is %q, want %q", got, v1)
		}
		if got := split(d.must(k, "diff", "--name-only", "HEAD", "--")); len(got) != 0 {
			t.Fatalf("after checkout the tree differs from HEAD in %v", got)
		}
		d.must(k, append(identity, "commit", "-q", "--allow-empty", "-m", "detached")...)
		if head := strings.TrimSpace(d.must(k, "rev-parse", "HEAD")); head == v1 || head == two {
			t.Fatalf("a commit on a detached HEAD left it at %q", head)
		}
		if got := strings.TrimSpace(d.must(k, "rev-parse", "main")); got != two {
			t.Fatalf("a commit on a detached HEAD moved main to %q", got)
		}
		d.must(k, "checkout", "--quiet", "main")
		d.must(k, append(identity, "commit", "-q", "--allow-empty", "-m", "on main")...)
		if head, main := d.must(k, "rev-parse", "HEAD"), d.must(k, "rev-parse", "main"); head != main || strings.TrimSpace(main) == two {
			t.Fatalf("a commit after checkout of main is at %q, main at %q", head, main)
		}
	})
}

// clone without --no-checkout holds the source's files, tracked as they are;
// it refuses, with exit code 128, a source that is no repository and a folder
// that holds files.
func TestCloneChecksOutAndRefusesWhatGitRefuses(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		src := d.project(map[string]string{"go.mod": "module app\n", "lib/a.go": "package lib\n"})
		parent := t.TempDir()
		d.must(parent, "clone", "-q", src, "k")
		k := filepath.Join(parent, "k")
		if got, want := files(t, k), map[string]string{"go.mod": "module app\n", "lib/a.go": "package lib\n"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("the clone holds %v, want %v", got, want)
		}
		if got := split(d.must(k, "diff", "--name-only", "HEAD", "--")); len(got) != 0 {
			t.Fatalf("the clone's tree differs from HEAD in %v", got)
		}
		if got := split(d.must(k, "ls-files", "--others", "--exclude-standard")); len(got) != 0 {
			t.Fatalf("the clone leaves %v untracked", got)
		}
		for name, args := range map[string][]string{
			"a missing source":        {"clone", "-q", filepath.Join(parent, "nothing"), "z"},
			"a folder holding files":  {"clone", "-q", src, "k"},
			"a revision that is none": {"-C", "k", "checkout", "-q", "--detach", "nothing"},
		} {
			_, err := d.run(parent, nil, args...)
			var refused *git.Error
			if !errors.As(err, &refused) || refused.Code != 128 {
				t.Fatalf("%s answers %v", name, err)
			}
		}
	})
}

// checkout refuses, with exit code 1 and changing nothing, a move that would
// overwrite a tracked file changed on disk or an untracked file; a change the
// move keeps is carried along.
func TestCheckoutRefusesToOverwriteALocalChange(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
		d.must(root, "tag", "v1")
		write(t, root, "a.txt", "a two\n")
		d.must(root, "add", "-A")
		d.must(root, append(identity, "commit", "-q", "-m", "two")...)
		write(t, root, "a.txt", "mine\n")
		_, err := d.run(root, nil, "checkout", "-q", "--detach", "v1")
		var refused *git.Error
		if !errors.As(err, &refused) || refused.Code != 1 || !strings.Contains(refused.Stderr, "a.txt") {
			t.Fatalf("checkout over a changed file answers %v", err)
		}
		if got := files(t, root)["a.txt"]; got != "mine\n" {
			t.Fatalf("the refused checkout left a.txt %q", got)
		}
		write(t, root, "a.txt", "a two\n")
		write(t, root, "b.txt", "b mine\n")
		d.must(root, "checkout", "-q", "--detach", "v1")
		if got, want := files(t, root), map[string]string{"a.txt": "a\n", "b.txt": "b mine\n"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("checkout of v1 holds %v, want %v", got, want)
		}

		other := d.project(map[string]string{"a.txt": "a\n"})
		d.must(other, "tag", "one")
		write(t, other, "c.txt", "c\n")
		d.must(other, "add", "-A")
		d.must(other, append(identity, "commit", "-q", "-m", "two")...)
		d.must(other, "checkout", "-q", "--detach", "one")
		write(t, other, "c.txt", "untracked\n")
		_, err = d.run(other, nil, "checkout", "-q", "main")
		if !errors.As(err, &refused) || refused.Code != 1 || !strings.Contains(refused.Stderr, "c.txt") {
			t.Fatalf("checkout over an untracked file answers %v", err)
		}
	})
}

// delivery answers a repository whose branch feat forked from main at its
// first commit, tagged fork, then changed what a delivery's diff meets: a function's
// lines in two places, a line dropped and one added, a file renamed unchanged,
// one deleted, one without a final newline, an empty and a binary file added,
// a name beyond ASCII; main then added main.txt.
func (d door) delivery() string {
	root := d.project(map[string]string{
		"lib/a.go":      "package lib\n\nfunc One() int {\n\ta := 1\n\tb := 2\n\treturn a + b\n}\n\nfunc Two() int {\n\treturn 2\n}\n",
		"notes.txt":     "one\ntwo\nthree\n",
		"old/moved.txt": "moved unchanged\n",
		"gone.txt":      "gone\n",
		"noeol.txt":     "last",
		"docs/é.md":     "# e\n",
	})
	d.must(root, "tag", "fork")
	d.must(root, "update-ref", "refs/heads/feat", "HEAD")
	d.must(root, "checkout", "-q", "feat")
	write(d.t, root, "lib/a.go", "package lib\n\nfunc One() int {\n\ta := 1\n\tb := 3\n\treturn a + b\n}\n\nfunc Two() int {\n\tc := 20\n\treturn c + 2\n}\n")
	write(d.t, root, "notes.txt", "two\nthree\nfour\n")
	write(d.t, root, "new/moved.txt", "moved unchanged\n")
	write(d.t, root, "noeol.txt", "last\nmore")
	write(d.t, root, "empty.txt", "")
	write(d.t, root, "bin.dat", "a\x00b")
	write(d.t, root, "docs/é.md", "# é\n")
	for _, gone := range []string{"old/moved.txt", "gone.txt"} {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(gone))); err != nil {
			d.t.Fatal(err)
		}
	}
	d.must(root, "add", "-A")
	d.must(root, append(identity, "commit", "-q", "-m", "feat")...)
	d.must(root, "checkout", "-q", "main")
	write(d.t, root, "main.txt", "main\n")
	d.must(root, "add", "-A")
	d.must(root, append(identity, "commit", "-q", "-m", "main")...)
	return root
}

// The patch of main...feat as git writes it, with no lines of context about
// each change.
const deliveryPatch = `diff --git a/bin.dat b/bin.dat
new file mode 100644
index 0000000..20b5be9
Binary files /dev/null and b/bin.dat differ
diff --git "a/docs/\303\251.md" "b/docs/\303\251.md"
index 7873799..c8d159c 100644
--- "a/docs/\303\251.md"
+++ "b/docs/\303\251.md"
@@ -1 +1 @@
-# e
+# é
diff --git a/empty.txt b/empty.txt
new file mode 100644
index 0000000..e69de29
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
index 286c5f5..0000000
--- a/gone.txt
+++ /dev/null
@@ -1 +0,0 @@
-gone
diff --git a/lib/a.go b/lib/a.go
index 698ecf2..d8e7fac 100644
--- a/lib/a.go
+++ b/lib/a.go
@@ -5 +5 @@ func One() int {
-	b := 2
+	b := 3
@@ -10 +10,2 @@ func Two() int {
-	return 2
+	c := 20
+	return c + 2
diff --git a/old/moved.txt b/new/moved.txt
similarity index 100%
rename from old/moved.txt
rename to new/moved.txt
diff --git a/noeol.txt b/noeol.txt
index 1c1206e..a9ebee0 100644
--- a/noeol.txt
+++ b/noeol.txt
@@ -1 +1,2 @@
-last
\ No newline at end of file
+last
+more
\ No newline at end of file
diff --git a/notes.txt b/notes.txt
index 4cb29ea..58ac960 100644
--- a/notes.txt
+++ b/notes.txt
@@ -1 +0,0 @@
-one
@@ -3,0 +3 @@ three
+four
`

// diff of a range answers as git: the patch from the fork (<a>...<b>), with
// no lines of context or three, each hunk naming the function line above it;
// --name-status, -z or not, a rename in its new path's place; --name-only
// --no-renames of <a>..<b>, which main's own commit is in.
func TestDiffOfARangeAnswersAsGitDoes(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.delivery()
		if got := d.must(root, "diff", "--unified=0", "--src-prefix=a/", "--dst-prefix=b/", "main...feat"); got != deliveryPatch {
			t.Errorf("diff --unified=0 main...feat answers\n%s\nwant\n%s", got, deliveryPatch)
		}
		got := d.must(root, "diff", "main...feat")
		for _, hunk := range []string{
			"@@ -2,10 +2,11 @@ package lib\n \n func One() int {\n \ta := 1\n-\tb := 2\n+\tb := 3\n \treturn a + b\n }\n \n func Two() int {\n-\treturn 2\n+\tc := 20\n+\treturn c + 2\n }\n",
			"@@ -1,3 +1,3 @@\n-one\n two\n three\n+four\n",
		} {
			if !strings.Contains(got, hunk) {
				t.Errorf("diff main...feat answers\n%s\nwithout the hunk\n%s", got, hunk)
			}
		}
		status := "A\tbin.dat\nM\t\"docs/\\303\\251.md\"\nA\tempty.txt\nD\tgone.txt\nM\tlib/a.go\nD\tmain.txt\n" +
			"R100\told/moved.txt\tnew/moved.txt\nM\tnoeol.txt\nM\tnotes.txt\n"
		if got := d.must(root, "diff", "--name-status", "main", "feat"); got != status {
			t.Errorf("diff --name-status main feat answers %q, want %q", got, status)
		}
		nul := "A\x00bin.dat\x00M\x00docs/é.md\x00A\x00empty.txt\x00D\x00gone.txt\x00M\x00lib/a.go\x00" +
			"R100\x00old/moved.txt\x00new/moved.txt\x00M\x00noeol.txt\x00M\x00notes.txt\x00"
		if got := d.must(root, "diff", "--name-status", "-z", "main...feat"); got != nul {
			t.Errorf("diff --name-status -z main...feat answers %q, want %q", got, nul)
		}
		names := []string{"bin.dat", `"docs/\303\251.md"`, "empty.txt", "gone.txt", "lib/a.go", "main.txt",
			"new/moved.txt", "noeol.txt", "notes.txt", "old/moved.txt"}
		if got := split(d.must(root, "diff", "--name-only", "--no-renames", "main..feat")); !reflect.DeepEqual(got, names) {
			t.Errorf("diff --name-only --no-renames main..feat names %v, want %v", got, names)
		}
		if got := d.must(root, "diff", "--name-status", "feat..feat"); got != "" {
			t.Errorf("a range with no change answers %q", got)
		}
	})
}

// merge-base answers the commit two branches forked at; --is-ancestor exits 0
// for an ancestor and for the commit itself, 1 for one that is not; a
// revision that is none fails with exit code 128.
func TestMergeBaseAnswersTheFork(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.delivery()
		fork := strings.TrimSpace(d.must(root, "rev-parse", "fork"))
		if got := strings.TrimSpace(d.must(root, "merge-base", "main", "feat")); got != fork {
			t.Fatalf("merge-base main feat answers %q, want the fork %q", got, fork)
		}
		for args, code := range map[[2]string]int{{fork, "feat"}: 0, {"feat", "feat"}: 0, {"main", "feat"}: 1, {"feat", fork}: 1} {
			_, err := d.run(root, nil, "merge-base", "--is-ancestor", args[0], args[1])
			var refused *git.Error
			if code == 0 && err != nil || code != 0 && (!errors.As(err, &refused) || refused.Code != code) {
				t.Errorf("merge-base --is-ancestor %v answers %v, want exit code %d", args, err, code)
			}
		}
		for _, args := range [][]string{{"merge-base", "main", "nothing"}, {"merge-base", "--is-ancestor", "nothing", "main"}} {
			_, err := d.run(root, nil, args...)
			var refused *git.Error
			if !errors.As(err, &refused) || refused.Code != 128 {
				t.Errorf("%v answers %v", args, err)
			}
		}
	})
}

// ls-tree names a commit's files with git's ids: -r every file, -z ended by
// NUL, a folder's entries without -r, from the folder git runs in unless
// --full-tree, narrowed by paths; --name-only their paths alone.
func TestLsTreeNamesTheFilesWithGitsIDs(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.delivery()
		lib := filepath.Join(root, "lib")
		cases := []struct {
			dir  string
			args []string
			want string
		}{
			{root, []string{"-r", "-z", "feat"}, "100644 blob 20b5be91886d0b6f26dc98a225c0dac05fe2c86e\tbin.dat\x00" +
				"100644 blob c8d159ca9b44a604b9106452865b4ea8316fa5bd\tdocs/é.md\x00" +
				"100644 blob e69de29bb2d1d6434b8b29ae775ad8c2e48c5391\tempty.txt\x00" +
				"100644 blob d8e7fac96fd970cf3be78b60d4d1f068d61d610e\tlib/a.go\x00" +
				"100644 blob 0c6b63c5b9ad673f36b0d498881801350dc1ff50\tnew/moved.txt\x00" +
				"100644 blob a9ebee0056dd1bf3b3cb89ff905c573d58a86566\tnoeol.txt\x00" +
				"100644 blob 58ac960cb376df04631700cf574a4f65b3959d52\tnotes.txt\x00"},
			{root, []string{"feat"}, "100644 blob 20b5be91886d0b6f26dc98a225c0dac05fe2c86e\tbin.dat\n" +
				"040000 tree 835c377b964a44c35d68ff48e00ce966bb9b4002\tdocs\n" +
				"100644 blob e69de29bb2d1d6434b8b29ae775ad8c2e48c5391\tempty.txt\n" +
				"040000 tree fe0471ade899fefcc99cafadde117e0500392abc\tlib\n" +
				"040000 tree a22592af1be6d621c8badc43f9cc7652d48cb65b\tnew\n" +
				"100644 blob a9ebee0056dd1bf3b3cb89ff905c573d58a86566\tnoeol.txt\n" +
				"100644 blob 58ac960cb376df04631700cf574a4f65b3959d52\tnotes.txt\n"},
			{lib, []string{"feat"}, "100644 blob d8e7fac96fd970cf3be78b60d4d1f068d61d610e\ta.go\n"},
			{lib, []string{"--full-tree", "--name-only", "feat"}, "bin.dat\ndocs\nempty.txt\nlib\nnew\nnoeol.txt\nnotes.txt\n"},
			{root, []string{"--name-only", "feat", "--", "lib", "new/", "notes.txt", "nothing"}, "lib\nnew/moved.txt\nnotes.txt\n"},
			{root, []string{"-r", "--name-only", "feat", "lib", "docs"}, "\"docs/\\303\\251.md\"\nlib/a.go\n"},
			{lib, []string{"--name-only", "feat", "../notes.txt", "a.go"}, "a.go\n../notes.txt\n"},
		}
		for _, c := range cases {
			if got := d.must(c.dir, append([]string{"ls-tree"}, c.args...)...); got != c.want {
				t.Errorf("ls-tree %v in %s answers %q, want %q", c.args, c.dir, got, c.want)
			}
		}
	})
}

// show <revision>:<path> answers a file as the revision holds it, from the
// root or, after ./ or ../, from the folder git runs in, and a folder's
// entries; a path or revision that is none fails with exit code 128.
func TestShowAnswersAFileAsTheRevisionHoldsIt(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.delivery()
		lib := filepath.Join(root, "lib")
		cases := []struct {
			dir, spec, want string
		}{
			{root, "main:notes.txt", "one\ntwo\nthree\n"},
			{root, "feat:noeol.txt", "last\nmore"},
			{lib, "main:./a.go", "package lib\n\nfunc One() int {\n\ta := 1\n\tb := 2\n\treturn a + b\n}\n\nfunc Two() int {\n\treturn 2\n}\n"},
			{lib, "feat:../new/moved.txt", "moved unchanged\n"},
			{lib, "feat:lib/a.go", "package lib\n\nfunc One() int {\n\ta := 1\n\tb := 3\n\treturn a + b\n}\n\nfunc Two() int {\n\tc := 20\n\treturn c + 2\n}\n"},
			{root, "feat:docs", "tree feat:docs\n\né.md\n"},
			{root, "feat:", "tree feat:\n\nbin.dat\ndocs/\nempty.txt\nlib/\nnew/\nnoeol.txt\nnotes.txt\n"},
		}
		for _, c := range cases {
			if got := d.must(c.dir, "show", c.spec); got != c.want {
				t.Errorf("show %s in %s answers %q, want %q", c.spec, c.dir, got, c.want)
			}
		}
		for _, spec := range []string{"feat:gone.txt", "nothing:notes.txt"} {
			_, err := d.run(root, nil, "show", spec)
			var refused *git.Error
			if !errors.As(err, &refused) || refused.Code != 128 {
				t.Errorf("show %s answers %v", spec, err)
			}
		}
	})
}

// rev-parse answers a commit's tree by git's id and, from the root or a
// folder, the repository's .git as --git-common-dir names it.
func TestRevParseAnswersTheTreeAndTheCommonDir(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.delivery()
		if got := strings.TrimSpace(d.must(root, "rev-parse", "feat^{tree}")); got != "1752cb829547a307f0758154920d591244686d07" {
			t.Errorf("rev-parse feat^{tree} answers %q", got)
		}
		for _, dir := range []string{root, filepath.Join(root, "lib")} {
			out := strings.TrimSpace(d.must(dir, "rev-parse", "--git-common-dir"))
			if !filepath.IsAbs(filepath.FromSlash(out)) {
				out = filepath.Join(dir, out)
			}
			// the fake holds no .git on disk, so the folder it lies in is compared, links resolved
			if filepath.Base(filepath.FromSlash(out)) != ".git" || !samePath(filepath.Dir(filepath.FromSlash(out)), root) {
				t.Errorf("rev-parse --git-common-dir in %s answers %q", dir, out)
			}
		}
	})
}

// diff of a range finds renames as git does: a file renamed with an edit is
// a rename where enough of it stays (its similarity in percent, lines ending
// CR LF counted without the CR), one rewritten is a deletion and an
// addition, an empty file and a copy of a file that stays are renamed whole.
func TestDiffOfARangeFindsRenamesAsGitDoes(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		var ten strings.Builder
		for i := 1; i <= 10; i++ {
			ten.WriteString("line number " + string(rune('0'+i%10)) + " of the test file\n")
		}
		root := d.project(map[string]string{
			"t1.txt":   ten.String(),
			"t2.txt":   "short 1\nshort 2\nshort 3\nshort 4\n",
			"e1.txt":   "",
			"dupA.txt": "same\n",
			"dupB.txt": "same\n",
			"crlf.txt": "alpha one\r\nalpha two\r\nalpha three\r\nalpha four\r\nalpha five\r\n",
			"src/x.go": "moved line 1\nmoved line 2\nmoved line 3\nmoved line 4\nmoved line 5\nmoved line 6\n",
		})
		d.must(root, "tag", "before")
		for _, gone := range []string{"t1.txt", "t2.txt", "e1.txt", "dupA.txt", "crlf.txt", "src/x.go"} {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(gone))); err != nil {
				t.Fatal(err)
			}
		}
		write(t, root, "r1.txt", strings.Replace(ten.String(), "number 3", "NUMBER 3", 1))
		write(t, root, "r2.txt", "other 1\nother 2\nother 3\nshort 4\n")
		write(t, root, "e2.txt", "")
		write(t, root, "dupC.txt", "same\n")
		write(t, root, "crlf2.txt", "alpha one\r\nalpha TWO\r\nalpha three\r\nalpha four\r\nalpha five\r\n")
		write(t, root, "dst/x.go", "moved line 1\nmoved line 2\nmoved line 3\nmoved line 4\nmoved line 5\nmoved LINE 6\n")
		d.must(root, "add", "-A")
		d.must(root, append(identity, "commit", "-q", "-m", "renames")...)
		status := "R074\tcrlf.txt\tcrlf2.txt\nR083\tsrc/x.go\tdst/x.go\nR100\tdupA.txt\tdupC.txt\nR100\te1.txt\te2.txt\n" +
			"R090\tt1.txt\tr1.txt\nA\tr2.txt\nD\tt2.txt\n"
		if got := d.must(root, "diff", "--name-status", "before..HEAD"); got != status {
			t.Errorf("diff --name-status answers %q, want %q", got, status)
		}
		for _, part := range []string{
			"diff --git a/t1.txt b/r1.txt\nsimilarity index 90%\nrename from t1.txt\nrename to r1.txt\nindex f2d2336..2e8bfe0 100644\n" +
				"--- a/t1.txt\n+++ b/r1.txt\n@@ -3 +3 @@ line number 2 of the test file\n" +
				"-line number 3 of the test file\n+line NUMBER 3 of the test file\n",
			"diff --git a/crlf.txt b/crlf2.txt\nsimilarity index 74%\nrename from crlf.txt\nrename to crlf2.txt\nindex 00bd9d9..2a20b74 100644\n" +
				"--- a/crlf.txt\n+++ b/crlf2.txt\n@@ -2 +2 @@ alpha one\n-alpha two\r\n+alpha TWO\r\n",
			"diff --git a/e1.txt b/e2.txt\nsimilarity index 100%\nrename from e1.txt\nrename to e2.txt\ndiff --git",
		} {
			if got := d.must(root, "diff", "-U0", "before", "HEAD"); !strings.Contains(got, part) {
				t.Errorf("diff -U0 answers\n%s\nwithout\n%s", got, part)
			}
		}
		names := []string{"crlf.txt", "crlf2.txt", "dst/x.go", "dupA.txt", "dupC.txt", "e1.txt", "e2.txt", "r1.txt", "r2.txt",
			"src/x.go", "t1.txt", "t2.txt"}
		if got := split(d.must(root, "diff", "--name-only", "--no-renames", "before..HEAD")); !reflect.DeepEqual(got, names) {
			t.Errorf("diff --name-only --no-renames names %v, want %v", got, names)
		}
	})
}

// HEAD's branch and the checkout's top are named as git names them, from the
// root and from a folder: branch --show-current (nothing where HEAD is
// detached), rev-parse --abbrev-ref HEAD (HEAD where detached), symbolic-ref
// HEAD read (refused where detached, quietly with -q) and written, and
// rev-parse --show-toplevel (the root, absolute, slash-separated; refused in
// a bare repository).
func TestHeadsBranchAndTheTopAreNamedAsGitNamesThem(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{"app/lib/a.go": "package lib\n"})
		refused := func(dir string, code int, args ...string) {
			t.Helper()
			out, err := d.run(dir, nil, args...)
			var r *git.Error
			if !errors.As(err, &r) || r.Code != code {
				t.Errorf("%v in %s answers %q, %v; want exit code %d", args, dir, out, err, code)
			}
			if code == 1 && strings.TrimSpace(out+r.Stderr) != "" {
				t.Errorf("%v in %s says %q, want nothing", args, dir, out+r.Stderr)
			}
		}
		answers := func(dir, want string, args ...string) {
			t.Helper()
			if got := d.must(dir, args...); got != want {
				t.Errorf("%v in %s answers %q, want %q", args, dir, got, want)
			}
		}
		nested := filepath.Join(root, "app", "lib")
		for _, dir := range []string{root, nested} {
			answers(dir, "main\n", "branch", "--show-current")
			answers(dir, "main\n", "rev-parse", "--abbrev-ref", "HEAD")
			answers(dir, "refs/heads/main\n", "symbolic-ref", "HEAD")
			answers(dir, "main\n", "symbolic-ref", "--short", "HEAD")
			top := d.must(dir, "rev-parse", "--show-toplevel")
			if !strings.HasSuffix(top, "\n") || strings.Contains(top, `\`) || !filepath.IsAbs(filepath.FromSlash(strings.TrimSpace(top))) ||
				!samePath(strings.TrimSpace(top), root) {
				t.Errorf("rev-parse --show-toplevel in %s answers %q, want %s", dir, top, root)
			}
		}
		d.must(root, "update-ref", "refs/heads/feat", "HEAD")
		d.must(root, "symbolic-ref", "HEAD", "refs/heads/feat")
		answers(nested, "feat\n", "branch", "--show-current")
		answers(nested, "feat\n", "rev-parse", "--abbrev-ref", "HEAD")
		answers(root, "refs/heads/feat\n", "symbolic-ref", "HEAD")
		refused(root, 128, "symbolic-ref", "HEAD", "feat")

		d.must(root, "checkout", "-q", "--detach", "main")
		for _, dir := range []string{root, nested} {
			answers(dir, "", "branch", "--show-current")
			answers(dir, "HEAD\n", "rev-parse", "--abbrev-ref", "HEAD")
			refused(dir, 128, "symbolic-ref", "HEAD")
			refused(dir, 1, "symbolic-ref", "-q", "HEAD")
		}

		fresh := t.TempDir()
		d.must(fresh, "init", "-q", "-b", "fresh")
		answers(fresh, "fresh\n", "branch", "--show-current")
		answers(fresh, "refs/heads/fresh\n", "symbolic-ref", "HEAD")
		refused(fresh, 128, "rev-parse", "--abbrev-ref", "HEAD") // a branch with no commit yet names no revision

		bare := t.TempDir()
		d.must(bare, "init", "-q", "--bare", "-b", "main")
		refused(bare, 128, "rev-parse", "--show-toplevel")
		refused(t.TempDir(), 128, "rev-parse", "--show-toplevel")
	})
}
