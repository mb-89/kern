package main

// The release's public surface (kern/docs/release.md "Release"): every exported name
// of every package a consumer can import, with its signature, read from the
// sources alone, compared with the last release's. A removal or a changed
// signature needs a major release, and a removal a name the last release
// marked deprecated, as Go marks one: a paragraph of its doc that starts
// `Deprecated: `.

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Decl is one exported name: its signature as the surface compares it, and
// whether its release marked it deprecated (itself, its type or its package).
type Decl struct {
	Signature  string
	Deprecated bool
}

// Surface reads the public surface of the module whose files files holds, by
// their path from the module's folder: each exported name of each importable
// package, keyed `<package folder>.<name>` (`.` the module's own), a method or
// a field as `<package folder>.<type>.<name>`. A package main, a folder under
// an internal/, testdata/, vendor/ or a hidden folder, a nested module and the
// tests are no part of it.
func Surface(files map[string][]byte) (map[string]Decl, error) {
	nested := map[string]bool{}
	for name := range files {
		if dir := path.Dir(name); path.Base(name) == "go.mod" && dir != "." {
			nested[dir] = true
		}
	}
	byDir := map[string][]string{}
	for name := range files {
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") && importable(path.Dir(name), nested) {
			byDir[path.Dir(name)] = append(byDir[path.Dir(name)], name)
		}
	}
	surface := map[string]Decl{}
	for dir, names := range byDir {
		sort.Strings(names)
		fset := token.NewFileSet()
		var parsed []*ast.File
		deprecated := false
		for _, name := range names {
			f, err := parser.ParseFile(fset, name, files[name], parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			if f.Name.Name == "main" || ignored(f) {
				continue
			}
			parsed = append(parsed, f)
			deprecated = deprecated || marked(f.Doc)
		}
		for _, f := range parsed {
			declare(surface, dir, f, deprecated)
		}
	}
	return surface, nil
}

// importable says whether a consumer can import the package in dir.
func importable(dir string, nested map[string]bool) bool {
	if dir == "." {
		return true
	}
	parts := strings.Split(dir, "/")
	for i, part := range parts {
		if part == "internal" || part == "testdata" || part == "vendor" || strings.HasPrefix(part, ".") || strings.HasPrefix(part, "_") {
			return false
		}
		if nested[strings.Join(parts[:i+1], "/")] {
			return false
		}
	}
	return true
}

// ignored says whether a file is built never: `//go:build ignore`.
func ignored(f *ast.File) bool {
	for _, g := range f.Comments {
		if g.Pos() >= f.Package {
			break
		}
		for _, c := range g.List {
			if strings.TrimSpace(c.Text) == "//go:build ignore" {
				return true
			}
		}
	}
	return false
}

// marked says whether a doc carries Go's deprecation paragraph.
func marked(doc *ast.CommentGroup) bool {
	if doc == nil {
		return false
	}
	for _, line := range strings.Split(doc.Text(), "\n") {
		if strings.HasPrefix(line, "Deprecated: ") {
			return true
		}
	}
	return false
}

// declare adds each exported name f declares to surface.
func declare(surface map[string]Decl, dir string, f *ast.File, pkgDeprecated bool) {
	add := func(name, sig string, deprecated bool) {
		key := dir + "." + name
		d := Decl{Signature: sig, Deprecated: deprecated || pkgDeprecated}
		if old, ok := surface[key]; ok && old.Signature != sig {
			// A name declared per platform: each signature it has.
			sigs := strings.Split(old.Signature, " | ")
			sigs = append(sigs, sig)
			sort.Strings(sigs)
			d.Signature, d.Deprecated = strings.Join(sigs, " | "), d.Deprecated && old.Deprecated
		}
		surface[key] = d
	}
	types := map[string]bool{} // the exported types f declares deprecated
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, spec := range g.Specs {
			ts := spec.(*ast.TypeSpec)
			if !ts.Name.IsExported() {
				continue
			}
			dep := marked(g.Doc) || marked(ts.Doc)
			types[ts.Name.Name] = dep
			add(ts.Name.Name, typeSignature(ts), dep)
			if st, ok := ts.Type.(*ast.StructType); ok {
				for _, field := range st.Fields.List {
					for _, name := range fieldNames(field) {
						if ast.IsExported(name) {
							add(ts.Name.Name+"."+name, expr(field.Type), dep || marked(field.Doc))
						}
					}
				}
			}
		}
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			sig := "func" + typeParams(d.Type.TypeParams) + signature(d.Type)
			if d.Recv == nil {
				add(d.Name.Name, sig, marked(d.Doc))
				continue
			}
			recv := d.Recv.List[0].Type
			pointer := ""
			if star, ok := recv.(*ast.StarExpr); ok {
				recv, pointer = star.X, "*"
			}
			switch r := recv.(type) {
			case *ast.IndexExpr:
				recv = r.X
			case *ast.IndexListExpr:
				recv = r.X
			}
			base, ok := recv.(*ast.Ident)
			if !ok || !base.IsExported() {
				continue
			}
			add(base.Name+"."+d.Name.Name, "func ("+pointer+base.Name+")"+signature(d.Type), marked(d.Doc) || types[base.Name])
		case *ast.GenDecl:
			if d.Tok != token.CONST && d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				vs := spec.(*ast.ValueSpec)
				sig := d.Tok.String()
				if vs.Type != nil {
					sig += " " + expr(vs.Type)
				}
				for _, name := range vs.Names {
					if name.IsExported() {
						add(name.Name, sig, marked(d.Doc) || marked(vs.Doc))
					}
				}
			}
		}
	}
}

// typeSignature is a type's signature: a struct's is its kind alone, its
// exported fields being names of their own; an interface's is every exported
// method and embedded type it holds, sorted, as adding one breaks an
// implementation; any other type's is its definition.
func typeSignature(ts *ast.TypeSpec) string {
	head := "type" + typeParams(ts.TypeParams) + " "
	if ts.Assign.IsValid() {
		head += "= "
	}
	switch t := ts.Type.(type) {
	case *ast.StructType:
		return head + "struct"
	case *ast.InterfaceType:
		var parts []string
		for _, m := range t.Methods.List {
			if len(m.Names) == 0 {
				parts = append(parts, expr(m.Type))
				continue
			}
			for _, name := range m.Names {
				if name.IsExported() {
					parts = append(parts, name.Name+signature(m.Type.(*ast.FuncType)))
				} else {
					parts = append(parts, "unexported "+name.Name)
				}
			}
		}
		sort.Strings(parts)
		return head + "interface{" + strings.Join(parts, "; ") + "}"
	}
	return head + expr(ts.Type)
}

// fieldNames answers a struct field's names, an embedded field's its type's.
func fieldNames(field *ast.Field) []string {
	if len(field.Names) > 0 {
		names := make([]string, len(field.Names))
		for i, n := range field.Names {
			names[i] = n.Name
		}
		return names
	}
	t := field.Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	switch x := t.(type) {
	case *ast.Ident:
		return []string{x.Name}
	case *ast.SelectorExpr:
		return []string{x.Sel.Name}
	case *ast.IndexExpr:
		return fieldNames(&ast.Field{Type: x.X})
	case *ast.IndexListExpr:
		return fieldNames(&ast.Field{Type: x.X})
	}
	return nil
}

// signature is a func type's parameters and results by their types alone, so
// renaming a parameter changes nothing.
func signature(ft *ast.FuncType) string {
	s := "(" + strings.Join(fieldTypes(ft.Params), ", ") + ")"
	if results := fieldTypes(ft.Results); len(results) > 0 {
		s += " (" + strings.Join(results, ", ") + ")"
	}
	return s
}

func typeParams(fl *ast.FieldList) string {
	if fl == nil || len(fl.List) == 0 {
		return ""
	}
	return "[" + strings.Join(fieldTypes(fl), ", ") + "]"
}

func fieldTypes(fl *ast.FieldList) []string {
	if fl == nil {
		return nil
	}
	var types []string
	for _, field := range fl.List {
		n := len(field.Names)
		if n == 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			types = append(types, expr(field.Type))
		}
	}
	return types
}

// expr prints an expression on one line, without its comments.
func expr(e ast.Expr) string {
	var b bytes.Buffer
	printer.Fprint(&b, token.NewFileSet(), stripped(e))
	return strings.Join(strings.Fields(b.String()), " ")
}

// stripped answers e without the field docs and comments printer would print.
func stripped(e ast.Expr) ast.Expr {
	ast.Inspect(e, func(n ast.Node) bool {
		if f, ok := n.(*ast.Field); ok {
			f.Doc, f.Comment = nil, nil
		}
		return true
	})
	return e
}

// Break is one name the release changes in a way its kind does not allow.
type Break struct {
	Name, Reason string
}

// Compare answers what refuses a release of kind (patch, minor, major, or ""
// for none) whose surface is now against the last release's, was: each name
// removed or whose signature changed without a major kind, and each name
// removed that was not marked deprecated, whatever the kind. Sorted by name.
func Compare(was, now map[string]Decl, kind string) []Break {
	var breaks []Break
	stated := kind
	if stated == "" {
		stated = "none"
	}
	for name, old := range was {
		cur, kept := now[name]
		var reasons []string
		switch {
		case !kept:
			if kind != "major" {
				reasons = append(reasons, "removed, and the release kind is "+stated+", not major")
			}
			if !old.Deprecated {
				reasons = append(reasons, "removed, and the last release did not mark it deprecated (a doc paragraph `Deprecated: <what to use instead>`)")
			}
		case cur.Signature != old.Signature && kind != "major":
			reasons = append(reasons, fmt.Sprintf("its signature changed from %q to %q, and the release kind is %s, not major", old.Signature, cur.Signature, stated))
		}
		if len(reasons) > 0 {
			breaks = append(breaks, Break{name, strings.Join(reasons, "; ")})
		}
	}
	sort.Slice(breaks, func(i, j int) bool { return breaks[i].Name < breaks[j].Name })
	return breaks
}

// version is a release's <major>.<minor>.<patch>.
type version [3]int

func parseVersion(s string) (version, bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var v version
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || strconv.Itoa(n) != p {
			return version{}, false
		}
		v[i] = n
	}
	return v, true
}

func (v version) less(w version) bool {
	for i := range v {
		if v[i] != w[i] {
			return v[i] < w[i]
		}
	}
	return false
}

// Bump is the kind of release from the version last released to the next: a
// major below 1.0.0 a minor too, as there a minor may break; "" where they
// are the same.
func Bump(last, next string) string {
	l, _ := parseVersion(last)
	n, _ := parseVersion(next)
	switch {
	case l == n:
		return ""
	case n[0] != l[0] || (l[0] == 0 && n[1] != l[1]):
		return "major"
	case n[1] != l[1]:
		return "minor"
	}
	return "patch"
}

// Stated is the kind a work branch states for a binary at version: below
// 1.0.0 a minor is a major, as the landing's next version may break there.
func Stated(kind, version string) string {
	if v, _ := parseVersion(version); kind == "minor" && v[0] == 0 {
		return "major"
	}
	return kind
}

// LastTag answers the last release's tag and version: of the tags git holds
// in the scheme release.toml names, the one with the newest version not newer
// than release.toml's. Where there is none, both are "".
func LastTag(r Release, dir string) (tag, ver string, err error) {
	prefix, suffix, _ := strings.Cut(r.Tag, r.Version)
	next, _ := parseVersion(r.Version)
	out, err := git(dir, "for-each-ref", "--format=%(refname:lstrip=2)", "refs/tags/")
	if err != nil {
		return "", "", err
	}
	var best version
	for _, name := range strings.Split(out, "\n") {
		name = strings.TrimSpace(name)
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) || len(name) < len(prefix)+len(suffix) {
			continue
		}
		v, ok := parseVersion(name[len(prefix) : len(name)-len(suffix)])
		if !ok || next.less(v) || (tag != "" && v.less(best)) {
			continue
		}
		tag, best = name, v
	}
	if tag == "" {
		return "", "", nil
	}
	return tag, fmt.Sprintf("%d.%d.%d", best[0], best[1], best[2]), nil
}

// Released reads the module at dir as rev holds it: its .go files and go.mod
// files by their path from dir, through git archive.
func Released(dir, rev string) (map[string][]byte, error) {
	prefix, err := git(dir, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	treeish := rev
	if p := strings.Trim(strings.TrimSpace(prefix), "/"); p != "" {
		treeish += ":" + p
	}
	out, err := git(dir, "archive", "--format=tar", treeish)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	r := tar.NewReader(strings.NewReader(out))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("git archive %s: %w", treeish, err)
		}
		if h.Typeflag != tar.TypeReg || !wanted(h.Name) {
			continue
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		files[path.Clean(h.Name)] = data
	}
}

// wanted says whether a file is one Surface reads.
func wanted(name string) bool {
	return strings.HasSuffix(name, ".go") || path.Base(name) == "go.mod"
}

// Working reads the module at dir as its working tree holds it, as Released does.
func Working(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !wanted(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	return files, err
}

// API answers what refuses the release at dir: the last release's tag, the
// kind the release is held to and the breaks Compare finds. The kind is the
// one a work branch states for the binary (KindsVariable), else the bump from
// the last release's version to release.toml's. Without a last release
// nothing refuses.
func API(r Release, dir string, kinds map[string]string) (tag, kind string, breaks []Break, err error) {
	tag, last, err := LastTag(r, dir)
	if err != nil || tag == "" {
		return "", "", nil, err
	}
	kind = Stated(kinds[r.Binary], r.Version)
	if kind == "" {
		kind = Bump(last, r.Version)
	}
	was, err := Released(dir, tag)
	if err != nil {
		return tag, kind, nil, err
	}
	files, err := Working(dir)
	if err != nil {
		return tag, kind, nil, err
	}
	before, err := Surface(was)
	if err != nil {
		return tag, kind, nil, fmt.Errorf("%s: %w", tag, err)
	}
	now, err := Surface(files)
	if err != nil {
		return tag, kind, nil, err
	}
	return tag, kind, Compare(before, now, kind), nil
}
