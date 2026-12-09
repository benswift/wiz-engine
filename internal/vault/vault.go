// Package vault reads a wiz vault and its Git clone: it loads the vault's
// config and types, reports what doesn't fit them, reads and writes records,
// guards commits and pushes, checks the clone's setup and shares changes.
package vault

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A Problem is one thing in the vault that needs correcting.
type Problem struct {
	Path    string `json:"path"` // slash-separated, relative to the vault root
	Message string `json:"message"`
	// Field is the frontmatter field the problem is about, if any.
	Field string `json:"field,omitempty"`
	// Link is the target of the link the problem is about, if any.
	Link string `json:"link,omitempty"`
}

// files lists the vault's files that Git tracks or would track, so ignored
// files such as nb's .index never count.
func files(root string) ([]string, error) {
	out, err := git(root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	// ls-files lists deleted-but-tracked files too; skip those. Asking Git
	// for them is far quicker than checking each path, above all on Windows.
	deleted, err := git(root, "ls-files", "-z", "--deleted")
	if err != nil {
		return nil, err
	}
	var paths []string
	seen := map[string]bool{}
	for _, p := range splitPaths(deleted) {
		seen[p] = true
	}
	for _, p := range splitPaths(out) {
		if seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	return paths, nil
}

// parallel calls f on each path across the machine's cores, since reading
// and parsing thousands of records one at a time leaves all but one idle. It
// returns the results in the order of paths, or the first error.
func parallel[T any](paths []string, f func(p string) (T, error)) ([]T, error) {
	out := make([]T, len(paths))
	errs := make([]error, len(paths))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(paths)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(paths); i = int(next.Add(1)) - 1 {
				out[i], errs[i] = f(paths[i])
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UserName is the name Git signs this clone's commits with, or "".
func UserName(root string) string {
	name, _ := git(root, "config", "user.name")
	return strings.TrimSpace(name)
}

// splitPaths splits Git's -z output into its paths.
func splitPaths(out string) []string {
	var paths []string
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

func git(dir string, args ...string) (string, error) {
	return gitEnv(dir, nil, args...)
}

// gitEnv runs git with env added to this process's environment. Git speaks
// English whatever the user's language, since Sync and CheckSetup read its
// messages.
func gitEnv(dir string, env []string, args ...string) (string, error) {
	cmd, cancel := command("git", append([]string{"-C", dir, "-c", "core.quotePath=false"}, args...)...)
	defer cancel()
	cmd.Env = append(append(os.Environ(), "LC_ALL=C"), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// commandTimeout is the longest wiz lets Git run, so a stalled push or fetch
// fails rather than hanging a scheduled run.
const commandTimeout = 10 * time.Minute

// command prepares a program to run within commandTimeout; call cancel once
// it has finished.
func command(name string, args ...string) (*exec.Cmd, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	cmd := exec.CommandContext(ctx, name, args...)
	// Don't wait on a killed program's children (such as Git's ssh) to close
	// its output.
	cmd.WaitDelay = 5 * time.Second
	return cmd, cancel
}

// linkName is how a wiki-link names the file at p: without .md for Markdown.
func linkName(p string) string {
	if path.Ext(p) == ".md" {
		return strings.TrimSuffix(p, ".md")
	}
	return p
}

// Dirty returns the files that differ from HEAD or are untracked.
func (v *Vault) Dirty() (map[string]bool, error) {
	out, err := git(v.Root, "status", "--porcelain", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, err
	}
	dirty := map[string]bool{}
	for _, e := range splitPaths(out) {
		if len(e) > 3 {
			dirty[e[3:]] = true
		}
	}
	return dirty, nil
}

// HashOf is the Git blob hash of the file at p as it stands, or "" if it
// is gone, so a later change to an already changed file can be seen.
func (v *Vault) HashOf(p string) string {
	out, err := git(v.Root, "hash-object", "--", p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
