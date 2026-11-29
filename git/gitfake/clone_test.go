package gitfake_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kern/v4/git"
	"kern/v4/git/gitfake"
)

type fake struct {
	t *testing.T
	f *gitfake.Fake
}

func (f fake) run(dir string, args ...string) (string, error) {
	return f.f.Run(context.Background(), git.Command{Dir: dir, Args: args})
}

func (f fake) must(dir string, args ...string) string {
	f.t.Helper()
	out, err := f.run(dir, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// refused fails the test unless err is git's refusal with code, naming said.
func refused(t *testing.T, what string, err error, code int, said string) {
	t.Helper()
	var r *git.Error
	if !errors.As(err, &r) || r.Code != code || !strings.Contains(r.Stderr, said) {
		t.Fatalf("%s answers %v, want exit code %d naming %q", what, err, code, said)
	}
}

// source answers a repository on main with a.txt committed and tagged v1.
func (f fake) source() string {
	root := f.t.TempDir()
	f.must(root, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.must(root, "add", "-A")
	f.must(root, "-c", "user.name=alice", "-c", "user.email=alice@example.com", "commit", "-q", "-m", "one")
	f.must(root, "tag", "v1")
	return root
}

// The fake clones only a repository it holds, refusing any other source with
// exit code 128, and refuses a flag it does not answer with 129.
func TestTheFakeClonesOnlyARepositoryItHolds(t *testing.T) {
	f := fake{t, gitfake.New()}
	src, parent := f.source(), t.TempDir()
	_, err := f.run(parent, "clone", "-q", "https://example.com/alice/app.git", "k")
	refused(t, "a clone of a URL", err, 128, "'https://example.com/alice/app.git' does not exist")
	_, err = f.run(parent, "clone", "--depth=1", src, "k")
	refused(t, "clone --depth=1", err, 129, "clone has no --depth=1")
	_, err = f.run(parent, "clone", "-q", src)
	refused(t, "a clone without a folder", err, 129, "a source and a folder")
	f.must(parent, "clone", "-q", "-n", src, "k")
	k := filepath.Join(parent, "k")
	if got := f.must(k, "config", "branch.main.merge"); got != "refs/heads/main" {
		t.Fatalf("the clone's main merges %q", got)
	}
	if _, err := os.Stat(filepath.Join(k, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("clone -n checked out a.txt: %v", err)
	}
}

// A clone of a repository with no commit holds no ref and is on the
// source's branch; one of a detached HEAD is detached at its commit.
func TestTheFakeClonesAnEmptyAndADetachedRepository(t *testing.T) {
	f := fake{t, gitfake.New()}
	empty, parent := t.TempDir(), t.TempDir()
	f.must(empty, "init", "-q", "-b", "trunk")
	f.must(parent, "clone", "-q", empty, "e")
	if refs := f.must(filepath.Join(parent, "e"), "for-each-ref"); refs != "" {
		t.Fatalf("a clone of an empty repository holds %q", refs)
	}
	_, err := f.run(filepath.Join(parent, "e"), "rev-parse", "-q", "--verify", "HEAD")
	refused(t, "HEAD of an empty clone", err, 1, "")

	src := f.source()
	head := f.must(src, "rev-parse", "HEAD")
	f.must(src, "checkout", "-q", "--detach", "v1")
	f.must(parent, "clone", "-q", src, "d")
	d := filepath.Join(parent, "d")
	if got := f.must(d, "rev-parse", "HEAD"); got != head {
		t.Fatalf("the detached clone's HEAD is %q, want %q", got, head)
	}
	if _, err := f.run(d, "rev-parse", "-q", "--verify", "refs/heads/main"); err == nil {
		t.Fatal("the clone of a detached HEAD holds a local main")
	}
	if data, err := os.ReadFile(filepath.Join(d, "a.txt")); err != nil || string(data) != "a\n" {
		t.Fatalf("the detached clone's a.txt is %q, %v", data, err)
	}
}

// checkout refuses a flag it does not answer with 129, more than one
// revision with 129, and a revision that is none without --detach with 1;
// -c before it is read as git reads it.
func TestTheFakeChecksOutOnlyWhatItAnswers(t *testing.T) {
	f := fake{t, gitfake.New()}
	src := f.source()
	_, err := f.run(src, "checkout", "-b", "feat")
	refused(t, "checkout -b", err, 129, "checkout has no -b")
	_, err = f.run(src, "checkout", "v1", "a.txt")
	refused(t, "checkout of a path", err, 129, "one commit")
	_, err = f.run(src, "checkout", "-q", "nothing")
	refused(t, "checkout of no revision", err, 1, "pathspec 'nothing'")
	f.must(src, "-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", "v1")
	calls := f.f.Calls()
	if last := calls[len(calls)-1]; strings.Join(last, " ") != "-c advice.detachedHead=false checkout --quiet --detach v1" {
		t.Fatalf("the fake recorded %v", last)
	}
}
