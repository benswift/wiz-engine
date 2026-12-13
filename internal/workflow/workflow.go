// Package workflow runs a vault's workflows: by hand, when their schedules
// fall due on this machine, or when another machine asks for one. It keeps the
// bookkeeping every run gets alike: a machine-local stamp, a log, a timeout,
// one commit of what the run wrote, and syncing around a batch.
package workflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/benswift/wiz-engine/internal/vault"
)

// StateEnv names the variable that moves the state folder, for tests.
const StateEnv = "WIZ_STATE"

// StateDir holds the machine-local stamps and logs, never synced.
func StateDir() (string, error) {
	if d := os.Getenv(StateEnv); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "wiz"), nil
}

// Host is this machine's short hostname, as a workflow's host: names it.
func Host() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	h, _, _ = strings.Cut(h, ".")
	return strings.ToLower(h)
}

// A Runner runs workflows. Starlark is the runner for Starlark workflows.
type Runner struct {
	State    string
	Host     string
	LookPath func(string) (string, error)
	Now      func() time.Time
	// Starlark runs a Starlark workflow, writing its output to out, and
	// returns the paths it wrote.
	Starlark func(ctx context.Context, w *vault.Workflow, out io.Writer) ([]string, error)
	// Args are the name=value arguments wiz run was given, which a command
	// gets as WIZ_ARG_<NAME>.
	Args map[string]string
}

// NewRunner is a runner for this machine.
func NewRunner() (*Runner, error) {
	state, err := StateDir()
	if err != nil {
		return nil, err
	}
	return &Runner{State: state, Host: Host(), LookPath: exec.LookPath, Now: time.Now}, nil
}

func (r *Runner) stampPath(w *vault.Workflow) string {
	return filepath.Join(r.State, "stamps", w.Vault.Name(), w.Name+".last")
}

// LastRun is when the workflow last ran on schedule here, or the zero time.
func (r *Runner) LastRun(w *vault.Workflow) time.Time {
	data, err := os.ReadFile(r.stampPath(w))
	if err != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}
	}
	return t
}

func (r *Runner) stamp(w *vault.Workflow, at time.Time) error {
	p := r.stampPath(w)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(at.Format(time.RFC3339)+"\n"), 0o644)
}

func (r *Runner) failedPath(w *vault.Workflow) string {
	return filepath.Join(r.State, "stamps", w.Vault.Name(), w.Name+".failed")
}

// noteFailure records that w's scheduled run failed, for due to keep saying
// so until a run succeeds.
func (r *Runner) noteFailure(w *vault.Workflow, at time.Time, why error) error {
	p := r.failedPath(w)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(at.Format(time.RFC3339)+"\n"+why.Error()+"\n"), 0o644)
}

// lastFailure is when w's scheduled run failed and why, if no run of it has
// succeeded since; else the zero time.
func (r *Runner) lastFailure(w *vault.Workflow) (time.Time, string) {
	data, err := os.ReadFile(r.failedPath(w))
	if err != nil {
		return time.Time{}, ""
	}
	first, rest, _ := strings.Cut(string(data), "\n")
	at, err := time.Parse(time.RFC3339, first)
	if err != nil {
		return time.Time{}, ""
	}
	return at, strings.TrimSpace(rest)
}

// IsDue reports whether a scheduled workflow's schedule has fired since it
// last ran here. One never run is due at once.
func (r *Runner) IsDue(w *vault.Workflow, now time.Time) bool {
	if w.Schedule == "" {
		return false
	}
	last := r.LastRun(w)
	return last.IsZero() || !w.Next(last).After(now)
}

// A Result is the outcome of one run.
type Result struct {
	Workflow  *vault.Workflow
	Log       string
	Err       error
	Committed string
}

// Run runs w now, logging its output, and commits the files it wrote as one
// commit named after it. out also gets the output when it isn't nil.
func (r *Runner) Run(ctx context.Context, w *vault.Workflow, out io.Writer) Result {
	res := Result{Workflow: w}
	if why := w.Unavailable(r.Host, r.LookPath); why != "" {
		res.Err = fmt.Errorf("%s %s", w.Name, why)
		return res
	}
	now := r.Now()
	res.Log = filepath.Join(r.State, "logs", w.Vault.Name(), w.Name, now.Format("20060102-150405")+".log")
	if err := os.MkdirAll(filepath.Dir(res.Log), 0o755); err != nil {
		res.Err = err
		return res
	}
	logFile, err := os.Create(res.Log)
	if err != nil {
		res.Err = err
		return res
	}
	defer func() { _ = logFile.Close() }()
	var w2 io.Writer = logFile
	if out != nil {
		w2 = io.MultiWriter(logFile, out)
	}

	before, err := r.snapshot(w.Vault)
	if err != nil {
		res.Err = err
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, w.Timeout)
	defer cancel()
	// A command writes files as it likes, so its writes are whatever became
	// changed while it ran, among the files its `writes` names when it has
	// one. A Starlark run writes only through ctx, which names its writes
	// exactly. Either way an edit someone makes meanwhile, elsewhere, isn't
	// taken for one of the run's.
	var only []string
	switch w.Kind() {
	case "command":
		res.Err = r.runCommand(ctx, w, w2)
	default:
		only = []string{}
		if r.Starlark == nil {
			res.Err = errors.New("this wiz can't run Starlark workflows")
		} else {
			var wrote []string
			wrote, res.Err = r.Starlark(ctx, w, w2)
			only = append(only, wrote...)
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.Err = fmt.Errorf("timed out after %s", w.Timeout)
	}
	if res.Err != nil {
		res.Err = fmt.Errorf("%s failed: %w%s", w.Name, res.Err, tail(res.Log))
	}
	// Commit what it wrote even when it failed: a partial run's output is
	// still real, and leaving it uncommitted would blame the next run for it.
	committed, err := r.commitWrites(w, before, only)
	res.Committed = committed
	res.Err = errors.Join(res.Err, err)
	if res.Err == nil {
		// Any run that succeeds, by hand too, mends an earlier failure.
		_ = os.Remove(r.failedPath(w))
	}
	return res
}

// snapshot is each changed file's content hash, so a run's own writes can be
// told from edits that were already there.
func (r *Runner) snapshot(v *vault.Vault) (map[string]string, error) {
	dirty, err := v.Dirty()
	if err != nil {
		return nil, err
	}
	hashes := map[string]string{}
	for p := range dirty {
		hashes[p] = v.HashOf(p)
	}
	return hashes, nil
}

// commitWrites commits the files that became changed during the run, or, when
// only isn't nil, those of them it names.
func (r *Runner) commitWrites(w *vault.Workflow, before map[string]string, only []string) (string, error) {
	v := w.Vault
	dirty, err := v.Dirty()
	if err != nil {
		return "", err
	}
	var wrote, clobbered []string
	for p := range dirty {
		if only != nil && !slices.Contains(only, p) || !w.MayCommit(p) {
			continue
		}
		h, was := before[p]
		switch {
		case !was:
			wrote = append(wrote, p)
		case h != v.HashOf(p):
			clobbered = append(clobbered, p)
		}
	}
	slices.Sort(wrote)
	if len(clobbered) > 0 {
		slices.Sort(clobbered)
		err = fmt.Errorf("%s changed files that already had uncommitted edits, so it left them uncommitted: %s", w.Name, strings.Join(clobbered, ", "))
	}
	if len(wrote) == 0 {
		return "", err
	}
	s, serr := v.Sync(w.Name+": run", true, false, wrote)
	if serr != nil {
		return "", errors.Join(err, serr)
	}
	if s.State != vault.SyncLocal {
		return "", errors.Join(err, fmt.Errorf("%s's writes weren't committed: %s", w.Name, s))
	}
	return strings.Join(wrote, ", "), err
}

func (r *Runner) runCommand(ctx context.Context, w *vault.Workflow, out io.Writer) error {
	args, err := Split(w.Command)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = w.Vault.Root
	cmd.Stdin = strings.NewReader(w.Body)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5 * time.Second
	last := ""
	if t := r.LastRun(w); !t.IsZero() {
		last = t.Format(time.RFC3339)
	}
	cmd.Env = append(os.Environ(),
		"WIZ_VAULT="+w.Vault.Name(),
		"WIZ_VAULT_ROOT="+w.Vault.Root,
		"WIZ_WORKFLOW="+w.Name,
		"WIZ_LAST_RUN="+last,
	)
	for k, v := range r.Args {
		cmd.Env = append(cmd.Env, "WIZ_ARG_"+strings.ToUpper(strings.ReplaceAll(k, "-", "_"))+"="+v)
	}
	if err := cmd.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return fmt.Errorf("%s exited %d", args[0], exit.ExitCode())
		}
		return err
	}
	return nil
}

// tail is the last lines of a log, to ride along in a failure.
func tail(log string) string {
	data, err := os.ReadFile(log)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	lines = lines[max(0, len(lines)-5):]
	return "\n  " + strings.Join(lines, "\n  ") + "\n  (log: " + log + ")"
}

// Split splits a command line into words, honouring single and double quotes
// and backslashes, as a shell would without expanding anything.
func Split(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	escaped := false
	for _, c := range s {
		switch {
		case escaped:
			cur.WriteRune(c)
			escaped = false
		case c == '\\' && quote != '\'':
			escaped, inWord = true, true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(c)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("the command %q has an unclosed quote", s)
	}
	if inWord {
		words = append(words, cur.String())
	}
	if len(words) == 0 {
		return nil, errors.New("the command is empty")
	}
	return words, nil
}
