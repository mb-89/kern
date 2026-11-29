package gitfake

// The reads SE's delivery runs over commits: diff of a range (its patch, its
// names and statuses), merge-base, ls-tree, show <rev>:<path>, and the
// objects' ids. Blob and tree ids are git's own (the SHA-1 of the object git
// would store), so a fake's tree and a real repository's agree; commit ids
// are the fake's. Every file is a regular, non-executable file (100644).

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

// Objects

// blobID answers the id git gives a file's content.
func blobID(data string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(data), data)))
	return hex.EncodeToString(sum[:])
}

// entry is one name in a folder of a commit's tree: a file or a folder.
type entry struct {
	name   string
	folder bool
	id     string
}

// folderEntries answers the entries directly in folder ("" is the root) of
// tree, in git's tree order: by name, a folder's name compared as if it ended
// in "/".
func folderEntries(tree map[string]string, folder string) []entry {
	prefix := ""
	if folder != "" {
		prefix = folder + "/"
	}
	seen := map[string]bool{}
	var entries []entry
	for name, data := range tree {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		if first, _, nested := strings.Cut(rest, "/"); nested {
			if !seen[first] {
				seen[first] = true
				entries = append(entries, entry{name: first, folder: true, id: treeID(tree, prefix+first)})
			}
			continue
		}
		entries = append(entries, entry{name: rest, id: blobID(data)})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].key() < entries[j].key() })
	return entries
}

func (e entry) key() string {
	if e.folder {
		return e.name + "/"
	}
	return e.name
}

func (e entry) mode() (string, string) {
	if e.folder {
		return "040000", "tree"
	}
	return "100644", "blob"
}

// treeID answers the id git gives the tree of folder ("" is the root).
func treeID(tree map[string]string, folder string) string {
	var body strings.Builder
	for _, e := range folderEntries(tree, folder) {
		mode := "100644"
		if e.folder {
			mode = "40000"
		}
		raw, _ := hex.DecodeString(e.id)
		body.WriteString(mode + " " + e.name + "\x00" + string(raw))
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("tree %d\x00%s", body.Len(), body.String())))
	return hex.EncodeToString(sum[:])
}

// isFolder says whether folder names a folder of tree ("" is the root).
func isFolder(tree map[string]string, folder string) bool {
	if folder == "" {
		return true
	}
	for name := range tree {
		if strings.HasPrefix(name, folder+"/") {
			return true
		}
	}
	return false
}

// quote answers a path as git prints it outside -z (core.quotePath): in
// double quotes, C-escaped, where it holds a control character, a quote, a
// backslash or a byte beyond ASCII; else as it is.
func quote(name string) string {
	plain := true
	for i := 0; i < len(name); i++ {
		if b := name[i]; b < 0x20 || b == '"' || b == '\\' || b >= 0x7f {
			plain = false
			break
		}
	}
	if plain {
		return name
	}
	var out strings.Builder
	out.WriteByte('"')
	for i := 0; i < len(name); i++ {
		switch b := name[i]; b {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteByte(b)
		case '\a':
			out.WriteString(`\a`)
		case '\b':
			out.WriteString(`\b`)
		case '\t':
			out.WriteString(`\t`)
		case '\n':
			out.WriteString(`\n`)
		case '\v':
			out.WriteString(`\v`)
		case '\f':
			out.WriteString(`\f`)
		case '\r':
			out.WriteString(`\r`)
		default:
			if b < 0x20 || b >= 0x7f {
				fmt.Fprintf(&out, `\%03o`, b)
			} else {
				out.WriteByte(b)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

// History

// ancestors answers the commits id reaches through its parents, itself among them.
func (f *Fake) ancestors(id string) map[string]bool {
	seen := map[string]bool{}
	for next := []string{id}; len(next) > 0; {
		at := next[len(next)-1]
		next = next[:len(next)-1]
		if seen[at] {
			continue
		}
		seen[at] = true
		if cm, ok := f.commits[at]; ok {
			next = append(next, cm.parents...)
		}
	}
	return seen
}

// mergeBase answers the best common ancestor of a and b: a common one no other
// common one descends from; where several are (a criss-cross history), the
// one made last, then the smallest id. "" where they share none.
func (f *Fake) mergeBase(a, b string) string {
	ours, theirs := f.ancestors(a), f.ancestors(b)
	var common []string
	for id := range ours {
		if theirs[id] {
			common = append(common, id)
		}
	}
	below := map[string]bool{}
	for _, id := range common {
		for up := range f.ancestors(id) {
			if up != id {
				below[up] = true
			}
		}
	}
	best := ""
	for _, id := range common {
		if below[id] {
			continue
		}
		if best == "" || f.commits[id].when.After(f.commits[best].when) ||
			(f.commits[id].when.Equal(f.commits[best].when) && id < best) {
			best = id
		}
	}
	return best
}

// merge-base: `merge-base <a> <b>`, their best common ancestor (exit 1 for
// none), and `merge-base --is-ancestor <a> <b>`, exit 0 where a is b or an
// ancestor of it, 1 where not.
func (f *Fake) mergeBaseCommand(c call) (string, *refusal) {
	r, bad := f.find(c.dir)
	if bad != nil {
		return "", bad
	}
	ancestor := false
	var revs []string
	for _, a := range c.args {
		switch {
		case a == "--is-ancestor":
			ancestor = true
		case strings.HasPrefix(a, "-"):
			return "", refuse(129, "fake git: merge-base has no %s", a)
		default:
			revs = append(revs, a)
		}
	}
	if len(revs) != 2 {
		return "", refuse(129, "fake git: merge-base takes two revisions")
	}
	var ids [2]string
	for i, rev := range revs {
		id, ok := f.resolve(r, rev)
		if !ok {
			return "", refuse(128, "fatal: Not a valid object name %s", rev)
		}
		ids[i] = id
	}
	if ancestor {
		if !f.ancestors(ids[1])[ids[0]] {
			return "", refuse(1, "")
		}
		return "", nil
	}
	base := f.mergeBase(ids[0], ids[1])
	if base == "" {
		return "", refuse(1, "")
	}
	return base + "\n", nil
}

// Trees and files

// fromCwd answers p, a path relative to the folder prefix ("" for the root),
// as a slash-separated path from the root, and whether it stays inside it.
func fromCwd(prefix, p string) (string, bool) {
	joined := path.Clean(path.Join(prefix, p))
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return "", false
	}
	if joined == "." {
		return "", true
	}
	return joined, true
}

// toCwd answers name, a path from the root, relative to the folder prefix.
func toCwd(prefix, name string) string {
	if prefix == "" {
		return name
	}
	up := ""
	for p := prefix; ; p = path.Dir(p) {
		if name == p {
			if up == "" {
				return "."
			}
			return strings.TrimSuffix(up, "/")
		}
		if strings.HasPrefix(name, p+"/") {
			return up + strings.TrimPrefix(name, p+"/")
		}
		up += "../"
		if path.Dir(p) == "." {
			return up + name
		}
	}
}

// ls-tree: `ls-tree [-r] [-z] [--name-only] [--full-tree] <revision> [--]
// [<path>...]`. Without -r it lists the folder's entries, files and folders;
// with -r every file under it. A path names a file, or a folder: its own
// entry without -r, its files with -r, its entries where it ends in "/". Paths
// are relative to the folder git runs in, as is what it prints, and without
// paths it lists that folder, unless --full-tree takes the root.
func (f *Fake) lsTree(c call) (string, *refusal) {
	r, bad := f.find(c.dir)
	if bad != nil {
		return "", bad
	}
	recurse, nul, nameOnly, full := false, false, false, false
	var rev string
	var specs []string
	dashes := false
	for _, a := range c.args {
		switch {
		case dashes:
			specs = append(specs, a)
		case a == "--":
			dashes = true
		case a == "-r":
			recurse = true
		case a == "-z":
			nul = true
		case a == "--name-only":
			nameOnly = true
		case a == "--full-tree":
			full = true
		case strings.HasPrefix(a, "-"):
			return "", refuse(129, "fake git: ls-tree has no %s", a)
		case rev == "":
			rev = a
		default:
			specs = append(specs, a)
		}
	}
	if rev == "" {
		return "", refuse(129, "fake git: ls-tree takes a revision")
	}
	id, ok := f.resolveTree(r, rev)
	if !ok {
		return "", refuse(128, "fatal: Not a valid object name %s", rev)
	}
	tree := f.commits[id].tree
	prefix := r.rel(c.dir)
	if full {
		prefix = ""
	}
	type listed struct {
		name string
		e    entry
	}
	var found []listed
	seen := map[string]bool{}
	add := func(name string, e entry) {
		if !seen[name] {
			seen[name] = true
			found = append(found, listed{name, e})
		}
	}
	folder := func(name string) {
		if recurse {
			for file, data := range tree {
				if within(file, name) {
					add(file, entry{name: path.Base(file), id: blobID(data)})
				}
			}
			return
		}
		for _, e := range folderEntries(tree, name) {
			add(path.Join(name, e.name), e)
		}
	}
	if len(specs) == 0 {
		folder(prefix)
	}
	for _, spec := range specs {
		name, inside := fromCwd(prefix, spec)
		if !inside {
			return "", refuse(128, "fatal: %s: '%s' is outside repository", spec, spec)
		}
		switch data, file := tree[name]; {
		case file:
			add(name, entry{name: path.Base(name), id: blobID(data)})
		case isFolder(tree, name) && (recurse || strings.HasSuffix(spec, "/") || name == ""):
			folder(name)
		case isFolder(tree, name):
			add(name, entry{name: path.Base(name), folder: true, id: treeID(tree, name)})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i].name, found[j].name
		if found[i].e.folder {
			a += "/"
		}
		if found[j].e.folder {
			b += "/"
		}
		return a < b
	})
	end := "\n"
	if nul {
		end = "\x00"
	}
	var out strings.Builder
	for _, l := range found {
		shown := toCwd(prefix, l.name)
		if !nul {
			shown = quote(shown)
		}
		if nameOnly {
			out.WriteString(shown + end)
			continue
		}
		mode, kind := l.e.mode()
		out.WriteString(mode + " " + kind + " " + l.e.id + "\t" + shown + end)
	}
	return out.String(), nil
}

// resolveTree answers the commit whose tree rev names, with or without ^{tree}.
func (f *Fake) resolveTree(r *repository, rev string) (string, bool) {
	return f.resolve(r, strings.TrimSuffix(rev, "^{tree}"))
}

// show: `show <revision>:<path>`, a file's content as the revision holds it,
// or a folder's entries, a folder's name ending in "/". The path is from the
// root, or from the folder git runs in where it starts with ./ or ../.
func (f *Fake) show(c call) (string, *refusal) {
	r, bad := f.find(c.dir)
	if bad != nil {
		return "", bad
	}
	if len(c.args) != 1 || strings.HasPrefix(c.args[0], "-") || !strings.Contains(c.args[0], ":") {
		return "", refuse(129, "fake git: show answers only <revision>:<path>")
	}
	spec := c.args[0]
	rev, p, _ := strings.Cut(spec, ":")
	id, ok := f.resolve(r, rev)
	if !ok {
		return "", refuse(128, "fatal: invalid object name '%s'.", rev)
	}
	name := strings.Trim(p, "/")
	if p == "." || p == ".." || strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../") {
		joined, inside := fromCwd(r.rel(c.dir), p)
		if !inside {
			return "", refuse(128, "fatal: '%s' is outside repository", p)
		}
		name = joined
	}
	tree := f.commits[id].tree
	if data, file := tree[name]; file {
		return data, nil
	}
	if !isFolder(tree, name) {
		return "", refuse(128, "fatal: path '%s' does not exist in '%s'", name, rev)
	}
	var out strings.Builder
	out.WriteString("tree " + spec + "\n\n")
	for _, e := range folderEntries(tree, name) {
		out.WriteString(e.key() + "\n")
	}
	return out.String(), nil
}

// diff of two commits

// pair is one path a diff of two commits names: its content before and
// after, and where it was renamed, the path it had before and how similar the
// two are, in percent.
type pair struct {
	old, new            string // path before and after; "" where the file is added or deleted
	before, after       string
	hasBefore, hasAfter bool
	renamed             bool
	similarity          int
}

func (p pair) status() string {
	switch {
	case p.renamed:
		return fmt.Sprintf("R%03d", p.similarity)
	case !p.hasBefore:
		return "A"
	case !p.hasAfter:
		return "D"
	}
	return "M"
}

// shown answers the path a pair sorts and is named by: the path after, or before for a deletion.
func (p pair) shown() string {
	if p.new != "" {
		return p.new
	}
	return p.old
}

// pairs answers what changed from tree a to tree b, sorted by path, a deleted
// file paired with an added one as its rename in the added file's place
// unless renames is false (renames).
func pairs(a, b map[string]string, renames bool) []pair {
	var changed []pair
	var added, deleted []string
	for name, data := range a {
		after, ok := b[name]
		switch {
		case !ok:
			deleted = append(deleted, name)
		case after != data:
			changed = append(changed, pair{old: name, new: name, before: data, after: after, hasBefore: true, hasAfter: true})
		}
	}
	for name := range b {
		if _, ok := a[name]; !ok {
			added = append(added, name)
		}
	}
	sort.Strings(added)
	sort.Strings(deleted)
	from := map[string]string{} // added -> deleted
	score := map[string]int{}   // added -> similarity, git's score of 60000
	if renames {
		from, score = findRenames(a, b, deleted, added)
	}
	used := map[string]bool{}
	for _, name := range added {
		if gone, ok := from[name]; ok {
			used[gone] = true
			changed = append(changed, pair{old: gone, new: name, before: a[gone], after: b[name], hasBefore: true,
				hasAfter: true, renamed: true, similarity: score[name] * 100 / maxScore})
			continue
		}
		changed = append(changed, pair{new: name, after: b[name], hasAfter: true})
	}
	for _, name := range deleted {
		if !used[name] {
			changed = append(changed, pair{old: name, before: a[name], hasBefore: true})
		}
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].shown() < changed[j].shown() })
	return changed
}

// Rename detection, as git's diffcore-rename finds renames by default: a
// score out of maxScore says how much of the larger file the other holds;
// a pair scoring at least minimumScore (50%) is a rename.
const (
	maxScore     = 60000
	minimumScore = 30000
)

// findRenames pairs added files with deleted ones in git's three passes:
// equal content (the deleted file of the same base name first); then a
// deleted and an added file each alone in its set with their base name,
// scoring at least 75%; then the best scores left, each file paired once.
// It answers each paired added file's deleted file and score.
func findRenames(a, b map[string]string, deleted, added []string) (map[string]string, map[string]int) {
	from, score := map[string]string{}, map[string]int{}
	taken := map[string]bool{}
	pairUp := func(dst, src string, s int) {
		from[dst], score[dst], taken[src] = src, s, true
	}
	for _, dst := range added {
		best := ""
		for _, src := range deleted {
			if !taken[src] && a[src] == b[dst] && (best == "" || path.Base(src) == path.Base(dst) && path.Base(best) != path.Base(dst)) {
				best = src
			}
		}
		if best != "" {
			pairUp(dst, best, maxScore)
		}
	}
	unique := func(names []string, skip func(string) bool) map[string]string {
		count, one := map[string]int{}, map[string]string{}
		for _, name := range names {
			if !skip(name) {
				count[path.Base(name)]++
				one[path.Base(name)] = name
			}
		}
		for base, n := range count {
			if n != 1 {
				delete(one, base)
			}
		}
		return one
	}
	srcs := unique(deleted, func(n string) bool { return taken[n] })
	dsts := unique(added, func(n string) bool { _, ok := from[n]; return ok })
	for _, dst := range added {
		src, ok := srcs[path.Base(dst)]
		if !ok || dsts[path.Base(dst)] != dst {
			continue
		}
		if s := similar(a[src], b[dst]); s >= minimumScore+(maxScore-minimumScore)/2 {
			pairUp(dst, src, s)
		}
	}
	type candidate struct {
		dst, src string
		score    int
		sameName bool
		dstOrder int
		srcOrder int
	}
	better := func(x, y candidate) bool {
		if x.score != y.score {
			return x.score > y.score
		}
		if x.sameName != y.sameName {
			return x.sameName
		}
		if x.dstOrder != y.dstOrder {
			return x.dstOrder < y.dstOrder
		}
		return x.srcOrder < y.srcOrder
	}
	var all []candidate
	for i, dst := range added {
		if _, ok := from[dst]; ok {
			continue
		}
		var mine []candidate
		for j, src := range deleted {
			if taken[src] {
				continue
			}
			if s := similar(a[src], b[dst]); s >= minimumScore {
				mine = append(mine, candidate{dst, src, s, path.Base(src) == path.Base(dst), i, j})
			}
		}
		sort.Slice(mine, func(i, j int) bool { return better(mine[i], mine[j]) })
		all = append(all, mine[:min(len(mine), 4)]...) // git keeps each added file's 4 best
	}
	sort.Slice(all, func(i, j int) bool { return better(all[i], all[j]) })
	for _, c := range all {
		if _, ok := from[c.dst]; ok || taken[c.src] {
			continue
		}
		pairUp(c.dst, c.src, c.score)
	}
	return from, score
}

// similar answers git's score of how much of src dst holds: the bytes of
// their spans in common (spans), over the larger file's size; 0 where their
// sizes alone rule a rename out.
func similar(src, dst string) int {
	larger, smaller := max(len(src), len(dst)), min(len(src), len(dst))
	if larger*(maxScore-minimumScore) < (larger-smaller)*maxScore || len(dst) == 0 {
		return 0
	}
	have, want := spans(src), spans(dst)
	copied := 0
	for hash, n := range have {
		copied += min(n, want[hash])
	}
	return int(int64(copied) * maxScore / int64(larger))
}

// spans answers the bytes of data in each span git's diffcore-delta hashes:
// a span ends at a newline or after 64 bytes; in text, a CR before a LF is
// not counted.
func spans(data string) map[uint32]int {
	const base = 107927
	text := !binary(data)
	out := map[uint32]int{}
	var accum1, accum2 uint32
	n := 0
	for i := 0; i < len(data); i++ {
		c := uint32(data[i])
		if text && c == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			continue
		}
		old := accum1
		accum1 = (accum1 << 7) ^ (accum2 >> 25)
		accum2 = (accum2 << 7) ^ (old >> 25)
		accum1 += c
		n++
		if n < 64 && c != '\n' {
			continue
		}
		out[(accum1+accum2*0x61)%base] += n
		n, accum1, accum2 = 0, 0, 0
	}
	if n > 0 {
		out[(accum1+accum2*0x61)%base] += n
	}
	return out
}

// diffCommits: `diff [<options>] <a>..<b>`, `<a> <b>` or `<a>...<b>` (from
// their merge base), with --name-only, --name-status [-z], or the patch,
// --unified=<n> (-U<n>) lines of context about each change, its paths
// prefixed by --src-prefix and --dst-prefix (a/ and b/).
func (f *Fake) diffCommits(r *repository, o diffOptions) (string, *refusal) {
	var ids [2]string
	for i, rev := range o.ends {
		if rev == "" {
			rev = "HEAD"
		}
		id, ok := f.resolve(r, rev)
		if !ok {
			return "", refuse(128, "fatal: bad revision '%s'", rev)
		}
		ids[i] = id
	}
	if o.symmetric {
		base := f.mergeBase(ids[0], ids[1])
		if base == "" {
			return "", refuse(128, "fatal: %s...%s: no merge base", o.ends[0], o.ends[1])
		}
		ids[0] = base
	}
	changed := pairs(f.commits[ids[0]].tree, f.commits[ids[1]].tree, o.renames)
	end := "\n"
	if o.nul {
		end = "\x00"
	}
	name := func(p string) string {
		if o.nul {
			return p
		}
		return quote(p)
	}
	var out strings.Builder
	for _, p := range changed {
		switch {
		case o.nameOnly:
			out.WriteString(name(p.shown()) + end)
		case o.nameStatus:
			fields := []string{p.status(), name(p.shown())}
			if p.renamed {
				fields = []string{p.status(), name(p.old), name(p.new)}
			}
			if o.nul { // -z ends the status and each path with NUL
				out.WriteString(strings.Join(fields, end) + end)
			} else {
				out.WriteString(strings.Join(fields, "\t") + end)
			}
		default:
			out.WriteString(patch(p, o))
		}
	}
	return out.String(), nil
}

type diffOptions struct {
	nameOnly, nameStatus, nul, renames, symmetric, unmerged bool
	context                                                 int
	src, dst                                                string
	ends                                                    [2]string
}

// patch answers git's patch of one pair.
func patch(p pair, o diffOptions) string {
	before, after := p.old, p.new
	if before == "" {
		before = after
	}
	if after == "" {
		after = before
	}
	var out strings.Builder
	out.WriteString("diff --git " + quote(o.src+before) + " " + quote(o.dst+after) + "\n")
	switch {
	case !p.hasBefore:
		out.WriteString("new file mode 100644\n")
		out.WriteString("index 0000000.." + blobID(p.after)[:7] + "\n")
	case !p.hasAfter:
		out.WriteString("deleted file mode 100644\n")
		out.WriteString("index " + blobID(p.before)[:7] + "..0000000\n")
	case p.renamed:
		fmt.Fprintf(&out, "similarity index %d%%\nrename from %s\nrename to %s\n", p.similarity, quote(before), quote(after))
		if p.before == p.after {
			return out.String()
		}
		out.WriteString("index " + blobID(p.before)[:7] + ".." + blobID(p.after)[:7] + " 100644\n")
	default:
		out.WriteString("index " + blobID(p.before)[:7] + ".." + blobID(p.after)[:7] + " 100644\n")
	}
	from, to := quote(o.src+before), quote(o.dst+after)
	if !p.hasBefore {
		from = "/dev/null"
	}
	if !p.hasAfter {
		to = "/dev/null"
	}
	if binary(p.before) || binary(p.after) {
		out.WriteString("Binary files " + from + " and " + to + " differ\n")
		return out.String()
	}
	if p.before == p.after { // an empty file added or deleted
		return out.String()
	}
	out.WriteString("--- " + from + "\n+++ " + to + "\n")
	out.WriteString(hunks(splitLines(p.before), splitLines(p.after), o.context))
	return out.String()
}

// binary says whether git takes data for binary: a NUL among its first 8000 bytes.
func binary(data string) bool {
	if len(data) > 8000 {
		data = data[:8000]
	}
	return strings.IndexByte(data, 0) >= 0
}

// splitLines answers data's lines, each with its newline; the last may lack one.
func splitLines(data string) []string {
	var lines []string
	for data != "" {
		i := strings.IndexByte(data, '\n')
		if i < 0 {
			lines = append(lines, data)
			break
		}
		lines = append(lines, data[:i+1])
		data = data[i+1:]
	}
	return lines
}

// The line diff

// changedLines answers which lines of a and of b a shortest edit script
// deletes and adds (Myers' algorithm), each change then slid as far down as
// it goes over equal lines, as git places it. Git's indent heuristic may place
// a change that can slide elsewhere, by its blank lines and indentation.
func changedLines(a, b []string) ([]bool, []bool) {
	ca, cb := make([]bool, len(a)), make([]bool, len(b))
	lo := 0
	for lo < len(a) && lo < len(b) && a[lo] == b[lo] {
		lo++
	}
	ha, hb := len(a), len(b)
	for ha > lo && hb > lo && a[ha-1] == b[hb-1] {
		ha--
		hb--
	}
	myers(a[lo:ha], b[lo:hb], ca[lo:ha], cb[lo:hb])
	compact(a, ca)
	compact(b, cb)
	return ca, cb
}

// myers marks in ca and cb the lines a shortest edit script from a to b
// deletes and adds.
func myers(a, b []string, ca, cb []bool) {
	n, m := len(a), len(b)
	most := n + m
	if most == 0 {
		return
	}
	offset := most
	v := make([]int, 2*most+2)
	var trace [][]int
	found := -1
	for d := 0; d <= most && found < 0; d++ {
		trace = append(trace, append([]int{}, v...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				found = d
				break
			}
		}
	}
	x, y := n, m
	for d := found; d > 0; d-- {
		prev := trace[d]
		k := x - y
		var pk int
		if k == -d || (k != d && prev[offset+k-1] < prev[offset+k+1]) {
			pk = k + 1
		} else {
			pk = k - 1
		}
		px := prev[offset+pk]
		py := px - pk
		for x > px && y > py {
			x--
			y--
		}
		if pk == k+1 {
			cb[py] = true
		} else {
			ca[px] = true
		}
		x, y = px, py
	}
}

// compact slides each run of changed lines first up, then down, as far as the
// lines it passes are equal, merging runs that meet, as git's
// xdl_change_compact does before its heuristics.
func compact(lines []string, changed []bool) {
	n := len(lines)
	for start := 0; start < n; {
		if !changed[start] {
			start++
			continue
		}
		end := start
		for end < n && changed[end] {
			end++
		}
		for {
			size := end - start
			for start > 0 && lines[start-1] == lines[end-1] {
				start--
				end--
				changed[start], changed[end] = true, false
				for start > 0 && changed[start-1] {
					start--
				}
			}
			for end < n && lines[start] == lines[end] {
				changed[start], changed[end] = false, true
				start++
				end++
				for end < n && changed[end] {
					end++
				}
			}
			if end-start == size {
				break
			}
		}
		start = end
	}
}

// change is one run of changed lines: a[a0:a1] become b[b0:b1].
type change struct{ a0, a1, b0, b1 int }

func changes(ca, cb []bool) []change {
	var out []change
	i, j := 0, 0
	for i < len(ca) || j < len(cb) {
		if i < len(ca) && j < len(cb) && !ca[i] && !cb[j] {
			i++
			j++
			continue
		}
		c := change{a0: i, b0: j}
		for i < len(ca) && ca[i] {
			i++
		}
		for j < len(cb) && cb[j] {
			j++
		}
		c.a1, c.b1 = i, j
		out = append(out, c)
	}
	return out
}

// hunks answers the patch's hunks of a to b with n lines of context, each
// header naming the function line git's default driver finds above it.
func hunks(a, b []string, n int) string {
	all := changes(changedLines(a, b))
	var out strings.Builder
	funcLine, funcPrev := "", -1
	for first := 0; first < len(all); {
		last := first
		for last+1 < len(all) && all[last+1].a0-all[last].a1 <= 2*n {
			last++
		}
		s1, s2 := max(all[first].a0-n, 0), max(all[first].b0-n, 0)
		e1, e2 := min(all[last].a1+n, len(a)), min(all[last].b1+n, len(b))
		for l := s1 - 1; l != funcPrev && l >= 0; l-- {
			if found, ok := funcName(a[l]); ok {
				funcLine = found
				break
			}
		}
		funcPrev = s1 - 1
		out.WriteString("@@ -" + hunkRange(s1, e1-s1) + " +" + hunkRange(s2, e2-s2) + " @@")
		if funcLine != "" {
			out.WriteString(" " + funcLine)
		}
		out.WriteString("\n")
		line := func(mark byte, text string) {
			out.WriteByte(mark)
			out.WriteString(text)
			if !strings.HasSuffix(text, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
		i := s1
		for _, c := range all[first : last+1] {
			for ; i < c.a0; i++ {
				line(' ', a[i])
			}
			for k := c.a0; k < c.a1; k++ {
				line('-', a[k])
			}
			for k := c.b0; k < c.b1; k++ {
				line('+', b[k])
			}
			i = c.a1
		}
		for ; i < e1; i++ {
			line(' ', a[i])
		}
		first = last + 1
	}
	return out.String()
}

// hunkRange answers a hunk's start and count as git writes them: the count
// left out where it is 1, the start the line before where it is 0.
func hunkRange(start, count int) string {
	if count == 0 {
		return strconv.Itoa(start) + ",0"
	}
	if count == 1 {
		return strconv.Itoa(start + 1)
	}
	return strconv.Itoa(start+1) + "," + strconv.Itoa(count)
}

// funcName answers the line as git's default function line: one that starts
// with a letter, "_" or "$", cut to 80 bytes, its trailing space trimmed.
func funcName(line string) (string, bool) {
	if line == "" {
		return "", false
	}
	if c := line[0]; !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$') {
		return "", false
	}
	if len(line) > 80 {
		line = line[:80]
	}
	return strings.TrimRight(line, " \t\n\v\f\r"), true
}
