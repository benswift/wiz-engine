package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/benswift/wiz-engine/internal/vault"
)

// A request is an open request record for a workflow this machine runs.
type request struct {
	path     string
	workflow *vault.Workflow
}

// pending lists what is due here in v: scheduled workflows whose time has
// come, and open requests for workflows this machine runs.
func (r *Runner) pending(v *vault.Vault, all []*vault.Workflow, now time.Time) (due []*vault.Workflow, asked []request, err error) {
	byName := map[string]*vault.Workflow{}
	for _, w := range all {
		if w.Host != "" && strings.EqualFold(w.Host, r.Host) {
			byName[w.Name] = w
		}
		if w.Unavailable(r.Host, r.LookPath) == "" && r.IsDue(w, now) {
			due = append(due, w)
		}
	}
	if len(byName) == 0 {
		return due, nil, nil
	}
	records, err := v.Records(false, vault.RequestType)
	if err != nil {
		return nil, nil, err
	}
	for _, rec := range records {
		name, _ := rec.Fields["workflow"].(string)
		if w, ok := byName[name]; ok && rec.Fields["status"] == "open" && w.Unavailable(r.Host, r.LookPath) == "" {
			asked = append(asked, request{rec.Path, w})
		}
	}
	return due, asked, nil
}

// A Failure is something due couldn't do. Workflow names the workflow it is
// about, and is empty when it is the vault's: it won't sync, or one of its
// workflow files can't be read.
type Failure struct {
	Vault    string `json:"vault"`
	Workflow string `json:"workflow,omitempty"`
	Message  string `json:"message"`
}

func (f Failure) Error() string { return f.Vault + ": " + f.Message }

// A Ran is one workflow due ran, and how it went.
type Ran struct {
	Vault    string `json:"vault"`
	Workflow string `json:"workflow"`
	// Asked is the request record that asked for the run, if one did.
	Asked   string `json:"asked,omitempty"`
	Outcome string `json:"outcome"`
}

// Due runs, for each vault, the workflows due on this machine and those
// asked of it, syncing the vault before and after under its own policy. A
// vault that won't sync has nothing run against it. It returns what it ran
// and the failures. A scheduled workflow that failed stays a failure, though
// it isn't run again until its next slot, until a run of it succeeds: the
// failure is the workflow's state, which a later poll with nothing to run
// doesn't mend.
func (r *Runner) Due(ctx context.Context, vaults []*vault.Vault, out io.Writer) ([]Ran, []Failure) {
	var ran []Ran
	var failures []Failure
	for _, v := range vaults {
		now := r.Now()
		ranHere, fs := r.dueIn(ctx, v, now, out)
		ran = append(ran, ranHere...)
		failures = append(failures, fs...)
	}
	return ran, failures
}

func (r *Runner) dueIn(ctx context.Context, v *vault.Vault, now time.Time, out io.Writer) (ran []Ran, failures []Failure) {
	ofVault := func(err error) { failures = append(failures, Failure{Vault: v.Name(), Message: err.Error()}) }
	unlock, err := v.LockDue()
	if err != nil {
		ofVault(err)
		return
	}
	defer unlock()
	all, broken, err := v.ScanWorkflows()
	if err != nil {
		ofVault(err)
		return
	}
	defer func() {
		failures = append(failures, r.stuck(v, all, broken, now)...)
		failures = append(failures, r.standing(v, all, ran)...)
	}()
	// If nothing is scheduled, fetch requests without committing any
	// deferred edits. Only a batch that will run needs a full sync.
	if !slices.ContainsFunc(all, func(w *vault.Workflow) bool {
		return r.IsDue(w, now) && w.Unavailable(r.Host, r.LookPath) == ""
	}) {
		if !slices.ContainsFunc(all, func(w *vault.Workflow) bool { return w.Host != "" && strings.EqualFold(w.Host, r.Host) }) {
			return
		}
		if _, err := os.Stat(v.Abs(".git")); err == nil {
			result, err := v.GetLatest()
			if err != nil {
				ofVault(err)
				return
			}
			if !result.OK() {
				ofVault(errors.New(result.String()))
				return
			}
		}
		_, requests, err := r.pending(v, all, now)
		if err != nil {
			ofVault(err)
			return
		}
		if len(requests) == 0 {
			return
		}
	}
	if err := sync(v, "before", now); err != nil {
		ofVault(err)
		return
	}
	// A sync can change the workflows themselves as well as their requests.
	all, broken, err = v.ScanWorkflows()
	if err != nil {
		ofVault(err)
		return
	}
	due, asked, err := r.pending(v, all, now)
	if err != nil {
		ofVault(err)
		return
	}
	if len(due) == 0 && len(asked) == 0 {
		return
	}
	run := func(w *vault.Workflow, askedIn string) Result {
		res := r.Run(ctx, w, nil)
		ran = append(ran, Ran{v.Name(), w.Name, askedIn, outcome(res)})
		how := ""
		if askedIn != "" {
			how = " (asked in " + askedIn + ")"
		}
		_, _ = fmt.Fprintf(out, "%s:%s%s %s\n", v.Name(), w.Name, how, outcome(res))
		if res.Err != nil {
			failures = append(failures, Failure{v.Name(), w.Name, res.Err.Error()})
		}
		return res
	}
	for _, w := range due {
		res := run(w, "")
		// Stamped whether it failed or not, so a failing workflow waits
		// for its next slot rather than running every poll.
		err := r.stamp(w, now)
		if res.Err != nil {
			err = errors.Join(err, r.noteFailure(w, now, res.Err))
		}
		if err != nil {
			ofVault(err)
		}
	}
	for _, q := range asked {
		if res := run(q.workflow, q.path); res.Err != nil {
			continue
		}
		if err := closeRequest(v, q.path, now); err != nil {
			ofVault(err)
		}
	}
	if err := sync(v, "after", now); err != nil {
		ofVault(err)
	}
	return ran, failures
}

// standing gives the earlier failures of v's scheduled workflows that no
// run has mended, leaving out those this poll ran, which speak for
// themselves.
func (r *Runner) standing(v *vault.Vault, all []*vault.Workflow, ran []Ran) []Failure {
	var out []Failure
	for _, w := range all {
		at, msg := r.lastFailure(w)
		if at.IsZero() || slices.ContainsFunc(ran, func(x Ran) bool { return x.Workflow == w.Name }) {
			continue
		}
		out = append(out, Failure{v.Name(), w.Name, fmt.Sprintf("since %s, and not run again yet: %s", at.Format("2006-01-02 15:04"), msg)})
	}
	return out
}

// stuck names what should be running here and can't, which would otherwise
// go quiet with nothing to say so: a workflow file that can't be read, and a
// scheduled workflow, due now, that this machine hosts or has run before and
// no longer has what it needs. Neither is stamped, so each is named at every
// poll until it is put right.
func (r *Runner) stuck(v *vault.Vault, all []*vault.Workflow, broken map[string][]string, now time.Time) []Failure {
	var out []Failure
	for _, p := range slices.Sorted(maps.Keys(broken)) {
		out = append(out, Failure{Vault: v.Name(), Message: fmt.Sprintf("the workflow at %s can't be read, so it never runs: %s; wiz validate %s says more",
			p, strings.Join(broken[p], "; "), v.Name())})
	}
	for _, w := range all {
		why := w.Unavailable(r.Host, r.LookPath)
		here := strings.EqualFold(w.Host, r.Host) || w.Host == "" && !r.LastRun(w).IsZero()
		if why != "" && here && r.IsDue(w, now) {
			out = append(out, Failure{v.Name(), w.Name, fmt.Sprintf("%s is scheduled to run here and can't: it %s", w.Name, why)})
		}
	}
	return out
}

func outcome(res Result) string {
	if res.Err != nil {
		return "failed"
	}
	if res.Committed != "" {
		if n := strings.Count(res.Committed, ", ") + 1; n > 5 {
			return fmt.Sprintf("ok, committing %d files", n)
		}
		return "ok, committing " + res.Committed
	}
	return "ok"
}

// sync shares v under its policy; offline or blocked is a failure.
func sync(v *vault.Vault, when string, today time.Time) error {
	if _, err := os.Stat(v.Abs(".git")); err != nil {
		return nil //nolint:nilerr // not a clone: nothing to sync
	}
	res, err := v.SyncAt("", false, false, nil, today)
	if err != nil {
		return fmt.Errorf("syncing %s the run: %w", when, err)
	}
	if !res.OK() {
		return fmt.Errorf("syncing %s the run: %s", when, strings.TrimSpace(res.String()))
	}
	return nil
}

// closeRequest marks a request done and commits it.
func closeRequest(v *vault.Vault, p string, now time.Time) error {
	fields := []vault.Field{vault.StringField("status", "done")}
	if _, err := v.Update([]string{p}, fields, "requests: ran "+p, now); err != nil {
		return err
	}
	if v.Config.Sync.Commit != "on_write" {
		res, err := v.Sync("requests: ran "+p, true, false, []string{p})
		if err != nil {
			return err
		}
		if res.State != vault.SyncLocal {
			return fmt.Errorf("%s: closing %s: %s", v.Name(), p, res.Status())
		}
	}
	return nil
}

// Request asks the host of w to run it, by writing a request record and
// sharing it.
func Request(w *vault.Workflow, by string, now time.Time) (string, *vault.SyncResult, error) {
	if w.Host == "" {
		return "", nil, fmt.Errorf("%s runs on any machine; run it here with wiz run %s %s", w.Name, w.Vault.Name(), w.Name)
	}
	v := w.Vault
	fields := []vault.Field{vault.StringField("title", "Run "+w.Name), vault.StringField("workflow", w.Name), vault.StringField("status", "open")}
	if by != "" {
		fields = append(fields, vault.StringField("requested_by", by))
	}
	name := w.Name
	var write *vault.Write
	var err error
	for i := 2; ; i++ {
		write, err = v.Add(vault.RequestType, name, fields, "", "requests: ask "+w.Host+" to run "+w.Name, now)
		if err == nil || !errors.Is(err, vault.ErrExists) || i > 20 {
			break
		}
		name = fmt.Sprintf("%s-%d", w.Name, i)
	}
	if err != nil {
		return "", nil, err
	}
	p := write.Paths[0]
	if v.Config.Sync.Commit == "on_write" {
		res, err := v.SyncAt("", false, false, nil, now)
		return p, res, err
	}
	res, err := v.SyncAt("requests: ask "+w.Host+" to run "+w.Name, false, false, []string{p}, now)
	return p, res, err
}
