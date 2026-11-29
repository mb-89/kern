package gitfake

// clone and checkout: a repository copied from one the fake holds, and its
// working tree moved to a commit, as SE's `se new app` places kern's clone
// (`clone --quiet --no-checkout`, then `checkout --quiet --detach <commit>`).

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// clone: `clone [--quiet] [--no-checkout] <source> <folder>`, where the
// source is a repository the fake holds, named by its path. The clone's
// origin is the source: its branches are origin's remote branches, its tags
// are the clone's, and the source's current branch is the clone's, checked
// out unless --no-checkout leaves the working tree and the index empty.
func (f *Fake) clone(c call) (string, *refusal) {
	checkout := true
	var named []string
	for _, a := range c.args {
		switch {
		case a == "-q" || a == "--quiet":
		case a == "-n" || a == "--no-checkout":
			checkout = false
		case strings.HasPrefix(a, "-"):
			return "", refuse(129, "fake git: clone has no %s", a)
		default:
			named = append(named, a)
		}
	}
	if len(named) != 2 {
		return "", refuse(129, "fake git: clone takes a source and a folder")
	}
	url := join(c.dir, named[0])
	source, ok := f.repos[canonical(url)]
	if !ok {
		return "", refuse(128, "fatal: repository '%s' does not exist", named[0])
	}
	dir := join(c.dir, named[1])
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return "", refuse(128, "fatal: destination path '%s' already exists and is not an empty directory.", named[1])
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", refuse(128, "fatal: %v", err)
	}
	root := canonical(dir)
	r := &repository{root: root, refs: map[string]string{}, sym: map[string]string{},
		index: map[string]string{}, config: map[string]string{
			"remote.origin.url":   url,
			"remote.origin.fetch": "+refs/heads/*:refs/remotes/origin/*",
		}}
	for name, id := range source.refs {
		switch {
		case strings.HasPrefix(name, "refs/heads/"):
			r.refs["refs/remotes/origin/"+strings.TrimPrefix(name, "refs/heads/")] = id
		case strings.HasPrefix(name, "refs/tags/"):
			r.refs[name] = id
		}
	}
	r.head = source.head
	if !source.detached() {
		branch := strings.TrimPrefix(source.head, "refs/heads/")
		if id, ok := source.ref(source.head); ok {
			r.refs[source.head] = id
			r.sym["refs/remotes/origin/HEAD"] = "refs/remotes/origin/" + branch
			r.config["branch."+strings.ToLower(branch)+".remote"] = "origin"
			r.config["branch."+strings.ToLower(branch)+".merge"] = source.head
		}
	}
	f.repos[root] = r
	if id := r.headCommit(); checkout && id != "" {
		if bad := f.placeFor(r, f.commits[id].tree, "checkout"); bad != nil {
			return "", bad
		}
	}
	return "", nil
}

// checkout: `checkout [--quiet] [--detach] <commit>` moves the working tree
// and the index to the commit, leaving untracked files be; HEAD names the
// commit, or the local branch named where --detach is not given. A local
// change or an untracked file the move would overwrite is refused, as git
// refuses it, and nothing moves.
func (f *Fake) checkout(c call) (string, *refusal) {
	r, bad := f.find(c.dir)
	if bad != nil {
		return "", bad
	}
	detach := false
	var named []string
	for _, a := range c.args {
		switch {
		case a == "-q" || a == "--quiet":
		case a == "--detach":
			detach = true
		case strings.HasPrefix(a, "-"):
			return "", refuse(129, "fake git: checkout has no %s", a)
		default:
			named = append(named, a)
		}
	}
	if len(named) != 1 {
		return "", refuse(129, "fake git: checkout takes one commit")
	}
	rev := named[0]
	id, ok := f.resolve(r, rev)
	if !ok {
		if detach {
			return "", refuse(128, "fatal: git checkout: --detach does not take a path argument '%s'", rev)
		}
		return "", refuse(1, "error: pathspec '%s' did not match any file(s) known to git", rev)
	}
	head := id
	if _, branch := r.refs["refs/heads/"+rev]; branch && !detach {
		head = "refs/heads/" + rev
	}
	if bad := f.placeFor(r, f.commits[id].tree, "checkout"); bad != nil {
		return "", bad
	}
	r.head = head
	return "", nil
}

// placeFor moves the working tree and the index from the index's files to
// tree's, for a checkout or a merge (verb): it removes the tracked files tree
// lacks, writes the files tree changes or adds, and stages tree's files. It
// refuses, changing nothing, where that would overwrite a tracked file
// changed on disk or an untracked file git does not ignore (check).
func (f *Fake) placeFor(r *repository, tree map[string]string, verb string) *refusal {
	if bad := f.check(r, tree, verb); bad != nil {
		return bad
	}
	return f.place(r, tree)
}

// check refuses, as git does for a checkout or a merge (verb), a move of the
// working tree to tree's files that would overwrite a tracked file changed on
// disk or an untracked file git does not ignore.
func (f *Fake) check(r *repository, tree map[string]string, verb string) *refusal {
	if r.bare {
		return refuse(128, "fatal: this operation must be run in a work tree")
	}
	disk, bad := f.onDisk(r)
	if bad != nil {
		return bad
	}
	var changed, untracked []string
	for name, staged := range r.index {
		data, there := disk[name]
		want, kept := tree[name]
		local := !there || data != staged
		moves := !kept || want != staged
		if local && moves && (there != kept || data != want) {
			changed = append(changed, name)
		}
	}
	for name, data := range disk {
		if _, tracked := r.index[name]; tracked {
			continue
		}
		if want, ok := tree[name]; ok && want != data {
			untracked = append(untracked, name)
		}
	}
	before := "switch branches"
	if verb == "merge" {
		before = "merge"
	}
	if len(changed) > 0 {
		sort.Strings(changed)
		return refuse(1, "error: Your local changes to the following files would be overwritten by %s:\n\t%s\nPlease commit your changes or stash them before you %s.\nAborting", verb, strings.Join(changed, "\n\t"), before)
	}
	if len(untracked) > 0 {
		sort.Strings(untracked)
		return refuse(1, "error: The following untracked working tree files would be overwritten by %s:\n\t%s\nPlease move or remove them before you %s.\nAborting", verb, strings.Join(untracked, "\n\t"), before)
	}
	return nil
}

// place moves the working tree and the index to tree's files, as placeFor
// says, once check let it.
func (f *Fake) place(r *repository, tree map[string]string) *refusal {
	for name := range r.index {
		if _, kept := tree[name]; kept {
			continue
		}
		p := filepath.Join(r.root, filepath.FromSlash(name))
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return refuse(128, "fatal: %v", err)
		}
		for dir := filepath.Dir(p); dir != r.root && os.Remove(dir) == nil; dir = filepath.Dir(dir) {
		} // git removes the folders a removal empties
	}
	index := map[string]string{}
	for name, data := range tree {
		index[name] = data
		if staged, tracked := r.index[name]; tracked && staged == data {
			continue // unchanged by the move: a local change to it stays
		}
		p := filepath.Join(r.root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return refuse(128, "fatal: %v", err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			return refuse(128, "fatal: %v", err)
		}
	}
	r.index = index
	return nil
}
