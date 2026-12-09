// Package star runs Starlark workflows. A workflow's file defines
// main(ctx), whose return value (text, or None) is its output, alongside
// anything it prints. ctx is the whole of what a workflow can reach: the
// records of its own vault through queries, links and backlinks, validated
// writes, today's date, the user's name and the run's arguments. There is no
// exec, filesystem or network access, and no load(), so anyone may write one.
package star

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"go.starlark.net/lib/json"
	starmath "go.starlark.net/lib/math"
	startime "go.starlark.net/lib/time"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"

	"github.com/benswift/wiz-engine/internal/vault"
)

// maxSteps bounds a run's computation, so a runaway loop ends rather than
// holding the scheduler.
const maxSteps = 1 << 32

// An Env is what one run sees.
type Env struct {
	Vault *vault.Vault
	Today time.Time
	Me    string
	Args  map[string]string
	// Now is when writes are dated.
	Now time.Time
}

// Run runs the workflow's main(ctx), writing its prints and its return value
// to out. It returns the paths the run wrote, whether or not it then failed.
func Run(ctx context.Context, w *vault.Workflow, env Env, out io.Writer) ([]string, error) {
	file := w.Vault.Abs(path.Join(path.Dir(w.Path), w.Run))
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	c := &runCtx{env: env}
	err = runSource(ctx, w.Run, src, c, out)
	return c.wrote, err
}

// runSource runs Starlark source as a workflow named name, with c as its ctx.
func runSource(ctx context.Context, name string, src []byte, c *runCtx, out io.Writer) error {
	thread := &starlark.Thread{
		Name:  name,
		Print: func(_ *starlark.Thread, msg string) { _, _ = fmt.Fprintln(out, msg) },
		Load: func(_ *starlark.Thread, module string) (starlark.StringDict, error) {
			return nil, fmt.Errorf("load(%q): a workflow is one file, with nothing to load", module)
		},
	}
	thread.SetMaxExecutionSteps(maxSteps)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			thread.Cancel("the run was stopped: " + ctx.Err().Error())
		case <-done:
		}
	}()

	predeclared := starlark.StringDict{
		"time":   startime.Module,
		"json":   json.Module,
		"math":   starmath.Module,
		"struct": starlark.NewBuiltin("struct", starlarkstruct.Make),
	}
	opts := &syntax.FileOptions{Set: true, While: true, Recursion: true, TopLevelControl: true, GlobalReassign: true}
	globals, err := starlark.ExecFileOptions(opts, thread, name, src, predeclared)
	if err != nil {
		return describe(err)
	}
	main, ok := globals["main"].(starlark.Callable)
	if !ok {
		return fmt.Errorf("%s defines no main(ctx)", name)
	}
	result, err := starlark.Call(thread, main, starlark.Tuple{c.value()}, nil)
	if err != nil {
		return describe(err)
	}
	switch r := result.(type) {
	case starlark.NoneType:
	case starlark.String:
		_, err = io.WriteString(out, string(r))
	default:
		return fmt.Errorf("%s: main returned %s; return text or None", name, r.Type())
	}
	return err
}

// describe gives a Starlark error with its backtrace.
func describe(err error) error {
	if e, ok := errors.AsType[*starlark.EvalError](err); ok {
		return errors.New(e.Backtrace())
	}
	return err
}

// runCtx is ctx: the run's view of its vault.
type runCtx struct {
	env     Env
	all     []vault.Record          // sorted by path, loaded on first use
	records map[string]vault.Record // by path
	linkers map[string][]string     // link name → paths of records linking to it
	wrote   []string                // the paths add, update and append wrote
}

func (c *runCtx) value() starlark.Value {
	args := starlark.NewDict(len(c.env.Args))
	for k, v := range c.env.Args {
		_ = args.SetKey(starlark.String(k), starlark.String(v))
	}
	args.Freeze()
	return starlarkstruct.FromStringDict(starlark.String("ctx"), starlark.StringDict{
		"vault":     starlark.String(c.env.Vault.Name()),
		"today":     starlark.String(c.env.Today.Format(time.DateOnly)),
		"me":        starlark.String(c.env.Me),
		"args":      args,
		"query":     starlark.NewBuiltin("query", c.query),
		"get":       starlark.NewBuiltin("get", c.get),
		"links":     starlark.NewBuiltin("links", c.links),
		"backlinks": starlark.NewBuiltin("backlinks", c.backlinks),
		"add":       starlark.NewBuiltin("add", c.add),
		"update":    starlark.NewBuiltin("update", c.update),
		"append":    starlark.NewBuiltin("append", c.appendText),
	})
}

// load reads every record of the vault once per run.
func (c *runCtx) load() error {
	if c.records != nil {
		return nil
	}
	all, err := c.env.Vault.Records(true)
	if err != nil {
		return err
	}
	slices.SortFunc(all, func(a, b vault.Record) int { return cmp.Compare(a.Path, b.Path) })
	c.all = all
	c.records = make(map[string]vault.Record, len(all))
	c.linkers = map[string][]string{}
	for _, r := range all {
		c.records[r.Path] = r
		for _, target := range vault.FieldLinks(r.Fields) {
			if local := vault.LocalTarget(c.env.Vault.Name(), target); local != "" && !slices.Contains(c.linkers[local], r.Path) {
				c.linkers[local] = append(c.linkers[local], r.Path)
			}
		}
	}
	return nil
}

func (c *runCtx) query(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var expr string
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 0, &expr); err != nil {
		return nil, err
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	found, err := vault.Match(c.all, expr, c.env.Today)
	if err != nil {
		return nil, err
	}
	out := make([]starlark.Value, len(found))
	for i, r := range found {
		if out[i], err = recordValue(r); err != nil {
			return nil, err
		}
	}
	return starlark.NewList(out), nil
}

func (c *runCtx) get(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p string
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &p); err != nil {
		return nil, err
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	return c.byLink(p)
}

// byLink returns the record a path or link target names, or None.
func (c *runCtx) byLink(target string) (starlark.Value, error) {
	local := vault.LocalTarget(c.env.Vault.Name(), target)
	if local == "" {
		return starlark.None, nil
	}
	r, ok := c.records[local+".md"]
	if !ok {
		return starlark.None, nil
	}
	return recordValue(r)
}

func (c *runCtx) links(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var rec *starlark.Dict
	var field string
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 2, &rec, &field); err != nil {
		return nil, err
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	v, _, err := rec.Get(starlark.String(field))
	if err != nil {
		return nil, err
	}
	var out []starlark.Value
	for _, target := range vault.FieldLinks(map[string]any{field: goValue(v)}) {
		r, err := c.byLink(target)
		if err != nil {
			return nil, err
		}
		if r != starlark.None {
			out = append(out, r)
		}
	}
	return starlark.NewList(out), nil
}

func (c *runCtx) backlinks(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var rec *starlark.Dict
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &rec); err != nil {
		return nil, err
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	p, _, err := rec.Get(starlark.String("path"))
	if err != nil {
		return nil, err
	}
	ps, ok := p.(starlark.String)
	if !ok {
		return nil, errors.New("backlinks: the record has no path")
	}
	var out []starlark.Value
	for _, linker := range c.linkers[strings.TrimSuffix(string(ps), ".md")] {
		r, err := recordValue(c.records[linker])
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return starlark.NewList(out), nil
}

func (c *runCtx) add(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var typ string
	var fields *starlark.Dict
	var body, name string
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "type", &typ, "fields", &fields, "body?", &body, "name?", &name); err != nil {
		return nil, err
	}
	fs, err := toFields(fields)
	if err != nil {
		return nil, err
	}
	w, err := c.env.Vault.Add(typ, name, fs, body, "", c.env.Now)
	if err != nil {
		return nil, err
	}
	c.records = nil
	c.wrote = append(c.wrote, w.Paths...)
	return starlark.String(w.Paths[0]), nil
}

func (c *runCtx) update(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p string
	var fields *starlark.Dict
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 2, &p, &fields); err != nil {
		return nil, err
	}
	fs, err := toFields(fields)
	if err != nil {
		return nil, err
	}
	w, err := c.env.Vault.Update([]string{p}, fs, "", c.env.Now)
	if err != nil {
		return nil, err
	}
	c.records = nil
	c.wrote = append(c.wrote, w.Paths...)
	return starlark.None, nil
}

func (c *runCtx) appendText(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p, text string
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 2, &p, &text); err != nil {
		return nil, err
	}
	w, err := c.env.Vault.Append(p, text, "", c.env.Now)
	if err != nil {
		return nil, err
	}
	c.records = nil
	c.wrote = append(c.wrote, w.Paths...)
	return starlark.None, nil
}

// toFields turns a dict of fields into fields to write; None removes one.
func toFields(d *starlark.Dict) ([]vault.Field, error) {
	obj := map[string]any{}
	var unset []string
	for _, item := range d.Items() {
		k, ok := item[0].(starlark.String)
		if !ok {
			return nil, fmt.Errorf("field names are text, not %s", item[0].Type())
		}
		if item[1] == starlark.None {
			unset = append(unset, string(k))
			continue
		}
		obj[string(k)] = goValue(item[1])
	}
	fs, err := vault.JSONFields(obj)
	if err != nil {
		return nil, err
	}
	for _, u := range unset {
		fs = append(fs, vault.Field{Name: u})
	}
	return fs, nil
}

// recordValue is a record as Starlark sees it: a frozen dict of its fields,
// plus vault, path, type, title and body.
func recordValue(r vault.Record) (starlark.Value, error) {
	d := starlark.NewDict(len(r.Fields) + 5)
	for k, v := range r.Fields {
		sv, err := toStarlark(v)
		if err != nil {
			return nil, err
		}
		if err := d.SetKey(starlark.String(k), sv); err != nil {
			return nil, err
		}
	}
	for k, v := range map[string]string{"vault": r.Vault, "path": r.Path, "type": r.Type, "title": r.Title, "body": r.Body} {
		if err := d.SetKey(starlark.String(k), starlark.String(v)); err != nil {
			return nil, err
		}
	}
	d.Freeze()
	return d, nil
}

func toStarlark(v any) (starlark.Value, error) {
	switch v := v.(type) {
	case nil:
		return starlark.None, nil
	case bool:
		return starlark.Bool(v), nil
	case string:
		return starlark.String(v), nil
	case int64:
		return starlark.MakeInt64(v), nil
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
			return starlark.MakeInt64(int64(v)), nil
		}
		return starlark.Float(v), nil
	case []any:
		out := make([]starlark.Value, len(v))
		for i, e := range v {
			var err error
			if out[i], err = toStarlark(e); err != nil {
				return nil, err
			}
		}
		return starlark.NewList(out), nil
	case map[string]any:
		d := starlark.NewDict(len(v))
		for k, e := range v {
			sv, err := toStarlark(e)
			if err != nil {
				return nil, err
			}
			if err := d.SetKey(starlark.String(k), sv); err != nil {
				return nil, err
			}
		}
		return d, nil
	}
	return nil, fmt.Errorf("can't give Starlark a %T", v)
}

func goValue(v starlark.Value) any {
	switch v := v.(type) {
	case starlark.NoneType:
		return nil
	case starlark.Bool:
		return bool(v)
	case starlark.String:
		return string(v)
	case starlark.Int:
		if i, ok := v.Int64(); ok {
			return i
		}
		return float64(v.Float())
	case starlark.Float:
		return float64(v)
	case *starlark.List:
		out := make([]any, v.Len())
		for i := range v.Len() {
			out[i] = goValue(v.Index(i))
		}
		return out
	case starlark.Tuple:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = goValue(e)
		}
		return out
	case *starlark.Dict:
		out := map[string]any{}
		for _, item := range v.Items() {
			if k, ok := item[0].(starlark.String); ok {
				out[string(k)] = goValue(item[1])
			}
		}
		return out
	}
	return v.String()
}
