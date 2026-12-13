package vault

import (
	"fmt"
	"strings"
)

// requiredRole returns the role needed to change p: "admin", "automation",
// or "" for anyone. It is the one statement of who may change what, used by
// the validator, the guards and wiz sync.
func (v *Vault) requiredRole(p string) string {
	if v.adminOnly(p) {
		return "admin"
	}
	for _, r := range v.Config.Roles {
		if match(r.Path, p) {
			if r.Role == "anyone" {
				return ""
			}
			return r.Role
		}
	}
	if v.Config.Default == "anyone" {
		return ""
	}
	return v.Config.Default
}

// CheckCommits reports commits in revisions (git log revision arguments, such
// as main~10..main) that change paths their author's role doesn't allow.
// Roles come from the identities file as it stood before each commit.
func (v *Vault) CheckCommits(revisions ...string) ([]Problem, error) {
	if v.Config.Identities == "" {
		return nil, nil
	}
	out, err := git(v.Root, append([]string{"log", "--format=%x00%H %ae", "--name-only", "--no-renames"}, revisions...)...)
	if err != nil {
		return nil, err
	}
	var problems []Problem
	for entry := range strings.SplitSeq(out, "\x00") {
		header, names, _ := strings.Cut(strings.TrimSpace(entry), "\n")
		hash, email, ok := strings.Cut(header, " ")
		if !ok {
			continue
		}
		roles, defined := v.identities(hash, email)
		if !defined {
			continue // made before roles existed
		}
		for p := range strings.Lines(names) {
			p = strings.TrimSpace(p)
			need := v.requiredRole(p)
			if p == "" || need == "" || roles[need] {
				continue
			}
			who := map[string]string{"admin": "an admin", "automation": "automation"}[need]
			problems = append(problems, Problem{Path: p, Message: fmt.Sprintf(
				"was changed in commit %s by %s, but only %s may change it; ask %s to review that commit", hash[:10], email, who, v.Config.Contact)})
		}
	}
	return problems, nil
}

// identities returns the roles email held just before commit hash, or the
// roles the commit itself defines if it adds the file. defined is false when
// neither has the file.
func (v *Vault) identities(hash, email string) (roles map[string]bool, defined bool) {
	file := v.Config.Identities
	if file == "" {
		return nil, false
	}
	text, err := git(v.Root, "show", hash+"^:"+file)
	if err != nil {
		if text, err = git(v.Root, "show", hash+":"+file); err != nil {
			return nil, false
		}
	}
	return roleSet(text, email), true
}

// roleSet returns the roles an identities file gives email.
func roleSet(identities, email string) map[string]bool {
	roles := map[string]bool{}
	for line := range strings.Lines(identities) {
		if role, e, ok := strings.Cut(strings.TrimSpace(line), " "); ok && e == email {
			roles[role] = true
		}
	}
	return roles
}
