// Command release builds kern's release from release.toml: the bare binary
// for linux, darwin and windows on amd64 and arm64, each archived, and a
// SHA256SUMS file over the archives (kern/docs/release.md "Release").
//
//	go run ./tools/release plan  [--repository OWNER/NAME]   print version=, tag=, repository= and download=
//	go run ./tools/release build --out DIR                   build the six archives and SHA256SUMS into DIR
//	go run ./tools/release notes --landing SUBJECT           print the release's notes: its platforms, then what its landing carries
//	go run ./tools/release guard [--dir DIR]                 refuse a change to the binary's inputs since its released tag
//	go run ./tools/release api [--dir DIR]                   refuse a break of the public surface the release's kind does not allow
//	go run ./tools/release consumers --se DIR --candidate REV  run SE's suite against the candidate; refuse a non-breaking release it fails
//
// On a work branch, $SE_COMPONENT_KINDS (KindsVariable) names the release kind
// its field report states for each binary, as `se=patch,kern=minor`: there a
// changed input passes where its binary's kind is stated, as the landing
// assigns the version (SE's README "Component versions").
//
// release.toml's download is a path, releases/download/<tag with {version}>,
// under the home the checkout's origin names (kern/home), so it names no host,
// owner or repository; plan resolves it there and refuses where origin names
// no home. An absolute https://github.com/<owner>/<name>/releases/download/...
// URL stays as it is. plan refuses when --repository is given and the download
// names another repository, so a moved checkout never publishes into the old one. guard refuses
// where the tag release.toml names is cut already and a file the binary is
// built from changed since it, so a binary input never changes without the
// version (Guard). Run from kern/.
// Exit codes: 0 done, 1 guard refused, 2 a usage, settings or build error.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	gitdoor "kern/v4/git"
	"kern/v4/home"
)

// Settings is the file that owns kern's version and its release URL.
const Settings = "release.toml"

// DefaultBinary and DefaultPackage are the bare core's name and its package;
// an application that builds its own binary (core plus its Go components) names
// its own with `binary` and `package` in its release.toml (kern/docs/release.md
// "Release", SE's docs/go-core.md "How the binary arrives").
const (
	DefaultBinary  = "kern"
	DefaultPackage = "./cmd/kern"
)

// Target is one platform a release carries.
type Target struct{ OS, Arch string }

// Targets are the six platforms, in the order SHA256SUMS lists them.
var Targets = []Target{
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"linux", "amd64"}, {"linux", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
}

// Stamp is every archive entry's time, so a rebuild of one commit gives the
// same archives and the same sums.
var Stamp = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// Release is release.toml read and resolved.
type Release struct {
	Version    string // 0.1.0
	Download   string // the download base, the version filled in; "" until Resolve where release.toml names a path
	Repository string // owner/name the download names; "" until Resolve where release.toml names a path
	Path       string // the download's path under the home, the version filled in, where release.toml names one
	Tag        string // the release's tag, the URL's last path part
	Binary     string // the binary's name, kern by default
	Package    string // the binary's Go package, ./cmd/kern by default
}

var (
	semver   = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	download = regexp.MustCompile(`^https://github\.com/([\w.-]+/[\w.-]+)/releases/download/([\w.-]*\{version\}[\w.-]*)$`)
	relative = regexp.MustCompile(`^releases/download/([\w.-]*\{version\}[\w.-]*)$`)
	binary   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// Read reads release.toml's text. `binary` and `package` default to the bare
// core's, so kern's own release.toml names neither.
func Read(data []byte) (Release, error) {
	var doc struct {
		Version  string `toml:"version"`
		Download string `toml:"download"`
		Binary   string `toml:"binary"`
		Package  string `toml:"package"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return Release{}, fmt.Errorf("%s: %w", Settings, err)
	}
	if !semver.MatchString(doc.Version) {
		return Release{}, fmt.Errorf("%s: version %q is no <major>.<minor>.<patch>", Settings, doc.Version)
	}
	m, path := download.FindStringSubmatch(doc.Download), ""
	if m == nil {
		if rel := relative.FindStringSubmatch(doc.Download); rel != nil {
			m, path = []string{doc.Download, "", rel[1]}, strings.ReplaceAll(doc.Download, "{version}", doc.Version)
		}
	}
	if m == nil {
		return Release{}, fmt.Errorf("%s: download %q is no releases/download/<tag with {version}> (or https://github.com/<owner>/<name>/releases/download/<tag with {version}>)", Settings, doc.Download)
	}
	full := strings.ReplaceAll(doc.Download, "{version}", doc.Version)
	if path != "" {
		full = ""
	}
	name, pkg := doc.Binary, doc.Package
	if name == "" {
		name = DefaultBinary
	}
	if pkg == "" {
		pkg = DefaultPackage
	}
	if !binary.MatchString(name) {
		return Release{}, fmt.Errorf("%s: binary %q is no lower-case name of letters, digits and dashes", Settings, name)
	}
	return Release{
		Version:    doc.Version,
		Download:   full,
		Repository: m[1],
		Path:       path,
		Tag:        strings.ReplaceAll(m[2], "{version}", doc.Version),
		Binary:     name,
		Package:    pkg,
	}, nil
}

// Resolve answers r with its download under h, where release.toml names a
// path; an absolute download stays as it is.
func (r Release) Resolve(h home.Home) Release {
	if r.Path != "" {
		r.Download, r.Repository = h.At(r.Path), h.Tracker()
	}
	return r
}

// Archive names a target's archive: <binary>-<version>-<os>-<arch>.tar.gz, .zip on Windows.
func Archive(r Release, t Target) string {
	ext := ".tar.gz"
	if t.OS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("%s-%s-%s-%s%s", r.Binary, r.Version, t.OS, t.Arch, ext)
}

// Executable names the binary inside a target's archive.
func Executable(r Release, t Target) string {
	if t.OS == "windows" {
		return r.Binary + ".exe"
	}
	return r.Binary
}

// Pack writes one executable into an archive at path: a gzipped tar, or a zip
// where path ends in .zip, the entry named name with mode 0755.
func Pack(path, name string, binary []byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if strings.HasSuffix(path, ".zip") {
		z := zip.NewWriter(f)
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: Stamp}
		h.SetMode(0o755)
		w, err := z.CreateHeader(h)
		if err == nil {
			_, err = w.Write(binary)
		}
		if err == nil {
			err = z.Close()
		}
		return errors.Join(err, f.Close())
	}
	g := gzip.NewWriter(f)
	g.ModTime = Stamp
	t := tar.NewWriter(g)
	err = t.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(binary)), ModTime: Stamp, Typeflag: tar.TypeReg, Format: tar.FormatPAX})
	if err == nil {
		_, err = t.Write(binary)
	}
	if err == nil {
		err = t.Close()
	}
	if err == nil {
		err = g.Close()
	}
	return errors.Join(err, f.Close())
}

// Notes are a release's notes: the binary, its version and its platforms,
// then what it carries, the landing's title, the subject of the landing commit
// it is cut on with its `Integrate <branch>: ` cut off, where one is given.
// Each release is cut by the one landing that assigns its version (kern's
// AGENTS.md "The release"), so its title names what the release brings.
func Notes(r Release, landing string) string {
	notes := fmt.Sprintf("%s %s, for linux, darwin and windows on amd64 and arm64. Verify with sha256sum -c SHA256SUMS (docs/release.md \"Release\").\n", r.Binary, r.Version)
	title, _, _ := strings.Cut(strings.TrimSpace(landing), "\n")
	if head, rest, ok := strings.Cut(title, ": "); ok && strings.HasPrefix(head, "Integrate ") {
		if branch := strings.TrimPrefix(head, "Integrate "); branch != "" && !strings.Contains(branch, " ") {
			title = rest
		}
	}
	if title = strings.TrimSpace(title); title != "" {
		notes += "\n" + title + "\n"
	}
	return notes
}

// Sums writes SHA256SUMS into dir over the files named, sorted, in the
// format `sha256sum -c` reads: the hex sum, two spaces, the file name.
func Sums(dir string, names []string) error {
	sorted := append([]string{}, names...)
	sort.Strings(sorted)
	var b strings.Builder
	for _, name := range sorted {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	return os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(b.String()), 0o644)
}

// Build cross-compiles the binary for every target into out, archives each
// and writes SHA256SUMS; it answers the archives' names. The go build runs in
// dir, the folder that holds release.toml and the binary's package (kern/ for
// the bare core, the application's own folder for its binary).
func Build(r Release, dir, out string, log io.Writer) ([]string, error) {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp("", "kern-release-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	var names []string
	for _, t := range Targets {
		bin := filepath.Join(scratch, t.OS+"-"+t.Arch, Executable(r, t))
		start := time.Now()
		build := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", bin, r.Package)
		build.Dir = dir
		build.Env = append(os.Environ(), "GOOS="+t.OS, "GOARCH="+t.Arch, "CGO_ENABLED=0")
		build.Stdout, build.Stderr = log, log
		if err := build.Run(); err != nil {
			return nil, fmt.Errorf("go build for %s/%s: %w", t.OS, t.Arch, err)
		}
		data, err := os.ReadFile(bin)
		if err != nil {
			return nil, err
		}
		name := Archive(r, t)
		if err := Pack(filepath.Join(out, name), Executable(r, t), data); err != nil {
			return nil, fmt.Errorf("archive %s: %w", name, err)
		}
		st, err := os.Stat(filepath.Join(out, name))
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(log, "release: %s, binary %.1f MB, archive %.1f MB, built in %.1f s\n",
			name, float64(len(data))/1e6, float64(st.Size())/1e6, time.Since(start).Seconds())
		names = append(names, name)
	}
	return names, Sums(out, names)
}

// Inputs answers the files, by their path in the repository as git writes it,
// that the binary in dir is built from: every non-standard package its package
// imports, the package itself among them (each package's files but its tests,
// its embedded files) and the go.mod and go.sum of each module those packages
// come from, kern's through the application's replace among them. A file
// listed is an input; a package folder is too, so a file added or deleted in
// one counts.
func Inputs(r Release, dir string) (folders, files map[string]bool, err error) {
	prefix, err := git(dir, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, nil, err
	}
	main, err := goList(dir, "-m")
	if err != nil {
		return nil, nil, err
	}
	if len(main) != 1 {
		return nil, nil, fmt.Errorf("go list -m in %s answers %d main modules", dir, len(main))
	}
	// A path in the repository: go list's absolute path made relative to the
	// main module's folder, as go list writes both, then under dir's prefix.
	inRepo := func(p string) (string, bool) {
		rel, err := filepath.Rel(main[0].Dir, p)
		if err != nil {
			return "", false
		}
		full := path.Clean(path.Join(strings.TrimSpace(prefix), filepath.ToSlash(rel)))
		return full, full != ".." && !strings.HasPrefix(full, "../")
	}
	pkgs, err := goList(dir, "-deps", r.Package)
	if err != nil {
		return nil, nil, err
	}
	folders, files = map[string]bool{}, map[string]bool{}
	for _, p := range pkgs {
		if p.Standard {
			continue
		}
		if f, ok := inRepo(p.Dir); ok {
			folders[f] = true
			for _, name := range append(append([]string{}, p.GoFiles...), p.EmbedFiles...) {
				files[path.Join(f, filepath.ToSlash(name))] = true
			}
		}
		if p.Module != nil && p.Module.Dir != "" {
			if m, ok := inRepo(p.Module.Dir); ok {
				files[path.Join(m, "go.mod")], files[path.Join(m, "go.sum")] = true, true
			}
		}
	}
	return folders, files, nil
}

// Input says whether a changed file, by its path in the repository, is one of
// the binary's inputs: a file listed, or any file in a package folder but its
// tests and its prose.
func Input(folders, files map[string]bool, name string) bool {
	if files[name] {
		return true
	}
	if !folders[path.Dir(name)] {
		return false
	}
	return !strings.HasSuffix(name, "_test.go") && !strings.HasSuffix(name, ".md")
}

// Guard answers what refuses the checkout at dir: where the tag release.toml
// names exists, every input of the binary that differs between that tag and
// the working tree, files git does not track yet among them. A tag not cut
// yet refuses nothing: the push to main that carries the new version cuts it
// (kern-release.yml). The answer is empty where the released binary is the
// one the checkout builds.
func Guard(r Release, dir string) (released bool, changed []string, err error) {
	if _, err := git(dir, "rev-parse", "-q", "--verify", "refs/tags/"+r.Tag+"^{commit}"); err != nil {
		return false, nil, nil
	}
	folders, files, err := Inputs(r, dir)
	if err != nil {
		return true, nil, err
	}
	out, err := git(dir, "diff", "--name-only", "--no-renames", r.Tag, "--")
	if err != nil {
		return true, nil, err
	}
	// Files not added yet count too, so a run before the commit sees them.
	untracked, err := git(dir, "ls-files", "--others", "--exclude-standard", "--full-name")
	if err != nil {
		return true, nil, err
	}
	for _, name := range strings.Split(strings.TrimSpace(out+"\n"+untracked), "\n") {
		if name != "" && Input(folders, files, name) {
			changed = append(changed, name)
		}
	}
	return true, changed, nil
}

// KindsVariable names the release kind a work branch states for each binary,
// `<binary>=<kind>` joined by commas, as SE's work_tickets.py suite and CI
// set it from the field report's **Component kinds:**. Unset, as on a
// landing and on main, the guard refuses as it always did.
const KindsVariable = "SE_COMPONENT_KINDS"

// Kinds reads KindsVariable's value: each binary and its kind, patch, minor
// or major; an entry it cannot read is an error naming it.
func Kinds(value string) (map[string]string, error) {
	kinds := map[string]string{}
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, kind, ok := strings.Cut(entry, "=")
		if !ok || !binary.MatchString(name) || (kind != "patch" && kind != "minor" && kind != "major") {
			return nil, fmt.Errorf("%s: %q is no <binary>=patch|minor|major", KindsVariable, entry)
		}
		kinds[name] = kind
	}
	return kinds, nil
}

// listed is the part of go list's JSON the guard reads.
type listed struct {
	Dir        string
	Standard   bool
	GoFiles    []string
	EmbedFiles []string
	Module     *struct{ Dir string }
}

func goList(dir string, args ...string) ([]listed, error) {
	cmd := exec.Command("go", append([]string{"list", "-json"}, args...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list %s in %s: %v: %s", strings.Join(args, " "), dir, err, strings.TrimSpace(stderr.String()))
	}
	var all []listed
	for d := json.NewDecoder(bytes.NewReader(out)); d.More(); {
		var p listed
		if err := d.Decode(&p); err != nil {
			return nil, fmt.Errorf("go list %s in %s: %w", strings.Join(args, " "), dir, err)
		}
		all = append(all, p)
	}
	return all, nil
}

// git runs git in dir through kern's git door.
func git(dir string, args ...string) (string, error) {
	return gitdoor.Run(context.Background(), dir, args...)
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

const usage = "usage: release plan [--dir DIR] [--repository OWNER/NAME] | release build [--dir DIR] --out DIR | release notes [--dir DIR] --landing SUBJECT | release guard [--dir DIR]... | " +
	"release api [--dir DIR] | release consumers [--dir DIR] --se DIR --candidate REV"

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "plan" && args[0] != "build" && args[0] != "notes" && args[0] != "guard" && args[0] != "api" && args[0] != "consumers") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch args[0] {
	case "guard":
		return guard(args[1:], stdout, stderr)
	case "api":
		return api(args[1:], stdout, stderr)
	case "consumers":
		return consumers(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("release "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	repository := fs.String("repository", "", "the repository the release is published into (plan)")
	out := fs.String("out", "", "the folder the archives and SHA256SUMS go into (build)")
	landing := fs.String("landing", "", "the subject of the landing commit the release is cut on (notes)")
	dir := fs.String("dir", ".", "the folder holding release.toml and the binary's package; kern/ by default, an application's own folder for its binary")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	data, err := os.ReadFile(filepath.Join(*dir, Settings))
	if err != nil {
		fmt.Fprintf(stderr, "release: %v (run it from kern/, or name the application's folder with --dir)\n", err)
		return 2
	}
	r, err := Read(data)
	if err != nil {
		fmt.Fprintf(stderr, "release: %v\n", err)
		return 2
	}
	switch args[0] {
	case "plan":
		if r.Path != "" {
			h, err := home.Of(context.Background(), *dir)
			if err != nil {
				fmt.Fprintf(stderr, "release: %s's download is a path under the checkout's home: %v\n", Settings, err)
				return 2
			}
			r = r.Resolve(h)
		}
		if *repository != "" && !strings.EqualFold(*repository, r.Repository) {
			fmt.Fprintf(stderr, "release: %s's download names %s, but this is %s: move the release workflow with the URL, or fix the URL\n",
				Settings, r.Repository, *repository)
			return 2
		}
		fmt.Fprintf(stdout, "version=%s\ntag=%s\nrepository=%s\ndownload=%s\nbinary=%s\n",
			r.Version, r.Tag, r.Repository, r.Download, r.Binary)
		return 0
	case "notes":
		fmt.Fprint(stdout, Notes(r, *landing))
		return 0
	default:
		if *out == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		names, err := Build(r, *dir, *out, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "release: %v\n", err)
			return 2
		}
		fmt.Fprintf(stdout, "release: %s, %d archives and SHA256SUMS in %s\n", r.Tag, len(names), *out)
		return 0
	}
}

// dirs is a flag given once per folder.
type dirs []string

func (d *dirs) String() string     { return strings.Join(*d, ",") }
func (d *dirs) Set(v string) error { *d = append(*d, v); return nil }

// guard runs Guard for each folder named, kern/ (the working directory) where
// none is: SE's se.toml [tests.beside.release-guard] names kern's and SE's own.
func guard(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("release guard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var folders dirs
	fs.Var(&folders, "dir", "a folder holding release.toml and the binary's package; once per binary, the working directory by default")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if len(folders) == 0 {
		folders = dirs{"."}
	}
	value, work := os.LookupEnv(KindsVariable)
	kinds, err := Kinds(value)
	if err != nil {
		fmt.Fprintf(stderr, "release guard: %v\n", err)
		return 2
	}
	code := 0
	for _, dir := range folders {
		data, err := os.ReadFile(filepath.Join(dir, Settings))
		if err != nil {
			fmt.Fprintf(stderr, "release guard: %v\n", err)
			return 2
		}
		r, err := Read(data)
		if err != nil {
			fmt.Fprintf(stderr, "release guard: %v\n", err)
			return 2
		}
		released, changed, err := Guard(r, dir)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "release guard: %v\n", err)
			return 2
		case !released:
			fmt.Fprintf(stdout, "release guard: %s %s is not cut yet; the push to main that carries it cuts %s\n", r.Binary, r.Version, r.Tag)
		case len(changed) == 0:
			fmt.Fprintf(stdout, "release guard: %s %s: the checkout builds the binary %s holds\n", r.Binary, r.Version, r.Tag)
		case work && kinds[r.Binary] != "":
			fmt.Fprintf(stdout, "release guard: %s is cut, and %d of the %s binary's inputs changed since; "+
				"the field report states %s %s, so the landing assigns its next version\n",
				r.Tag, len(changed), r.Binary, r.Binary, kinds[r.Binary])
		default:
			prefix, _ := git(dir, "rev-parse", "--show-prefix")
			fmt.Fprintf(stderr, "release guard: %s is cut, and %d of the %s binary's inputs changed since: %s; "+
				"state its kind in the field report, **Component kinds:** %s patch|minor|major, so the landing "+
				"assigns the next version, or raise version in %s, so the landing cuts a release that holds them\n",
				r.Tag, len(changed), r.Binary, strings.Join(changed, ", "), r.Binary,
				path.Join(strings.TrimSpace(prefix), Settings))
			code = 1
		}
	}
	return code
}

// settings reads release.toml in dir for a subcommand named by its prefix.
func settings(dir, prefix string, stderr io.Writer) (Release, bool) {
	data, err := os.ReadFile(filepath.Join(dir, Settings))
	if err == nil {
		var r Release
		if r, err = Read(data); err == nil {
			return r, true
		}
	}
	fmt.Fprintf(stderr, "%s: %v\n", prefix, err)
	return Release{}, false
}

// workKinds reads KindsVariable, set on a work branch.
func workKinds(prefix string, stderr io.Writer) (map[string]string, bool) {
	kinds, err := Kinds(os.Getenv(KindsVariable))
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prefix, err)
		return nil, false
	}
	return kinds, true
}

// api refuses where the public surface breaks as the release's kind does not allow (API).
func api(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("release api", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "the folder holding release.toml and the module whose surface is compared")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	r, ok := settings(*dir, "release api", stderr)
	if !ok {
		return 2
	}
	kinds, ok := workKinds("release api", stderr)
	if !ok {
		return 2
	}
	tag, kind, breaks, err := API(r, *dir, kinds)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "release api: %v\n", err)
		return 2
	case tag == "":
		fmt.Fprintf(stdout, "release api: %s has no release yet to compare its surface with\n", r.Binary)
		return 0
	}
	if kind == "" {
		kind = "none"
	}
	if len(breaks) == 0 {
		fmt.Fprintf(stdout, "release api: %s %s keeps every name of %s its kind %s does not let it break\n", r.Binary, r.Version, tag, kind)
		return 0
	}
	fmt.Fprintf(stderr, "release api: %s %s breaks %d name(s) of %s, kind %s:\n", r.Binary, r.Version, len(breaks), tag, kind)
	for _, b := range breaks {
		fmt.Fprintf(stderr, "  %s: %s\n", b.Name, b.Reason)
	}
	fmt.Fprintf(stderr, "release api: keep each name, or mark it `Deprecated: ` in one release and remove it in a major "+
		"one (**Component kinds:** %s major), naming the change in docs/upgrading.md\n", r.Binary)
	return 1
}

// Consumer runs SE's candidate step in SE's checkout: it places the binary's
// component of SE's tree at the candidate, runs SE's suite and places it back
// (SE's docs/modules.md "Candidates before the tag"). A variable, so a test
// runs no process.
var Consumer = func(se, name, candidate string, out io.Writer) error {
	cmd := exec.Command("uv", "run", "--no-project", "--python", ">=3.11", "python", "scripts/se_modules.py", "candidate", name, candidate)
	cmd.Dir = se
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// consumers runs SE's suite against the candidate before the tag: a release
// that is not major is refused where it fails; a major one is told what its
// consumers must change. A release whose tag exists proves nothing again.
func consumers(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("release consumers", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "the folder holding release.toml")
	se := fs.String("se", "", "SE's checkout, the consumer whose suite runs against the candidate")
	candidate := fs.String("candidate", "", "the candidate's tag, branch or commit, as SE's clone of it fetches it")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *se == "" || *candidate == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	r, ok := settings(*dir, "release consumers", stderr)
	if !ok {
		return 2
	}
	if _, err := git(*dir, "rev-parse", "-q", "--verify", "refs/tags/"+r.Tag+"^{commit}"); err == nil {
		fmt.Fprintf(stdout, "release consumers: %s is released already; nothing to prove before its tag\n", r.Tag)
		return 0
	}
	kinds, ok := workKinds("release consumers", stderr)
	if !ok {
		return 2
	}
	tag, last, err := LastTag(r, *dir)
	if err != nil {
		fmt.Fprintf(stderr, "release consumers: %v\n", err)
		return 2
	}
	kind := Stated(kinds[r.Binary], r.Version)
	if kind == "" && tag != "" {
		kind = Bump(last, r.Version)
	}
	if err := Consumer(*se, r.Binary, *candidate, stderr); err == nil {
		fmt.Fprintf(stdout, "release consumers: SE's suite passes with %s at %s; %s may be tagged\n", r.Binary, *candidate, r.Tag)
		return 0
	} else if kind == "major" {
		fmt.Fprintf(stdout, "release consumers: SE's suite fails with %s at %s (%v); %s is major, so it is tagged, "+
			"and SE moves to it by the steps of docs/upgrading.md\n", r.Binary, *candidate, err, r.Tag)
		return 0
	} else {
		fmt.Fprintf(stderr, "release consumers: SE's suite fails with %s at %s (%v); %s is %s, not major, so it is not tagged: "+
			"fix the break, or state **Component kinds:** %s major\n", r.Binary, *candidate, err, r.Tag, orNone(kind), r.Binary)
		return 1
	}
}

func orNone(kind string) string {
	if kind == "" {
		return "none"
	}
	return kind
}
