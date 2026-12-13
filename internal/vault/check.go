package vault

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// movedRemote finds Git's notice that the remote project was renamed, which
// GitLab prints on every fetch until the remote is updated.
var movedRemote = regexp.MustCompile(`git remote set-url origin (\S+)`)

// A Check is one line of a setup report: a status (ready, attention,
// unverified or optional), what was checked, and what was found or what to do
// next.
type Check struct {
	Status, Name, Detail string
}

func (c Check) String() string {
	return c.Status + "\t" + c.Name + "\t" + c.Detail
}

// CheckSetup checks that the clone is ready to edit and share, for a vault's
// setup skill. It changes nothing except fetching, and the remote's URL when
// the remote says the project has moved.
func (v *Vault) CheckSetup() []Check {
	root := v.Root
	var checks []Check
	say := func(status, name, format string, args ...any) {
		checks = append(checks, Check{status, name, fmt.Sprintf(format, args...)})
	}
	config := func(key string) string {
		val, _ := git(root, "config", key)
		return strings.TrimSpace(val)
	}

	name, email := config("user.name"), config("user.email")
	if name != "" && email != "" {
		say("ready", "identity", "commits are signed %s <%s>", name, email)
	} else {
		say("attention", "identity", "Git doesn't know your name and email; set user.name and user.email")
	}

	branch, err := git(root, "symbolic-ref", "-q", "--short", "HEAD")
	if branch = strings.TrimSpace(branch); err != nil {
		branch = "no branch"
	}
	if branch == "main" {
		say("ready", "branch", "main")
	} else {
		say("attention", "branch", "on %s, not main; switch to main", branch)
	}

	url := config("remote.origin.url")
	if url == "" {
		say("attention", "remote", "no origin remote")
	} else {
		say("ready", "remote", "%s", url)
	}

	upstream, _ := git(root, "rev-parse", "-q", "--abbrev-ref", "@{upstream}")
	tracking := strings.TrimSpace(upstream) == "origin/main"
	if tracking {
		say("ready", "upstream", "origin/main")
	} else {
		fix := "switch to main and set its upstream"
		if branch == "main" {
			fix = byFix
		}
		say("attention", "upstream", "main doesn't track origin/main; %s", fix)
	}

	switch state := unfinished(root); state {
	case "":
		say("ready", "unfinished work", "no interrupted rebase or conflict")
	default:
		say("attention", "unfinished work", "%s", state)
	}

	status, _ := git(root, "status", "--porcelain")
	if n := strings.Count(status, "\n"); n == 0 {
		say("ready", "local changes", "none")
	} else {
		say("ready", "local changes", "%s changed and not yet shared", count(n, "file"))
	}

	moved, fetchErr := fetch(root)
	if moved != "" {
		say("ready", "remote moved", "the project moved, so origin now points to %s", moved)
	}
	switch {
	case url == "":
	case fetchErr == nil:
		say("ready", "project access", "fetched from %s", v.Config.RemoteName)
	case strings.Contains(fetchErr.Error(), "not found") || strings.Contains(fetchErr.Error(), "not have permission") ||
		strings.Contains(fetchErr.Error(), "could not be found"):
		say("attention", "project access", "%s doesn't let you read the project; check the remote, or ask %s to add you", v.Config.RemoteName, v.Config.Contact)
	default:
		say("unverified", "project access", "couldn't fetch: %s", lastLine(fetchErr.Error()))
	}

	if tracking {
		ahead, behind := revCount(root, "origin/main..HEAD"), revCount(root, "HEAD..origin/main")
		status, note := "ready", ""
		if fetchErr != nil {
			status, note = "unverified", " (as of the last fetch; couldn't fetch now)"
		}
		if ahead == 0 && behind == 0 {
			say(status, "in step", "up to date with %s%s", v.Config.RemoteName, note)
		} else {
			say(status, "in step", "%s of yours not yet shared, %s from colleagues not yet incorporated%s",
				count(ahead, "commit"), count(behind, "commit"), note)
		}
	}

	if hooks := v.Config.Hooks; hooks != "" {
		if config("core.hooksPath") == hooks {
			say("ready", "guards", "commit and push guards are on")
		} else {
			say("attention", "guards", "the commit and push guards are off; %s", byFix)
		}
	}

	if home, err := os.UserHomeDir(); err == nil {
		status, detail := placement(root, filepath.Join(home, "vaults", "wiz-"+v.Name()))
		say(status, "location", "%s", detail)
	}

	// Some paths can exceed Windows' 260-character limit, which Git gets
	// past only with core.longpaths; turning the limit off for the machine
	// needs admin.
	if runtime.GOOS == "windows" {
		if config("core.longpaths") == "true" {
			say("ready", "long paths", "Git can write long file names")
		} else {
			say("attention", "long paths", "Git can't write long file names on Windows; %s", byFix)
		}
	}
	return checks
}

// placement checks a clone at root against want, where wiz keeps a vault:
// ~/vaults/wiz-<name>, the same on every computer, and outside OneDrive, whose
// syncing fights Git's. Moving a clone is left to a person, since a session
// may be working in it.
func placement(root, want string) (status, detail string) {
	if samePath(root, want) {
		return "ready", root
	}
	move := fmt.Sprintf("move it there when no session is working in it, then register it there with wiz vaults -add %s", want)
	if inOneDrive(root) {
		return "attention", fmt.Sprintf("kept inside OneDrive at %s, whose syncing fights Git's, rather than at %s; %s", root, want, move)
	}
	return "attention", fmt.Sprintf("kept at %s rather than %s, where every computer keeps it; %s", root, want, move)
}

func inOneDrive(p string) bool {
	for part := range strings.SplitSeq(filepath.ToSlash(p), "/") {
		if strings.HasPrefix(strings.ToLower(part), "onedrive") {
			return true
		}
	}
	return false
}

// samePath compares two folders as the file system would: through symlinks,
// and ignoring case where macOS and Windows do.
func samePath(a, b string) bool {
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	a, b = resolve(a), resolve(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// byFix is what a check says where FixSetup can make its change.
const byFix = "wiz check -fix sets it"

// FixSetup makes the setup changes that need no choosing and can't lose
// work: it turns on the commit and push guards, has main track origin/main
// where the clone is on main and has fetched it, and lets Git write long file
// names on Windows.
func (v *Vault) FixSetup() error {
	root := v.Root
	if v.Config.Hooks != "" {
		if _, err := git(root, "config", "core.hooksPath", v.Config.Hooks); err != nil {
			return err
		}
	}
	branch, _ := git(root, "symbolic-ref", "-q", "--short", "HEAD")
	if _, err := git(root, "rev-parse", "-q", "--verify", "refs/remotes/origin/main"); err == nil && strings.TrimSpace(branch) == "main" {
		if _, err := git(root, "branch", "-q", "--set-upstream-to=origin/main", "main"); err != nil {
			return err
		}
	}
	if runtime.GOOS == "windows" {
		if _, err := git(root, "config", "core.longpaths", "true"); err != nil {
			return err
		}
	}
	return nil
}

// fetch fetches origin, following the remote to its new URL when the server
// says the project has moved, and returns that URL.
func fetch(root string) (moved string, err error) {
	cmd, cancel := command("git", "-C", root, "fetch", "-q", "origin")
	defer cancel()
	cmd.Env = append(append(os.Environ(), "LC_ALL=C"), sshEnv(root)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git fetch: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if m := movedRemote.FindStringSubmatch(stderr.String()); m != nil {
		if _, err := git(root, "remote", "set-url", "origin", m[1]); err != nil {
			return "", err
		}
		return m[1], nil
	}
	return "", nil
}

// CloneState describes, from the last fetch, what this clone has that isn't
// shared and what colleagues have shared that it hasn't got, for the startup
// brief. It changes nothing.
func (v *Vault) CloneState() string {
	root := v.Root
	var b strings.Builder
	if state := unfinished(root); state != "" {
		b.WriteString("- " + state + "; run git status and ask the vault admin for help\n")
	}
	status, _ := git(root, "status", "--porcelain", "--untracked-files=all")
	if lines := strings.Split(strings.TrimRight(status, "\n"), "\n"); status != "" {
		fmt.Fprintf(&b, "- %s changed and not yet shared:", count(len(lines), "file"))
		for i, l := range lines {
			if i == stateFiles {
				fmt.Fprintf(&b, " and %d more", len(lines)-stateFiles)
				break
			}
			b.WriteString(" " + strings.TrimSpace(l[min(3, len(l)):]))
		}
		b.WriteString("\n")
	}
	if ahead := revCount(root, "@{upstream}..HEAD"); ahead > 0 {
		fmt.Fprintf(&b, "- %s not yet shared; sharing anything also shares these, so mention them first\n", count(ahead, "commit"))
	}
	if behind := revCount(root, "HEAD..@{upstream}"); behind > 0 {
		fmt.Fprintf(&b, "- %s from colleagues not yet incorporated\n", count(behind, "commit"))
	}
	if b.Len() == 0 {
		return "- up to date with " + v.Config.RemoteName + " as of the last fetch, with nothing waiting to share\n"
	}
	return b.String()
}

// stateFiles is the most changed files CloneState names.
const stateFiles = 20

// unfinished describes an interrupted rebase, merge or conflict, or returns "".
func unfinished(root string) string {
	gitDir, err := git(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return ""
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(strings.TrimSpace(gitDir), name))
		return err == nil
	}
	conflicts, _ := git(root, "diff", "--name-only", "--diff-filter=U")
	switch {
	case exists("rebase-merge") || exists("rebase-apply"):
		return "a rebase was interrupted; finish or abort it before anything else"
	case exists("MERGE_HEAD"):
		return "a merge was interrupted; abort it and rebase instead"
	case strings.TrimSpace(conflicts) != "":
		return "some files have unresolved conflicts"
	}
	return ""
}

// sshEnv makes Git's SSH fail rather than prompt, since unattended commands have
// no terminal, using the clone's own core.sshCommand where it has one
// (an automation clone's deploy key).
func sshEnv(root string) []string {
	ssh, _ := git(root, "config", "core.sshCommand")
	if ssh = strings.TrimSpace(ssh); ssh == "" {
		ssh = "ssh"
	}
	return []string{"GIT_SSH_COMMAND=" + ssh + " -o BatchMode=yes -o ConnectTimeout=15", "GIT_TERMINAL_PROMPT=0"}
}

func revCount(root, revisions string) int {
	out, err := git(root, "rev-list", "--count", revisions)
	if err != nil {
		return 0
	}
	var n int
	_, _ = fmt.Sscan(out, &n)
	return n
}

// count(3, "file") is "3 files"; count(1, "file") is "1 file".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
