package gitfake

// The writes SE's sync and push run between repositories: fetch, merge and
// push, a remote being another repository the fake holds, named by its path
// (or a file: URL) in remote.<name>.url or by the path itself. The fake has
// one store of commits for all of them, so a fetch or push moves refs only.
// What git prints to standard error the fake does not print; standard output
// is git's as -q leaves it.

import (
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// remoteRepository answers the repository a remote names, and how a refusal names it.
func (f *Fake) remoteRepository(r *repository, name string) (*repository, *refusal) {
	location, configured := r.config["remote."+strings.ToLower(name)+".url"]
	if !configured {
		location = name
	}
	if strings.HasPrefix(location, "file:") {
		if u, err := url.Parse(location); err == nil {
			location = u.Path
			if runtime.GOOS == "windows" {
				location = strings.TrimPrefix(location, "/")
			}
		}
	}
	p := canonical(join(r.root, filepath.FromSlash(location)))
	if filepath.Base(p) == ".git" {
		p = filepath.Dir(p)
	}
	if remote, ok := f.repos[p]; ok {
		return remote, nil
	}
	return nil, refuse(128, "fatal: '%s' does not appear to be a git repository\nfatal: Could not read from remote repository.\n\n"+
		"Please make sure you have the correct access rights\nand the repository exists.", name)
}

// short answers a ref's name without refs/heads/, refs/tags/ or refs/remotes/.
func short(ref string) string {
	for _, prefix := range []string{"refs/heads/", "refs/tags/", "refs/remotes/"} {
		if strings.HasPrefix(ref, prefix) {
			return strings.TrimPrefix(ref, prefix)
		}
	}
	return ref
}

// fetch: `fetch [-q] [--prune] <remote> [<refspec>...]`. A refspec is
// [+]<src>[:<dst>], a glob as refs/heads/*:refs/remotes/origin/*, a branch,
// a tag or a commit the remote reaches; without one the remote's configured
// refspec (remote.<name>.fetch). A ref fetched without a place lands in
// FETCH_HEAD; a branch whose place the configured refspec names is moved
// there too. A move that is no fast-forward needs + (a tag never moves
// without it). --prune deletes what a glob's place holds that the remote no
// longer has; tags of commits fetched come along. --unshallow is refused, the
// fake's clones being whole.
func (f *Fake) fetch(c call) (string, *refusal) {
	r, bad := f.find(c.dir)
	if bad != nil {
		return "", bad
	}
	prune := false
	var named []string
	for _, a := range c.args {
		switch {
		case a == "-q" || a == "--quiet":
		case a == "--prune" || a == "-p":
			prune = true
		case a == "--unshallow":
			return "", refuse(128, "fatal: --unshallow on a complete repository does not make sense")
		case strings.HasPrefix(a, "-"):
			return "", refuse(129, "fake git: fetch has no %s", a)
		default:
			named = append(named, a)
		}
	}
	if len(named) == 0 {
		return "", refuse(129, "fake git: fetch takes a remote")
	}
	name, specs := named[0], named[1:]
	remote, bad := f.remoteRepository(r, name)
	if bad != nil {
		return "", bad
	}
	configured := r.config["remote."+strings.ToLower(name)+".fetch"]
	if len(specs) == 0 && configured != "" {
		specs = []string{configured}
	}
	var fetched []string
	var rejected []string
	update := func(dst, id string, force bool) {
		old, exists := r.refs[dst]
		switch {
		case exists && old == id:
		case exists && strings.HasPrefix(dst, "refs/tags/") && !force:
			rejected = append(rejected, fmt.Sprintf(" ! [rejected]        %s -> %s  (would clobber existing tag)", short(dst), short(dst)))
		case exists && !force && !f.ancestors(id)[old]:
			rejected = append(rejected, fmt.Sprintf(" ! [rejected]        %s -> %s  (non-fast-forward)", short(dst), short(dst)))
		default:
			r.refs[dst] = id
		}
	}
	// opportunistic moves a branch fetched without a place where the configured refspec names one.
	opportunistic := func(src, id string) {
		force, from, to, ok := glob(configured)
		if ok && strings.HasPrefix(src, from) {
			update(to+strings.TrimPrefix(src, from), id, force)
		}
	}
	fetchHead := ""
	for _, spec := range specs {
		force, src, dst := strings.HasPrefix(spec, "+"), "", ""
		src, dst, _ = strings.Cut(strings.TrimPrefix(spec, "+"), ":")
		if strings.HasSuffix(src, "/*") {
			if !strings.HasSuffix(dst, "/*") {
				return "", refuse(128, "fatal: invalid refspec '%s'", spec)
			}
			from, to := strings.TrimSuffix(src, "*"), strings.TrimSuffix(dst, "*")
			if prune {
				for ref := range r.refs {
					if strings.HasPrefix(ref, to) {
						if _, there := remote.refs[from+strings.TrimPrefix(ref, to)]; !there {
							delete(r.refs, ref)
						}
					}
				}
			}
			for ref, id := range remote.refs {
				if strings.HasPrefix(ref, from) {
					update(to+strings.TrimPrefix(ref, from), id, force)
					fetched = append(fetched, id)
				}
			}
			continue
		}
		full, id := "", ""
		for _, candidate := range []string{src, "refs/" + src, "refs/tags/" + src, "refs/heads/" + src} {
			if found, ok := remote.ref(candidate); ok {
				full, id = candidate, found
				break
			}
		}
		if full == "" {
			if _, known := f.commits[src]; known && f.reaches(remote, src) {
				id = src
			} else {
				return "", refuse(128, "fatal: couldn't find remote ref %s", src)
			}
		}
		fetched = append(fetched, id)
		if fetchHead == "" {
			fetchHead = id
		}
		switch {
		case dst != "":
			if !strings.HasPrefix(dst, "refs/") {
				dst = "refs/heads/" + dst
			}
			update(dst, id, force)
		case full != "":
			opportunistic(full, id)
		}
	}
	// tags that name a commit fetched come along, where the repository lacks them
	reached := map[string]bool{}
	for _, id := range fetched {
		for up := range f.ancestors(id) {
			reached[up] = true
		}
	}
	for ref, id := range remote.refs {
		if _, have := r.refs[ref]; strings.HasPrefix(ref, "refs/tags/") && !have && reached[id] {
			r.refs[ref] = id
		}
	}
	if fetchHead != "" {
		r.refs["FETCH_HEAD"] = fetchHead
	}
	if len(rejected) > 0 {
		sort.Strings(rejected)
		return "", refuse(1, "From %s\n%s", name, strings.Join(rejected, "\n"))
	}
	return "", nil
}

// glob answers a glob refspec's force, source and place prefixes.
func glob(spec string) (force bool, from, to string, ok bool) {
	force = strings.HasPrefix(spec, "+")
	src, dst, colon := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
	if !colon || !strings.HasSuffix(src, "/*") || !strings.HasSuffix(dst, "/*") {
		return false, "", "", false
	}
	return force, strings.TrimSuffix(src, "*"), strings.TrimSuffix(dst, "*"), true
}

// reaches says whether one of r's refs reaches the commit id.
func (f *Fake) reaches(r *repository, id string) bool {
	for _, tip := range r.refs {
		if f.ancestors(tip)[id] {
			return true
		}
	}
	return false
}

// merge: `merge [-q] [--no-edit] [--ff-only | --no-ff] [-m <message>]...
// <revision>` and `merge --abort`. A revision HEAD has is "Already up to
// date."; one HEAD is an ancestor of is a fast-forward, unless --no-ff makes
// a merge commit; else both sides' changes since their merge base are merged,
// line by line where both changed a file, into a commit with both parents,
// its message -m's or git's ("Merge branch 'x'"). Changes that overlap or
// touch, or a change against a deletion, conflict: the merge fails with exit
// code 1, naming each path, its paths conflicted (diff --name-only
// --diff-filter=U) and the working tree unchanged until --abort. A merge that
// would overwrite a local change is refused, changing nothing.
func (f *Fake) merge(c call) (string, *refusal) {
	r, bad := f.find(c.dir)
	if bad != nil {
		return "", bad
	}
	ffOnly, noFF, abort := false, false, false
	var messages, revs []string
	for i := 0; i < len(c.args); i++ {
		switch a := c.args[i]; {
		case a == "-q" || a == "--quiet" || a == "--no-edit" || a == "--ff":
		case a == "--ff-only":
			ffOnly = true
		case a == "--no-ff":
			noFF = true
		case a == "--abort":
			abort = true
		case a == "-m" && i+1 < len(c.args):
			messages = append(messages, c.args[i+1])
			i++
		case strings.HasPrefix(a, "-"):
			return "", refuse(129, "fake git: merge has no %s", a)
		default:
			revs = append(revs, a)
		}
	}
	if abort {
		if len(r.conflicts) == 0 {
			return "", refuse(128, "fatal: There is no merge to abort (MERGE_HEAD missing).")
		}
		r.conflicts = nil
		return "", nil
	}
	if len(r.conflicts) > 0 {
		return "", refuse(128, "error: Merging is not possible because you have unmerged files.\n"+
			"hint: Fix them up in the work tree, and then use 'git add/rm <file>'\n"+
			"hint: as appropriate to mark resolution and make a commit.\nfatal: Exiting because of an unresolved conflict.")
	}
	if len(revs) != 1 {
		return "", refuse(129, "fake git: merge takes one revision")
	}
	theirs, ok := f.resolve(r, revs[0])
	if !ok {
		return "", refuse(1, "merge: %s - not something we can merge", revs[0])
	}
	ours := r.headCommit()
	if ours != "" && f.ancestors(ours)[theirs] {
		return "Already up to date.\n", nil
	}
	forward := ours == "" || f.ancestors(theirs)[ours]
	if ffOnly && !forward {
		return "", refuse(128, "fatal: Not possible to fast-forward, aborting.")
	}
	if forward && !noFF {
		if bad := f.placeFor(r, f.commits[theirs].tree, "merge"); bad != nil {
			return "", bad
		}
		if r.detached() {
			r.head = theirs
		} else {
			r.refs[r.head] = theirs
		}
		return "", nil
	}
	merged, conflicts := f.threeWay(f.mergeBase(ours, theirs), ours, theirs)
	if len(conflicts) > 0 {
		touched := map[string]string{}
		for name, data := range merged {
			touched[name] = data
		}
		for _, name := range conflicts {
			touched[name] = "\x00conflicted" // differs from every side: the merge would write it
		}
		if bad := f.check(r, touched, "merge"); bad != nil {
			return "", bad
		}
		r.conflicts = conflicts
		var lines []string
		for _, name := range conflicts {
			lines = append(lines, "CONFLICT (content): Merge conflict in "+name)
		}
		return "", refuse(1, "%s\nAutomatic merge failed; fix conflicts and then commit the result.", strings.Join(lines, "\n"))
	}
	if bad := f.check(r, merged, "merge"); bad != nil {
		return "", bad
	}
	message := strings.Join(messages, "\n\n")
	if message == "" {
		message = f.mergeMessage(r, revs[0])
	}
	if _, bad := f.make(c, r, merged, []string{ours, theirs}, message); bad != nil {
		return "", bad
	}
	if bad := f.placeFor(r, merged, "merge"); bad != nil {
		return "", bad
	}
	return "", nil
}

// mergeMessage answers git's message for a merge of rev: by what rev names,
// " into <branch>" where HEAD's branch is neither main nor master.
func (f *Fake) mergeMessage(r *repository, rev string) string {
	message := fmt.Sprintf("Merge commit '%s'", rev)
	switch {
	case hasRef(r, "refs/heads/"+rev) || strings.HasPrefix(rev, "refs/heads/") && hasRef(r, rev):
		message = fmt.Sprintf("Merge branch '%s'", short(rev))
	case hasRef(r, "refs/tags/"+rev) || strings.HasPrefix(rev, "refs/tags/") && hasRef(r, rev):
		message = fmt.Sprintf("Merge tag '%s'", short(rev))
	case hasRef(r, "refs/remotes/"+rev) || strings.HasPrefix(rev, "refs/remotes/") && hasRef(r, rev):
		message = fmt.Sprintf("Merge remote-tracking branch '%s'", short(rev))
	}
	if branch := strings.TrimPrefix(r.head, "refs/heads/"); !r.detached() && branch != "main" && branch != "master" {
		message += " into " + branch
	}
	return message
}

func hasRef(r *repository, name string) bool {
	_, ok := r.ref(name)
	return ok
}

// threeWay answers the files of a merge of ours and theirs from base ("" for
// none), and the paths that conflict, sorted.
func (f *Fake) threeWay(base, ours, theirs string) (map[string]string, []string) {
	var old map[string]string
	if base != "" {
		old = f.commits[base].tree
	}
	mine, other := f.commits[ours].tree, f.commits[theirs].tree
	paths := map[string]bool{}
	for _, tree := range []map[string]string{old, mine, other} {
		for name := range tree {
			paths[name] = true
		}
	}
	merged := map[string]string{}
	var conflicts []string
	for name := range paths {
		o, inOld := old[name]
		m, inMine := mine[name]
		t, inTheirs := other[name]
		switch {
		case inMine == inTheirs && m == t:
			if inMine {
				merged[name] = m
			}
		case inTheirs == inOld && t == o:
			if inMine {
				merged[name] = m
			}
		case inMine == inOld && m == o:
			if inTheirs {
				merged[name] = t
			}
		case inOld && inMine && inTheirs:
			if lines, ok := mergeLines(o, m, t); ok {
				merged[name] = lines
				continue
			}
			conflicts = append(conflicts, name)
		default: // added on both sides differently, or changed against a deletion
			conflicts = append(conflicts, name)
		}
	}
	sort.Strings(conflicts)
	return merged, conflicts
}

// mergeLines answers both sides' line changes to base in one file, false
// where they overlap or touch (git conflicts on adjacent changes too).
func mergeLines(base, mine, theirs string) (string, bool) {
	old := splitLines(base)
	type edit struct {
		start, end int
		lines      []string
	}
	var edits []edit
	for _, side := range []string{mine, theirs} {
		lines := splitLines(side)
		for _, ch := range changes(changedLines(old, lines)) {
			edits = append(edits, edit{ch.a0, ch.a1, lines[ch.b0:ch.b1]})
		}
	}
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].start != edits[j].start {
			return edits[i].start < edits[j].start
		}
		return edits[i].end < edits[j].end
	})
	var out strings.Builder
	at := 0
	for i, e := range edits {
		if i > 0 && e.start <= edits[i-1].end {
			return "", false
		}
		for _, line := range old[at:e.start] {
			out.WriteString(line)
		}
		for _, line := range e.lines {
			out.WriteString(line)
		}
		at = e.end
	}
	for _, line := range old[at:] {
		out.WriteString(line)
	}
	return out.String(), true
}

// push: `push [-q] [-u] [--force] [--force-with-lease=<ref>[:<commit>]]
// [--porcelain] <remote> <refspec>...`. A refspec [+]<src>[:<dst>] moves the
// remote's branch or tag dst (src's name where none is given; HEAD's branch
// for HEAD) to src's commit, :<dst> deletes it. A move that is no
// fast-forward, or of a tag that exists, needs --force, + or a lease; a
// deletion of what the remote lacks changes nothing and succeeds; a lease
// that does not hold (<ref>: with no commit, a ref that must not exist) is
// refused, as is the checked-out branch of a remote with a working tree and a
// push the remote's pre-receive hook declines (a state file's declining).
// Each refspec stands alone: those refused fail the push, exit code 1, the
// others are made. A branch pushed to a remote named by its config moves its
// remote-tracking ref; -u sets branch.<name>.remote and .merge.
func (f *Fake) push(c call) (string, *refusal) {
	r, bad := f.find(c.dir)
	if bad != nil {
		return "", bad
	}
	upstream, force, porcelain := false, false, false
	leases := map[string]*string{}
	var named []string
	for _, a := range c.args {
		switch {
		case a == "-q" || a == "--quiet":
		case a == "-u" || a == "--set-upstream":
			upstream = true
		case a == "-f" || a == "--force":
			force = true
		case a == "--porcelain":
			porcelain = true
		case strings.HasPrefix(a, "--force-with-lease="):
			ref, expect, has := strings.Cut(strings.TrimPrefix(a, "--force-with-lease="), ":")
			if !has {
				leases[ref] = nil
				continue
			}
			leases[ref] = &expect
		case strings.HasPrefix(a, "-"):
			return "", refuse(129, "fake git: push has no %s", a)
		default:
			named = append(named, a)
		}
	}
	if len(named) < 2 {
		return "", refuse(129, "fake git: push takes a remote and a refspec")
	}
	name, specs := named[0], named[1:]
	remote, bad := f.remoteRepository(r, name)
	if bad != nil {
		return "", bad
	}
	_, tracked := r.config["remote."+strings.ToLower(name)+".url"]
	var lines, rejected []string
	reject := func(spec, kind, why string) {
		rejected = append(rejected, fmt.Sprintf(" ! [%s] %s (%s)", kind, spec, why))
	}
	for _, spec := range specs {
		plus := strings.HasPrefix(spec, "+")
		src, dst, colon := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
		if !colon {
			dst = src
			if src == "HEAD" && !r.detached() {
				dst = r.head
			}
		}
		if !strings.HasPrefix(dst, "refs/") {
			kind := "refs/heads/"
			if !colon && hasRef(r, "refs/tags/"+src) && !hasRef(r, "refs/heads/"+src) {
				kind = "refs/tags/"
			}
			dst = kind + dst
		}
		old, exists := remote.refs[dst]
		if src == "" { // a deletion
			if !exists { // git warns, and succeeds
				continue
			}
			if why := f.leaseHolds(r, leases, name, dst, old, exists); why != "" {
				reject(spec, "rejected", why)
				continue
			}
			delete(remote.refs, dst)
			if tracked && strings.HasPrefix(dst, "refs/heads/") {
				delete(r.refs, "refs/remotes/"+name+"/"+short(dst))
			}
			lines = append(lines, fmt.Sprintf("-\t:%s\t[deleted]", dst))
			continue
		}
		id, ok := f.resolve(r, src)
		if !ok {
			return "", refuse(1, "error: src refspec %s does not match any\nerror: failed to push some refs to '%s'", src, name)
		}
		if exists && old == id {
			lines = append(lines, fmt.Sprintf("=\t%s:%s\t[up to date]", src, dst))
			continue
		}
		if why := f.leaseHolds(r, leases, name, dst, old, exists); why != "" {
			reject(spec, "rejected", why)
			continue
		}
		_, leased := leases[dst]
		forced := force || plus || leased
		switch {
		case f.declining[remote.root] != "":
			return "", refuse(1, "remote: %s\nTo %s\n ! [remote rejected] %s (pre-receive hook declined)\nerror: failed to push some refs to '%s'",
				f.declining[remote.root], name, spec, name)
		case !remote.bare && !remote.detached() && remote.head == dst:
			reject(spec, "remote rejected", "branch is currently checked out")
			continue
		case exists && strings.HasPrefix(dst, "refs/tags/") && !forced:
			reject(spec, "rejected", "already exists")
			continue
		case exists && !forced && !f.ancestors(id)[old]:
			reject(spec, "rejected", "non-fast-forward")
			continue
		}
		remote.refs[dst] = id
		if tracked && strings.HasPrefix(dst, "refs/heads/") {
			r.refs["refs/remotes/"+name+"/"+short(dst)] = id
		}
		if upstream && strings.HasPrefix(dst, "refs/heads/") {
			if branch := strings.TrimPrefix(src, "refs/heads/"); hasRef(r, "refs/heads/"+branch) || src == "HEAD" {
				if src == "HEAD" {
					branch = short(r.head)
				}
				r.config["branch."+strings.ToLower(branch)+".remote"] = name
				r.config["branch."+strings.ToLower(branch)+".merge"] = dst
			}
		}
		switch {
		case !exists:
			lines = append(lines, fmt.Sprintf("*\t%s:%s\t[new branch]", src, dst))
		case f.ancestors(id)[old]:
			lines = append(lines, fmt.Sprintf(" \t%s:%s\t%s..%s", src, dst, old[:7], id[:7]))
		default:
			lines = append(lines, fmt.Sprintf("+\t%s:%s\t%s...%s (forced update)", src, dst, old[:7], id[:7]))
		}
	}
	if len(rejected) > 0 {
		return "", refuse(1, "To %s\n%s\nerror: failed to push some refs to '%s'", name, strings.Join(rejected, "\n"), name)
	}
	if !porcelain {
		return "", nil
	}
	return "To " + name + "\n" + strings.Join(lines, "\n") + "\nDone\n", nil
}

// leaseHolds answers why a lease on dst does not hold, "" where it holds or
// none is taken: the remote's ref must be the commit the lease names, absent
// for an empty one, or, for a lease without one, where the remote-tracking
// ref says it is.
func (f *Fake) leaseHolds(r *repository, leases map[string]*string, name, dst, old string, exists bool) string {
	expect, leased := leases[dst]
	if !leased {
		expect, leased = leases[short(dst)]
	}
	if !leased {
		return ""
	}
	want, wanted := "", false
	switch {
	case expect == nil:
		want, wanted = r.ref("refs/remotes/" + name + "/" + short(dst))
	case *expect != "":
		id, ok := f.resolve(r, *expect)
		if !ok {
			return "stale info"
		}
		want, wanted = id, true
	}
	if wanted != exists || want != old {
		return "stale info"
	}
	return ""
}
