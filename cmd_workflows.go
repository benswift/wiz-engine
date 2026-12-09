package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/benswift/wiz-engine/internal/star"
	"github.com/benswift/wiz-engine/internal/vault"
	"github.com/benswift/wiz-engine/internal/workflow"
)

// newRunner is the workflow runner for this machine, giving Starlark
// workflows args.
func newRunner(args map[string]string) (*workflow.Runner, error) {
	r, err := workflow.NewRunner()
	if err != nil {
		return nil, err
	}
	r.Now = now
	r.Args = args
	r.Starlark = func(ctx context.Context, w *vault.Workflow, out io.Writer) ([]string, error) {
		defer func(was bool) { w.Vault.Batch = was }(w.Vault.Batch)
		w.Vault.Batch = true
		env := star.Env{Vault: w.Vault, Today: now(), Me: vault.UserName(w.Vault.Root), Args: args, Now: now()}
		if t, ok := args["today"]; ok {
			day, err := time.Parse(time.DateOnly, t)
			if err != nil {
				return nil, fmt.Errorf("today=%s: %w", t, err)
			}
			env.Today = day
		}
		return star.Run(ctx, w, env, out)
	}
	return r, nil
}

// workflowsCmd lists the workflows of the named vaults.
func workflowsCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("workflows", flag.ContinueOnError)
	all := fs.Bool("all", false, "every registered vault")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	vs, rest, err := selectVaults(rest, *all)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return unexpected("workflows", rest[0])
	}
	r, err := newRunner(nil)
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, v := range vs {
		ws, err := v.Workflows()
		if err != nil {
			return err
		}
		for _, w := range ws {
			when := "manual"
			if w.Schedule != "" {
				when = "at " + w.Schedule
			}
			where := "anywhere"
			if w.Host != "" {
				where = "on " + w.Host
			}
			status := "available here"
			if why := w.Unavailable(r.Host, r.LookPath); why != "" {
				status = "unavailable: " + why
			} else if last := r.LastRun(w); !last.IsZero() {
				status = "last ran " + last.Format("2006-01-02 15:04")
				if next := w.Next(last); !next.IsZero() {
					status += ", next " + next.Format("Mon 2006-01-02 15:04")
				}
			} else if w.Schedule != "" {
				status = "never run here; due now"
			}
			fmt.Fprintf(&b, "%s:%s\t%s %s, %s, %s; %s\n", v.Name(), w.Name, w.Kind(), cmp.Or(w.Command, w.Run), when, where, status)
		}
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}

// runCmd runs one workflow now, printing its output.
func runCmd(args []string, _ io.Reader, stdout io.Writer) error {
	args, err := parse(flag.NewFlagSet("run", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	v, rest, err := oneVault(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("run: name one workflow, as wiz run vault workflow [name=value...]")
	}
	w, err := v.Workflow(rest[0])
	if err != nil {
		return err
	}
	runArgs := map[string]string{}
	for _, a := range rest[1:] {
		k, val, ok := strings.Cut(a, "=")
		if !ok {
			return fmt.Errorf("run: give a workflow's arguments as name=value, not %q", a)
		}
		runArgs[k] = val
	}
	r, err := newRunner(runArgs)
	if err != nil {
		return err
	}
	if why := w.Unavailable(r.Host, r.LookPath); why != "" {
		if w.Host != "" && !strings.EqualFold(w.Host, r.Host) {
			return fmt.Errorf("%s %s; ask it to run there with wiz job %s %s", w.Name, why, v.Name(), w.Name)
		}
		return fmt.Errorf("%s %s", w.Name, why)
	}
	res := r.Run(context.Background(), w, stdout)
	if res.Committed != "" {
		_, _ = fmt.Fprintf(stdout, "committed %s\n", res.Committed)
	}
	if res.Err != nil {
		_, _ = fmt.Fprintf(stdout, "%v\n", res.Err)
		return errProblems
	}
	return nil
}

// dueCmd runs what is due on this machine, exiting non-zero naming each
// failure, which the scheduler turns into a task or a page.
func dueCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("due", flag.ContinueOnError)
	all := fs.Bool("all", false, "every registered vault")
	asJSON := fs.Bool("json", false, "print what ran and each failure as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	// One vault that won't open doesn't stop the others' workflows.
	var vs []*vault.Vault
	var failures []workflow.Failure
	if *all {
		var bad []shut
		if vs, bad, err = allVaults(); err != nil {
			return err
		}
		for _, b := range bad {
			failures = append(failures, workflow.Failure{Vault: b.name, Message: b.err.Error()})
		}
	} else if vs, rest, err = selectVaults(rest, false); err != nil {
		return err
	}
	if len(rest) > 0 {
		return unexpected("due", rest[0])
	}
	r, err := newRunner(nil)
	if err != nil {
		return err
	}
	progress := stdout
	if *asJSON {
		progress = io.Discard
	}
	ran, failed := r.Due(context.Background(), vs, progress)
	failures = append(failures, failed...)
	if *asJSON {
		out := struct {
			Ran      []workflow.Ran     `json:"ran"`
			Failures []workflow.Failure `json:"failures"`
		}{append([]workflow.Ran{}, ran...), append([]workflow.Failure{}, failures...)}
		if err := writeJSON(stdout, out); err != nil {
			return err
		}
	} else {
		for _, f := range failures {
			_, _ = fmt.Fprintf(stdout, "FAILED %v\n", f)
		}
	}
	if len(failures) > 0 {
		return errProblems
	}
	return nil
}

// jobCmd asks a workflow's host to run it.
func jobCmd(args []string, _ io.Reader, stdout io.Writer) error {
	args, err := parse(flag.NewFlagSet("job", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	v, rest, err := oneVault(args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("job: name one workflow, as wiz job vault workflow")
	}
	w, err := v.Workflow(rest[0])
	if err != nil {
		return err
	}
	p, res, err := workflow.Request(w, vault.UserName(v.Root), now())
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "wrote %s:%s, asking %s to run %s on its next wiz due\n", v.Name(), p, w.Host, w.Name)
	if _, err := io.WriteString(stdout, res.String()); err != nil {
		return err
	}
	if !res.OK() {
		return errProblems
	}
	return nil
}
