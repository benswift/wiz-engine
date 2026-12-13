package vault

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The status lines that end every editing request (see a vault's AGENTS.md),
// and the start of the one for when there was nothing to share; and the ones
// that end GetLatest.
const (
	Shared   = "Shared successfully"
	Local    = "Saved locally; not shared"
	Blocked  = "Sharing blocked: "
	UpToDate = "Nothing to share; up to date with "
	Latest   = "Has the latest from "
	Stale    = "Not updated; this is the copy from the last update"
)

const (
	pushAttempts = 3  // fetch, rebase and push again when a colleague pushes first
	diffLines    = 60 // the most lines of each side of a clash to show
)

// SyncState is the machine-readable outcome of a sync.
type SyncState string

// States reported by wiz sync -json.
const (
	SyncShared   SyncState = "shared"
	SyncLocal    SyncState = "local"
	SyncStale    SyncState = "stale"
	SyncUpToDate SyncState = "up_to_date"
	SyncLatest   SyncState = "latest"
	SyncBlocked  SyncState = "blocked"
)

// A SyncResult is what wiz sync did: lines describing it, then the status
// line.
type SyncResult struct {
	Lines  []string
	State  SyncState
	detail string
}

func (r *SyncResult) say(format string, args ...any) {
	r.Lines = append(r.Lines, fmt.Sprintf(format, args...))
}

func (r *SyncResult) String() string {
	return strings.Join(append(r.Lines, r.Status()), "\n") + "\n"
}

// Status renders the state for people. Programs use State directly.
func (r *SyncResult) Status() string {
	switch r.State {
	case SyncShared:
		return Shared
	case SyncLocal:
		return Local
	case SyncUpToDate:
		return UpToDate + r.detail
	case SyncLatest:
		return Latest + r.detail
	case SyncStale:
		return Stale
	default:
		return Blocked + r.detail
	}
}

// OK reports whether the clone is up to date with its remote.
func (r *SyncResult) OK() bool {
	return r.State == SyncShared || r.State == SyncUpToDate || r.State == SyncLatest
}

// Sync shares changes: it commits paths with message (when paths are given)
// after the commit guard and a check that no path gains a problem, gets colleagues' commits by rebasing onto
// origin/main, checks what would be pushed with the push guard, and pushes
// main, unless local is set. It never force-pushes or discards anything. On a
// rebase conflict it describes both sides, aborts the rebase and stops, so no
// file is left with conflict markers; with resolve it leaves the rebase
// stopped instead, for the clashing files to be edited, and the next Sync
// continues it once their markers are gone.
//
// In a vault whose sync policy is deferred, a Sync naming no paths commits
// every changed file that validates, and lists those that don't.
func (v *Vault) Sync(message string, local, resolve bool, paths []string) (*SyncResult, error) {
	return v.SyncAt(message, local, resolve, paths, time.Now())
}

// SyncAt is Sync with today as the date against which deferred changes are
// validated.
func (v *Vault) SyncAt(message string, local, resolve bool, paths []string, today time.Time) (*SyncResult, error) {
	return v.sync(message, local, resolve, paths, today, true)
}

// sync is SyncAt, checking the named paths only when check is set: a write
// through wiz has checked its own already.
func (v *Vault) sync(message string, local, resolve bool, paths []string, today time.Time, check bool) (*SyncResult, error) {
	unlock, err := v.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	root := v.Root
	r := &SyncResult{}
	if rebasing(root) {
		if len(paths) > 0 {
			r.State, r.detail = SyncBlocked, "finish resolving the clash before sharing more files"
			return r, nil
		}
		if blocked, err := continueRebase(root, r); err != nil || blocked {
			return r, err
		}
	}
	if reason := notReady(root); reason != "" {
		r.State, r.detail = SyncBlocked, reason
		return r, nil
	}

	if len(paths) == 0 && v.Config.Sync.Commit == "deferred" {
		var err error
		if paths, err = v.validChanges(r, today); err != nil {
			return nil, err
		}
		if message == "" {
			message = "sync: " + count(len(paths), "changed file")
		}
	}
	if len(paths) > 0 {
		if strings.TrimSpace(message) == "" {
			return nil, errors.New("give a commit message with -m")
		}
		var err error
		if paths, err = withMoveSources(root, paths); err != nil {
			return nil, err
		}
		spec := append([]string{"--"}, paths...)
		// git add rejects a path whose deletion is already staged (as git mv
		// and git rm leave it), so only the commit names those.
		out, err := git(root, append([]string{"--literal-pathspecs", "diff", "--cached", "--name-only", "--no-renames",
			"--diff-filter=D", "-z"}, spec...)...)
		if err != nil {
			return nil, err
		}
		staged := splitPaths(out)
		// Nor does it take a path in neither the folder nor the index, such
		// as a file whose removal is already committed; it has nothing to add.
		out, err = git(root, append([]string{"--literal-pathspecs", "ls-files", "-z"}, spec...)...)
		if err != nil {
			return nil, err
		}
		tracked := splitPaths(out)
		var toAdd []string
		for _, p := range paths {
			c := filepath.ToSlash(filepath.Clean(p))
			if slices.Contains(staged, c) {
				continue
			}
			if _, err := os.Lstat(v.Abs(c)); errors.Is(err, fs.ErrNotExist) && !slices.Contains(tracked, c) {
				continue
			}
			toAdd = append(toAdd, p)
		}
		if len(toAdd) > 0 { // with no paths, git add -A would stage everything
			if _, err := git(root, append([]string{"--literal-pathspecs", "add", "-A", "--"}, toAdd...)...); err != nil {
				return nil, err
			}
		}
		if _, err := git(root, append([]string{"--literal-pathspecs", "diff", "--cached", "--quiet"}, spec...)...); err == nil {
			r.say("no changes to commit in %s", strings.Join(paths, ", "))
		} else {
			problems, err := v.CheckStaged(paths...)
			if err != nil {
				return nil, err
			}
			if check {
				added, err := v.addedProblems(paths, today)
				if err != nil {
					return nil, err
				}
				problems = append(problems, added...)
			}
			if len(problems) > 0 {
				for _, p := range problems {
					r.say("- %s %s", p.Path, p.Message)
				}
				r.State, r.detail = SyncBlocked, "the commit guard refused these changes; nothing was committed"
				return r, nil
			}
			if _, err := git(root, append([]string{"--literal-pathspecs", "commit", "-q", "-m", message}, spec...)...); err != nil {
				r.say("%s", err)
				r.State, r.detail = SyncBlocked, "Git refused the commit"
				return r, nil //nolint:nilerr // the refusal is the result, not a failure of wiz
			}
			hash, _ := git(root, "rev-parse", "--short", "HEAD")
			r.say("committed %s: %s", strings.TrimSpace(hash), message)
		}
	}
	if local {
		r.State = SyncLocal
		return r, nil
	}

	for range pushAttempts {
		moved, err := fetch(root)
		if err != nil {
			r.say("couldn't reach %s: %s", v.Config.RemoteName, lastLine(err.Error()))
			r.State = SyncLocal
			return r, nil
		}
		if moved != "" {
			r.say("the project moved, so origin now points to %s", moved)
		}
		if !hasMain(root, r) {
			return r, nil
		}
		if revCount(root, "HEAD..origin/main") > 0 {
			if blocked, err := rebase(root, r, resolve); err != nil || blocked {
				return r, err
			}
		}
		ahead := revCount(root, "origin/main..HEAD")
		if ahead == 0 {
			r.State, r.detail = SyncUpToDate, v.Config.RemoteName
			return r, nil
		}
		problems, err := v.CheckOutgoing([]RefUpdate{{Local: revParse(root, "HEAD"), Remote: revParse(root, "origin/main")}})
		if err != nil {
			return nil, err
		}
		if len(problems) > 0 {
			for _, p := range problems {
				r.say("- %s %s", p.Path, p.Message)
			}
			r.State, r.detail = SyncBlocked, "the push guard refused these commits; fix them and share again"
			return r, nil
		}
		log, _ := git(root, "log", "--format=  %h %an: %s", "origin/main..HEAD")
		_, err = gitEnv(root, sshEnv(root), "push", "-q", "origin", "HEAD:main")
		if err == nil {
			r.say("pushed %s:\n%s", count(ahead, "commit"), strings.TrimRight(log, "\n"))
			r.State = SyncShared
			return r, nil
		}
		if !strings.Contains(err.Error(), "fetch first") && !strings.Contains(err.Error(), "non-fast-forward") {
			r.say("the push failed: %s", lastLine(err.Error()))
			r.State = SyncLocal
			return r, nil
		}
		// A colleague pushed in the meantime: get their commits and try again.
	}
	r.say("colleagues kept pushing while this tried to share")
	r.State = SyncLocal
	return r, nil
}

// addedProblems returns the problems the named paths now have that their
// committed versions didn't, so a file edited outside wiz is held to what a
// write through wiz would be: one that already had a problem may still be
// committed, but not one that gains a link to nothing.
func (v *Vault) addedProblems(paths []string, today time.Time) ([]Problem, error) {
	all, err := files(v.Root)
	if err != nil {
		return nil, err
	}
	var present, committed []string
	head := map[string][]byte{}
	for _, p := range paths {
		c := filepath.ToSlash(filepath.Clean(p))
		if _, err := os.Lstat(v.Abs(c)); err != nil {
			continue // removed: nothing of it to check
		}
		present = append(present, c)
		if data, err := git(v.Root, "--literal-pathspecs", "show", "HEAD:"+c); err == nil {
			head[c] = []byte(data)
			committed = append(committed, c)
		}
	}
	if len(present) == 0 {
		return nil, nil
	}
	after, err := v.validatePaths(all, present, nil, today)
	if err != nil {
		return nil, err
	}
	var before []Problem
	if len(committed) > 0 {
		if before, err = v.validatePaths(all, committed, head, today); err != nil {
			return nil, err
		}
	}
	var added []Problem
	for _, a := range after {
		if !slices.Contains(before, a) {
			added = append(added, a)
		}
	}
	return added, nil
}

// GetLatest gets colleagues' commits as Sync does, by rebasing onto
// origin/main and carrying uncommitted changes across, but commits and shares
// nothing. On a clash it aborts the rebase and stops, as Sync does.
func (v *Vault) GetLatest() (*SyncResult, error) {
	unlock, err := v.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	root := v.Root
	r := &SyncResult{}
	if reason := notReady(root); reason != "" {
		r.State, r.detail = SyncBlocked, reason
		return r, nil
	}
	moved, err := fetch(root)
	if err != nil {
		r.say("couldn't reach %s: %s", v.Config.RemoteName, lastLine(err.Error()))
		r.State = SyncStale
		return r, nil
	}
	if moved != "" {
		r.say("the project moved, so origin now points to %s", moved)
	}
	if !hasMain(root, r) {
		return r, nil
	}
	if revCount(root, "HEAD..origin/main") > 0 {
		if blocked, err := rebase(root, r, false); err != nil || blocked {
			return r, err
		}
	}
	r.State, r.detail = SyncLatest, v.Config.RemoteName
	return r, nil
}

// uncommittedAndIncoming lists the tracked files with uncommitted changes that
// origin/main has also changed since this clone last had its commits.
func uncommittedAndIncoming(root string) ([]string, error) {
	out, err := git(root, "diff", "--name-only", "--no-renames", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	dirty := splitPaths(out)
	if len(dirty) == 0 {
		return nil, nil
	}
	out, err = git(root, "diff", "--name-only", "--no-renames", "-z", "HEAD...origin/main")
	if err != nil {
		return nil, err
	}
	incoming := splitPaths(out)
	var both []string
	for _, p := range dirty {
		if slices.Contains(incoming, p) {
			both = append(both, p)
		}
	}
	return both, nil
}

// notReady says why the clone can't get or share changes: it isn't on main, or
// has an interrupted rebase or merge; or returns "".
func notReady(root string) string {
	if branch, _ := git(root, "symbolic-ref", "-q", "--short", "HEAD"); strings.TrimSpace(branch) != "main" {
		return "this clone isn't on main; run git status and ask the vault admin for help"
	}
	return unfinished(root)
}

// rebase puts local commits on top of origin/main, carrying uncommitted
// changes across. On a conflict it describes both sides of each clashing file
// and reports blocked, aborting the rebase unless resolve is set.
func rebase(root string, r *SyncResult, resolve bool) (blocked bool, err error) {
	// Git carries uncommitted changes across a rebase by stashing them, and
	// when one no longer applies it leaves conflict markers in the file and
	// still reports success. So a file changed both here, uncommitted, and by
	// a colleague stops the rebase before it starts: once committed, the clash
	// is one the rebase reports.
	both, err := uncommittedAndIncoming(root)
	if err != nil {
		return true, err
	}
	if len(both) > 0 {
		for _, p := range both {
			r.say("- %s", p)
		}
		r.say("Next: commit these with wiz sync -m <message> <files>, then run wiz sync again; any clash is then shown side by side.")
		r.State, r.detail = SyncBlocked, "these files have changes here that aren't committed, and a colleague has changed them too; nothing was changed"
		return true, nil
	}
	mine := revParse(root, "HEAD")
	if _, err := git(root, "rebase", "-q", "--autostash", "origin/main"); err == nil {
		r.say("incorporated %s from colleagues", count(revCount(root, mine+"..origin/main"), "commit"))
		return false, nil
	}
	conflicts := describeClash(root, r)
	switch {
	case resolve && conflicts:
		r.State, r.detail = SyncBlocked, "resolving a clash: these files now hold both sides between conflict markers; "+
			"write the agreed content into each, with no markers, then run wiz sync again"
		return true, nil
	case unfinished(root) != "":
		if _, err := git(root, "rebase", "--abort"); err != nil {
			return true, fmt.Errorf("couldn't undo the interrupted rebase; run git status and ask the vault admin for help: %w", err)
		}
	}
	if conflicts {
		r.say("Next: show the user both sides in plain words and agree what each file should say; then run wiz sync -resolve, " +
			"write the agreed content into each clashing file with no conflict markers, and run wiz sync again.")
		r.State, r.detail = SyncBlocked, "your changes clash with a colleague's; nothing was lost, and nothing has conflict markers"
	} else {
		r.State, r.detail = SyncBlocked, "getting colleagues' changes failed partway; nothing was lost, and run git status and ask the vault admin for help"
	}
	return true, nil
}

// continueRebase finishes a rebase stopped for resolving a clash, once the
// clashing files have no conflict markers left.
func continueRebase(root string, r *SyncResult) (blocked bool, err error) {
	out, _ := git(root, "diff", "--name-only", "--diff-filter=U", "-z")
	files := splitPaths(out)
	for _, f := range files {
		if data, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(f))); markerLine.Match(data) {
			r.say("- %s still has conflict markers", f)
			blocked = true
		}
	}
	if blocked {
		r.State, r.detail = SyncBlocked, "resolving a clash: write the agreed content into each file, with no markers, then run wiz sync again"
		return true, nil
	}
	if len(files) > 0 {
		if _, err := git(root, append([]string{"--literal-pathspecs", "add", "--"}, files...)...); err != nil {
			return true, err
		}
	}
	if _, err := gitEnv(root, []string{"GIT_EDITOR=true"}, "rebase", "--continue"); err == nil {
		r.say("resolved the clash")
		return false, nil
	}
	if !describeClash(root, r) {
		return true, errors.New("couldn't continue the rebase; run git status and ask the vault admin for help")
	}
	r.State, r.detail = SyncBlocked, "resolving a clash: a later commit clashes too; write the agreed content into each file, then run wiz sync again"
	return true, nil
}

// describeClash says how each side of a stopped rebase changed each clashing
// file, and whether there were any.
func describeClash(root string, r *SyncResult) bool {
	out, _ := git(root, "diff", "--name-only", "--diff-filter=U", "-z")
	files := splitPaths(out)
	theirs := revParse(root, "origin/main")
	mine := revParse(root, "REBASE_HEAD")
	base, _ := git(root, "merge-base", mine, theirs)
	base = strings.TrimSpace(base)
	for _, f := range files {
		who, _ := git(root, "log", "--format=%an on %ad: %s", "--date=short", base+".."+theirs, "--", f)
		r.say("## %s clashes", f)
		r.say("Colleagues' side, from:\n%s", strings.TrimRight(who, "\n"))
		r.say("%s", sideDiff(root, base, theirs, f))
		r.say("Your side:")
		r.say("%s", sideDiff(root, base, mine, f))
	}
	return len(files) > 0
}

// rebasing reports whether a rebase is stopped partway.
func rebasing(root string) bool {
	gitDir, err := git(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false
	}
	for _, d := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(strings.TrimSpace(gitDir), d)); err == nil {
			return true
		}
	}
	return false
}

// sideDiff shows how one side changed file f since base, cut short if long.
func sideDiff(root, base, side, f string) string {
	diff, _ := git(root, "diff", "--no-color", "--no-ext-diff", base, side, "--", f)
	lines := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	if len(lines) > diffLines {
		lines = append(lines[:diffLines], fmt.Sprintf("… %d more lines", len(lines)-diffLines))
	}
	return "```diff\n" + strings.Join(lines, "\n") + "\n```"
}

// hasMain reports whether origin has a main branch to compare with. Without
// one nothing can be counted as ahead or behind, which would read as up to
// date, so it blocks r instead.
func hasMain(root string, r *SyncResult) bool {
	if _, err := git(root, "rev-parse", "--verify", "--quiet", "origin/main"); err == nil {
		return true
	}
	r.State, r.detail = SyncBlocked, "origin has no main branch, so nothing here is shared with it"
	r.say("Next: if the project is new and empty, publish this copy with git push -u origin main; otherwise check that origin is the right project.")
	return false
}

func revParse(root, rev string) string {
	out, _ := git(root, "rev-parse", rev)
	return strings.TrimSpace(out)
}

// validChanges returns the changed and new files that commit cleanly: those
// the validator reports nothing about, and, for a new file, one a type or an
// asset rule claims. It lists the others in r. A stray new file (a build
// output, a copy left behind by a move) is never swept into a commit; name it
// to wiz sync if it belongs.
func (v *Vault) validChanges(r *SyncResult, today time.Time) ([]string, error) {
	dirty, err := v.Dirty()
	if err != nil || len(dirty) == 0 {
		return nil, err
	}
	changed := slices.Sorted(maps.Keys(dirty))
	problems, err := v.Validate(today)
	if err != nil {
		return nil, err
	}
	bad := map[string]bool{}
	for _, p := range problems {
		bad[p.Path] = true
	}
	untracked, err := git(v.Root, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	isNew := map[string]bool{}
	for _, p := range splitPaths(untracked) {
		isNew[p] = true
	}
	var good []string
	for _, p := range changed {
		if _, asset := v.asset(p); isNew[p] && v.typeFor(p) == nil && !asset {
			r.say("- %s is new and nothing in %s claims it, so it stays uncommitted; name it to wiz sync if it belongs", p, ConfigFile)
			continue
		}
		if bad[p] {
			r.say("- %s has problems, so it stays uncommitted; wiz validate %s says what", p, v.Name())
			continue
		}
		good = append(good, p)
	}
	return good, nil
}

// withMoveSources adds the old path of each staged move whose new path is
// named (wiz rename stages one in a vault that defers commits), so the commit
// holds the move rather than a copy, and leaves no removal staged behind it.
func withMoveSources(root string, paths []string) ([]string, error) {
	out, err := git(root, "diff", "--cached", "--name-status", "--find-renames", "-z")
	if err != nil {
		return nil, err
	}
	named := map[string]bool{}
	for _, p := range paths {
		named[filepath.ToSlash(filepath.Clean(p))] = true
	}
	fields := splitPaths(out)
	for i := 0; i < len(fields); {
		if !strings.HasPrefix(fields[i], "R") || i+2 >= len(fields) {
			i += 2
			continue
		}
		from, to := fields[i+1], fields[i+2]
		if named[to] && !named[from] {
			paths = append(paths, from)
			named[from] = true
		}
		i += 3
	}
	return paths, nil
}
