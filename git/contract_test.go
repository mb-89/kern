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
// from the root with --full-name, narrowed by a path after --.
func TestLsFilesOthersNamesTheUntrackedFilesNotIgnored(t *testing.T) {
	contract(t, func(t *testing.T, d door) {
		root := d.project(map[string]string{".gitignore": "build/\n*.log\n", "scripts/tracked.py": "print(1)\n"})
		write(t, root, "scripts/adhoc.py", "print(2)\n")
		write(t, root, "scripts/run.log", "x\n")
		write(t, root, "build/out.py", "x\n")
		write(t, root, "other/x.py", "x\n")
		cases := []struct {
			dir  string
			args []string
			want []string
		}{
			{root, nil, []string{"other/x.py", "scripts/adhoc.py"}},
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
