package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The surface of a small module: every exported name of each importable
// package with its signature; nothing of package main, internal/, testdata/,
// a nested module or the tests.
func TestTheSurfaceIsEveryExportedNameAConsumerCanImport(t *testing.T) {
	got, err := Surface(map[string][]byte{
		"go.mod": []byte("module example.com/m\n"),
		"lib/lib.go": []byte(`// Package lib.
package lib

// Name names.
func Name(first, last string) (string, error) { return "", nil }

func hidden() {}

// Old is old.
//
// Deprecated: use Name.
func Old() {}

type Box[T any] struct {
	Item T
	// Size is its size.
	Size int // comment
	inner int
	Embedded
}

type Embedded struct{}

func (b *Box[T]) Put(item T) {}
func (b Box[T]) unexported() {}

type Doer interface {
	Do(n int) error
	io.Closer
}

type Kind int

const (
	One Kind = iota
	two
)

var Default, other = "a", "b"
`),
		"lib/lib_test.go":         []byte("package lib\n\nfunc Exported() {}\n"),
		"lib/internal/x/x.go":     []byte("package x\n\nfunc Inner() {}\n"),
		"lib/testdata/t.go":       []byte("package t\n\nfunc Data() {}\n"),
		"cmd/app/main.go":         []byte("package main\n\nfunc Main() {}\n"),
		"tool/gen.go":             []byte("//go:build ignore\n\npackage tool\n\nfunc Gen() {}\n"),
		"template/go.mod":         []byte("module template\n"),
		"template/app/app.go":     []byte("package app\n\nfunc App() {}\n"),
		"gone/doc.go":             []byte("// Package gone.\n//\n// Deprecated: use lib.\npackage gone\n"),
		"gone/gone.go":            []byte("package gone\n\nfunc Away() {}\n"),
		"plat/plat_linux.go":      []byte("package plat\n\nfunc Path() string { return \"\" }\n"),
		"plat/plat_windows.go":    []byte("package plat\n\nfunc Path() []string { return nil }\n"),
		"plat/plat_same_linux.go": []byte("package plat\n\nfunc Same() {}\n"),
		"plat/plat_same_other.go": []byte("package plat\n\nfunc Same() {}\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Decl{
		"lib.Name":         {Signature: "func(string, string) (string, error)"},
		"lib.Old":          {Signature: "func()", Deprecated: true},
		"lib.Box":          {Signature: "type[any] struct"},
		"lib.Box.Item":     {Signature: "T"},
		"lib.Box.Size":     {Signature: "int"},
		"lib.Box.Embedded": {Signature: "Embedded"},
		"lib.Box.Put":      {Signature: "func (*Box)(T)"},
		"lib.Embedded":     {Signature: "type struct"},
		"lib.Doer":         {Signature: "type interface{Do(int) (error); io.Closer}"},
		"lib.Kind":         {Signature: "type int"},
		"lib.One":          {Signature: "const Kind"},
		"lib.Default":      {Signature: "var"},
		"gone.Away":        {Signature: "func()", Deprecated: true},
		"plat.Path":        {Signature: "func() ([]string) | func() (string)"},
		"plat.Same":        {Signature: "func()"},
	}
	if !reflect.DeepEqual(got, want) {
		for k, v := range got {
			if want[k] != v {
				t.Errorf("%s: got %+v, want %+v", k, v, want[k])
			}
		}
		for k := range want {
			if _, ok := got[k]; !ok {
				t.Errorf("%s: missing", k)
			}
		}
	}
}

// Requirements 1 and 2 on the comparison: a removal or a changed signature
// needs a major kind, a removal a name the last release marked deprecated;
// an addition, a renamed parameter or a changed comment refuses nothing.
func TestCompareRefusesWhatTheKindDoesNotAllow(t *testing.T) {
	was := map[string]Decl{
		"lib.Keep":    {Signature: "func(string)"},
		"lib.Changed": {Signature: "func(string)"},
		"lib.Old":     {Signature: "func()", Deprecated: true},
		"lib.Plain":   {Signature: "func()"},
	}
	now := map[string]Decl{
		"lib.Keep":    {Signature: "func(string)"},
		"lib.Changed": {Signature: "func(int)"},
		"lib.New":     {Signature: "func()"},
	}
	names := func(breaks []Break) []string {
		var n []string
		for _, b := range breaks {
			n = append(n, b.Name)
		}
		return n
	}
	for kind, want := range map[string][]string{
		"":      {"lib.Changed", "lib.Old", "lib.Plain"},
		"patch": {"lib.Changed", "lib.Old", "lib.Plain"},
		"minor": {"lib.Changed", "lib.Old", "lib.Plain"},
		"major": {"lib.Plain"},
	} {
		if got := names(Compare(was, now, kind)); !reflect.DeepEqual(got, want) {
			t.Errorf("kind %q refuses %v, want %v", kind, got, want)
		}
	}
	major := Compare(was, now, "major")
	if len(major) != 1 || !strings.Contains(major[0].Reason, "the last release did not mark it deprecated") ||
		strings.Contains(major[0].Reason, "not major") {
		t.Fatalf("a major release removing an unmarked name: %+v", major)
	}
	minor := Compare(was, now, "minor")
	if !strings.Contains(minor[0].Reason, `from "func(string)" to "func(int)", and the release kind is minor, not major`) {
		t.Fatalf("a changed signature: %+v", minor[0])
	}
	if Compare(was, was, "") != nil {
		t.Fatal("the same surface refuses something")
	}
}

func TestBumpIsTheKindFromTheLastVersionToTheNext(t *testing.T) {
	for _, c := range [][3]string{
		{"3.0.0", "3.0.0", ""}, {"3.0.0", "3.0.1", "patch"}, {"3.0.0", "3.1.0", "minor"},
		{"3.0.0", "4.0.0", "major"}, {"0.5.2", "0.6.0", "major"}, {"0.5.2", "0.5.3", "patch"},
	} {
		if got := Bump(c[0], c[1]); got != c[2] {
			t.Errorf("Bump(%s, %s) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	if Stated("minor", "0.5.2") != "major" || Stated("minor", "3.0.0") != "minor" || Stated("", "0.5.2") != "" {
		t.Fatal("a stated minor below 1.0.0 is a major, above it a minor")
	}
}

// commit commits every change in repo.
func commit(t *testing.T, repo, message string) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", message}} {
		if _, err := git(repo, append([]string{"-c", "user.name=alice", "-c", "user.email=alice@example.com"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
}

func apiRun(t *testing.T, app string) (int, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := run([]string{"api", "--dir", app}, &out, &errs)
	return code, out.String() + errs.String()
}

// The release's surface against the last tag, end to end through git: the
// acceptance's fixtures. Removing a public name without a major kind is
// refused; removing a deprecated name with a major kind passes; removing an
// unmarked name is refused even then.
func TestTheReleaseRefusesABreakItsKindDoesNotAllow(t *testing.T) {
	app := releasedRepository(t)
	write(t, filepath.Join(app, "lib", "api.go"), "package lib\n\n// Old is old.\n//\n// Deprecated: use Name.\nfunc Old() {}\n\n// Plain is plain.\nfunc Plain(n int) {}\n")
	commit(t, filepath.Dir(app), "api")
	settings, err := os.ReadFile(filepath.Join(app, Settings))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(app, Settings), strings.Replace(string(settings), "0.1.0", "0.1.1", 1))
	commit(t, filepath.Dir(app), "0.1.1")
	if _, err := git(app, "tag", "app-v0.1.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(app, "tag", "other-v9.0.0"); err != nil {
		t.Fatal(err)
	}
	if code, said := apiRun(t, app); code != 0 || !strings.Contains(said, "app 0.1.1 keeps every name of app-v0.1.1 its kind none") {
		t.Fatalf("at the tag: code %d, %s", code, said)
	}

	// Removing a public name without a major kind is refused.
	write(t, filepath.Join(app, "lib", "api.go"), "package lib\n\n// Plain is plain.\nfunc Plain(n int) {}\n")
	write(t, filepath.Join(app, Settings), strings.Replace(string(settings), "0.1.0", "0.1.2", 1))
	code, said := apiRun(t, app)
	if code != 1 || !strings.Contains(said, "app 0.1.2 breaks 1 name(s) of app-v0.1.1, kind patch") ||
		!strings.Contains(said, "lib.Old: removed, and the release kind is patch, not major") {
		t.Fatalf("a removal in a patch: code %d, %s", code, said)
	}
	t.Setenv(KindsVariable, "app=patch")
	if code, said := apiRun(t, app); code != 1 || !strings.Contains(said, "the release kind is patch, not major") {
		t.Fatalf("a removal the work branch states patch: code %d, %s", code, said)
	}

	// Removing a deprecated name with a major kind passes, stated on the
	// work branch (below 1.0.0 a minor is one) or as release.toml's version.
	t.Setenv(KindsVariable, "app=minor")
	if code, said := apiRun(t, app); code != 0 || !strings.Contains(said, "its kind major does not let it break") {
		t.Fatalf("a deprecated name removed in a breaking minor below 1.0.0: code %d, %s", code, said)
	}
	t.Setenv(KindsVariable, "app=major")
	if code, said := apiRun(t, app); code != 0 || !strings.Contains(said, "its kind major does not let it break") {
		t.Fatalf("a deprecated name removed in a major: code %d, %s", code, said)
	}
	os.Unsetenv(KindsVariable)
	write(t, filepath.Join(app, Settings), strings.Replace(string(settings), "0.1.0", "0.2.0", 1))
	if code, said := apiRun(t, app); code != 0 {
		t.Fatalf("a deprecated name removed in 0.2.0: code %d, %s", code, said)
	}

	// Removing a name the last release did not mark is refused, also in a major.
	write(t, filepath.Join(app, "lib", "api.go"), "package lib\n")
	if code, said := apiRun(t, app); code != 1 || !strings.Contains(said, "lib.Plain: removed, and the last release did not mark it deprecated") {
		t.Fatalf("an unmarked name removed in a major: code %d, %s", code, said)
	}

	// A changed signature needs a major kind.
	write(t, filepath.Join(app, "lib", "api.go"), "package lib\n\n// Plain is plain.\nfunc Plain(name string) {}\n")
	write(t, filepath.Join(app, Settings), strings.Replace(string(settings), "0.1.0", "0.1.2", 1))
	if code, said := apiRun(t, app); code != 1 || !strings.Contains(said, `lib.Plain: its signature changed from "func(int)" to "func(string)"`) {
		t.Fatalf("a changed signature in a patch: code %d, %s", code, said)
	}
}

// Requirement 3: SE's suite runs against the candidate before the tag; a
// failure refuses a release that is not major and is told to a major one; a
// version released already runs nothing.
func TestTheReleaseRunsSEsSuiteAgainstTheCandidateBeforeItsTag(t *testing.T) {
	app := releasedRepository(t)
	settings, err := os.ReadFile(filepath.Join(app, Settings))
	if err != nil {
		t.Fatal(err)
	}
	var ran [][3]string
	fail := error(nil)
	defer func(was func(string, string, string, io.Writer) error) { Consumer = was }(Consumer)
	Consumer = func(se, name, candidate string, out io.Writer) error {
		ran = append(ran, [3]string{se, name, candidate})
		return fail
	}
	consumers := func() (int, string) {
		var out, errs bytes.Buffer
		code := run([]string{"consumers", "--dir", app, "--se", "/se", "--candidate", "abc123"}, &out, &errs)
		return code, out.String() + errs.String()
	}
	if code, said := consumers(); code != 0 || len(ran) != 0 || !strings.Contains(said, "app-v0.1.0 is released already") {
		t.Fatalf("a released version: code %d, ran %v, %s", code, ran, said)
	}
	write(t, filepath.Join(app, Settings), strings.Replace(string(settings), "0.1.0", "0.1.1", 1))
	if code, said := consumers(); code != 0 || !reflect.DeepEqual(ran, [][3]string{{"/se", "app", "abc123"}}) ||
		!strings.Contains(said, "SE's suite passes with app at abc123; app-v0.1.1 may be tagged") {
		t.Fatalf("a passing suite: code %d, ran %v, %s", code, ran, said)
	}
	fail = errors.New("exit status 1")
	if code, said := consumers(); code != 1 || !strings.Contains(said, "app-v0.1.1 is patch, not major, so it is not tagged") {
		t.Fatalf("a failing suite in a patch: code %d, %s", code, said)
	}
	write(t, filepath.Join(app, Settings), strings.Replace(string(settings), "0.1.0", "0.2.0", 1))
	if code, said := consumers(); code != 0 || !strings.Contains(said, "app-v0.2.0 is major, so it is tagged") {
		t.Fatalf("a failing suite in a major: code %d, %s", code, said)
	}
}

// The release workflow proves the surface and the consumers before the tag:
// its publish job needs the job that runs both, and its notes name the landing.
func TestTheReleaseWorkflowRunsTheConsumerStepBeforeTheTag(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"needs: [build, template, proves]",
		"go run ./tools/release api --dir .",
		"go run ./tools/release consumers --dir . --se .se/ci/se --candidate \"$GITHUB_SHA\"",
		"go run ./tools/release notes --dir . --landing \"$(git log -1 --format=%s \"$GITHUB_SHA\")\"",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("release.yml has no %q", want)
		}
	}
	if strings.Index(text, "  proves:") > strings.Index(text, "  publish:") {
		t.Error("release.yml's proves job stands after publish")
	}
}
