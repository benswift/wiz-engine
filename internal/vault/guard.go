package vault

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// zeroSHA is how a pre-push hook names a ref that doesn't exist on one side.
const zeroSHA = "0000000000000000000000000000000000000000"

// diffFlags make a diff addedMarkers can read, whatever the user's settings:
// plain, with only changed lines, and with the a/ and b/ prefixes it strips.
var diffFlags = []string{"--no-color", "--no-ext-diff", "-U0", "--src-prefix=a/", "--dst-prefix=b/"}

// A RefUpdate is one ref a push would change: the commit it would point to
// locally and the commit the remote has now, either being zeroSHA when absent.
type RefUpdate struct {
	Local, Remote string
}

// CheckStaged reports staged changes, only to paths when any are given, that
// add Git conflict markers or touch a path the author's role doesn't allow.
// Roles come from the identities file as of HEAD, so a commit can't grant
// its own author a role.
func (v *Vault) CheckStaged(paths ...string) ([]Problem, error) {
	root := v.Root
	roles, err := v.authorRoles()
	if err != nil {
		return nil, err
	}

	spec := append([]string{"--"}, paths...)
	names, err := git(root, append([]string{"--literal-pathspecs", "diff", "--cached", "--name-only", "--no-renames", "-z"}, spec...)...)
	if err != nil {
		return nil, err
	}
	var problems []Problem
	for _, p := range splitPaths(names) {
		switch need := v.roleLacked(p, roles); need {
		case "":
		case "automation":
			problems = append(problems, Problem{Path: p, Message: "is written only by automation; undo this change to it"})
		default:
			problems = append(problems, Problem{Path: p, Message: fmt.Sprintf("can only be changed by an admin (%s); undo this change, or ask %s to make it", v.Config.Contact, v.Config.Contact)})
		}
	}
	diff, err := git(root, slices.Concat([]string{"--literal-pathspecs", "diff", "--cached"}, diffFlags, spec)...)
	if err != nil {
		return nil, err
	}
	for _, m := range addedMarkers(diff) {
		problems = append(problems, Problem{Path: m.path, Message: "contains Git conflict markers (lines starting <<<<<<<, ||||||| or >>>>>>>) from a clash between two people's edits; keep the right content from both sides, remove the markers, and stage it again"})
	}
	return problems, nil
}

// authorRoles gives the roles of whoever Git would record as a commit's
// author now, from the identities file as of HEAD; it fails when Git has no
// author to record.
func (v *Vault) authorRoles() (map[string]bool, error) {
	ident, err := git(v.Root, "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return nil, err
	}
	_, email, _ := strings.Cut(ident, "<")
	email, _, _ = strings.Cut(email, ">")
	file := v.Config.Identities
	if file == "" {
		return nil, nil
	}
	text, err := git(v.Root, "show", "HEAD:"+file)
	if err != nil {
		text, _ = git(v.Root, "show", ":"+file)
	}
	return roleSet(text, email), nil
}

// roleLacked names the role a change to p needs that roles doesn't hold, or
// "" when the change is allowed. A vault with no identities file is one
// person's, who may change anything.
func (v *Vault) roleLacked(p string, roles map[string]bool) string {
	need := v.requiredRole(p)
	if need == "" || roles[need] || v.Config.Identities == "" {
		return ""
	}
	return need
}

// mayCommit says why a write to paths would be left uncommitted where the
// vault commits on write, so that it is refused before anything is written:
// the clone isn't ready to commit, Git has no author, or the author's role
// doesn't allow a path. The commit guard checks the same after the write.
func (v *Vault) mayCommit(paths []string) error {
	if !v.commitsOnWrite() {
		return nil
	}
	if reason := notReady(v.Root); reason != "" {
		return fmt.Errorf("nothing was written to the %s vault: %s", v.Name(), reason)
	}
	roles, err := v.authorRoles()
	if err != nil {
		return fmt.Errorf("nothing was written to the %s vault, because Git has no name and email to commit as: %w", v.Name(), err)
	}
	var refused []string
	for _, p := range paths {
		switch v.roleLacked(p, roles) {
		case "":
		case "automation":
			refused = append(refused, p+" is written only by automation")
		default:
			refused = append(refused, fmt.Sprintf("%s can only be changed by an admin (%s); ask %s to make this change", p, v.Config.Contact, v.Config.Contact))
		}
	}
	if len(refused) > 0 {
		return fmt.Errorf("nothing was written to the %s vault:\n- %s", v.Name(), strings.Join(refused, "\n- "))
	}
	return nil
}

// CheckOutgoing reports what a push of updates would publish that adds Git
// conflict markers or changes a path its author's role doesn't allow, however
// the commits were made (including by a tool that commits a conflicted file
// as it stands). A ref the remote already has is checked on its net change,
// so a later fix clears an earlier commit with markers.
func (v *Vault) CheckOutgoing(updates []RefUpdate) ([]Problem, error) {
	root := v.Root
	var problems []Problem
	for _, u := range updates {
		if u.Local == zeroSHA {
			continue // deleting a ref
		}
		var diff string
		var revisions []string
		var err error
		if _, known := git(root, "cat-file", "-e", u.Remote+"^{commit}"); u.Remote != zeroSHA && known == nil {
			diff, err = git(root, slices.Concat([]string{"diff"}, diffFlags, []string{u.Remote, u.Local})...)
			revisions = []string{u.Remote + ".." + u.Local}
		} else {
			diff, err = git(root, slices.Concat([]string{"log", "-p", "--format=commit %H"}, diffFlags, []string{u.Local, "--not", "--remotes"})...)
			revisions = []string{u.Local, "--not", "--remotes"}
		}
		if err != nil {
			return nil, err
		}
		for _, m := range addedMarkers(diff) {
			where := ""
			if m.commit != "" {
				where = " in commit " + m.commit[:10]
			}
			problems = append(problems, Problem{Path: m.path, Message: fmt.Sprintf("would gain Git conflict markers%s; keep the right content from both sides, remove the markers, commit the fix and push again", where)})
		}
		more, err := v.CheckCommits(revisions...)
		if err != nil {
			return nil, err
		}
		problems = append(problems, more...)
	}
	slices.SortFunc(problems, func(a, b Problem) int { return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Message, b.Message)) })
	return slices.Compact(problems), nil
}

// UpstreamUpdate is the update pushing HEAD to its upstream would make, for
// checking a push before running it.
func UpstreamUpdate(root string) (RefUpdate, error) {
	local, err := git(root, "rev-parse", "HEAD")
	if err != nil {
		return RefUpdate{}, err
	}
	remote, err := git(root, "rev-parse", "-q", "--verify", "@{upstream}")
	if err != nil {
		remote = zeroSHA
	}
	return RefUpdate{Local: strings.TrimSpace(local), Remote: strings.TrimSpace(remote)}, nil
}

// ParseRefUpdates reads the lines a pre-push hook gets on standard input:
// local ref, local commit, remote ref, remote commit.
func ParseRefUpdates(text string) []RefUpdate {
	var updates []RefUpdate
	for line := range strings.Lines(text) {
		if f := strings.Fields(line); len(f) == 4 {
			updates = append(updates, RefUpdate{Local: f[1], Remote: f[3]})
		}
	}
	return updates
}

type marker struct{ commit, path string }

// addedMarkers returns each file a diff adds a conflict-marker line to, with
// its commit when the diff is git log -p --format='commit %H' output.
// "=======" alone is skipped because it is also a Markdown heading underline.
func addedMarkers(diff string) []marker {
	var out []marker
	var commit, file, prev string
	for line := range strings.Lines(diff) {
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "commit "):
			commit = strings.TrimPrefix(line, "commit ")
		case strings.HasPrefix(line, "+++ ") && strings.HasPrefix(prev, "--- "):
			file = strings.TrimPrefix(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "+") && markerLine.MatchString(line[1:]):
			if m := (marker{commit, file}); !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
		prev = line
	}
	return out
}
