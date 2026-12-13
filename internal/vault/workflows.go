package vault

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/robfig/cron/v3"
	"go.yaml.in/yaml/v3"
)

// The engine's own types: it reads workflows and requests, so it defines
// them, and they are closed to every field but these.
const (
	WorkflowType = "workflow"
	RequestType  = "request"
)

// RequestsFolder holds requests, under the open workflows folder.
const RequestsFolder = "requests"

var workflowSchema = `
type: object
properties:
  title: {type: string, minLength: 1}
  trigger:
    type: object
    properties:
      schedule: {type: string, description: "a cron schedule, such as \"0 7 * * *\" for 7am daily"}
      manual: {const: true, description: "true"}
    additionalProperties: false
  host: {type: string, description: "a machine's short hostname"}
  requires:
    type: array
    items: {type: string}
    description: "a list of programs the command needs on the PATH"
  timeout: {type: string, pattern: "^([0-9]+[hms])+$", description: "a duration such as 30m or 1h"}
  writes:
    type: array
    items: {type: string, minLength: 1}
    description: "a list of globs, such as tasks/**, naming the files a command's run may commit"
  command: {type: string, minLength: 1}
  run: {type: string, pattern: "^[^/]+\\.star$", description: "a Starlark file beside the workflow, such as dancecard.star"}
additionalProperties: false
`

var requestSchema = `
type: object
properties:
  title: {type: string, minLength: 1}
  workflow: {type: string, pattern: "^[a-z0-9]+(-[a-z0-9]+)*$", description: "the name of a workflow"}
  status: {enum: [open, done]}
  requested_by: {type: string}
additionalProperties: false
`

// builtinTypes are the types the engine defines in every vault with
// workflow folders.
func (v *Vault) builtinTypes() ([]*Type, error) {
	open := strings.Trim(v.Config.Workflows.Open, "/")
	admin := strings.Trim(v.Config.Workflows.Admin, "/")
	var workflowMatch []string
	for _, dir := range []string{open, admin} {
		if dir != "" {
			workflowMatch = append(workflowMatch, dir+"/*.md")
		}
	}
	if len(workflowMatch) == 0 {
		return nil, nil
	}
	var types []*Type
	for _, b := range []struct {
		name, schema, folder string
		match                []string
		filename             string
	}{
		{WorkflowType, workflowSchema, cmp.Or(admin, open), workflowMatch, "kebab"},
		{RequestType, requestSchema, open + "/" + RequestsFolder, []string{open + "/" + RequestsFolder + "/*.md"}, "dated"},
	} {
		if b.name == RequestType && open == "" {
			continue
		}
		var s map[string]any
		if err := yaml.Unmarshal([]byte(b.schema), &s); err != nil {
			return nil, err
		}
		types = append(types, &Type{Name: b.name, Folder: b.folder, Match: b.match, Priority: 100, Filename: b.filename, Schema: s, builtin: true})
	}
	return types, nil
}

// A Workflow is one workflow record: a command or a Starlark file, run by
// hand, on a schedule or on request, on any machine meeting its requirements
// or only on its host.
type Workflow struct {
	Vault    *Vault
	Name     string
	Path     string
	Title    string
	Schedule string // cron; "" for manual only
	Host     string
	Requires []string
	// Writes are globs naming the files a command's run may commit; nil for
	// whatever changed while it ran.
	Writes  []string
	Timeout time.Duration
	Command string
	Run     string
	Body    string
}

// Kind is "command" or "starlark".
func (w *Workflow) Kind() string {
	if w.Command != "" {
		return "command"
	}
	return "starlark"
}

// DefaultTimeout is how long a workflow may run when it names no timeout.
const DefaultTimeout = time.Hour

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Workflows reads the vault's workflows, by name. One that doesn't validate is
// left out; wiz validate reports it.
func (v *Vault) Workflows() ([]*Workflow, error) {
	paths, err := files(v.Root)
	if err != nil {
		return nil, err
	}
	return v.workflowsIn(paths)
}

// workflowsIn reads the workflows among the vault's files at paths.
func (v *Vault) workflowsIn(paths []string) ([]*Workflow, error) {
	out, _, err := v.readWorkflows(paths)
	return out, err
}

// UnreadableWorkflows gives, by path, what is wrong with each workflow file
// Workflows leaves out, which therefore never runs.
func (v *Vault) UnreadableWorkflows() (map[string][]string, error) {
	paths, err := files(v.Root)
	if err != nil {
		return nil, err
	}
	_, broken, err := v.readWorkflows(paths)
	return broken, err
}

// readWorkflows reads the workflows among the vault's files at paths, and
// gives what is wrong with each one that can't be run, by path.
func (v *Vault) readWorkflows(paths []string) ([]*Workflow, map[string][]string, error) {
	var out []*Workflow
	broken := map[string][]string{}
	for _, p := range paths {
		if v.TypeOf(p) != WorkflowType {
			continue
		}
		w, msgs, err := v.readWorkflow(p)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case len(msgs) > 0:
			broken[p] = msgs
		case w != nil:
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b *Workflow) int { return strings.Compare(a.Name, b.Name) })
	return out, broken, nil
}

// Workflow finds the workflow called name.
func (v *Vault) Workflow(name string) (*Workflow, error) {
	all, err := v.Workflows()
	if err != nil {
		return nil, err
	}
	return v.workflowNamed(all, name)
}

// workflowNamed finds the workflow called name among all the vault's.
func (v *Vault) workflowNamed(all []*Workflow, name string) (*Workflow, error) {
	for _, w := range all {
		if w.Name == name {
			return w, nil
		}
	}
	var names []string
	for _, w := range all {
		names = append(names, w.Name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("the %s vault has no workflows", v.Name())
	}
	return nil, fmt.Errorf("the %s vault has no workflow %q; it has %s", v.Name(), name, strings.Join(names, ", "))
}

// readWorkflow reads the workflow at p, with what is wrong with it beyond
// its schema.
func (v *Vault) readWorkflow(p string) (*Workflow, []string, error) {
	data, err := os.ReadFile(v.Abs(p))
	if err != nil {
		return nil, nil, err
	}
	w, msgs := v.parseWorkflow(p, data)
	return w, msgs, nil
}

// parseWorkflow is readWorkflow for a workflow file holding data.
func (v *Vault) parseWorkflow(p string, data []byte) (*Workflow, []string) {
	fm, body, err := splitFrontmatter(data)
	if err != nil {
		return nil, []string{err.Error()}
	}
	w := &Workflow{Vault: v, Name: strings.TrimSuffix(path.Base(p), ".md"), Path: p, Title: title(fm, body),
		Host: fmString(fm, "host"), Requires: fmStrings(fm["requires"]), Writes: fmStrings(fm["writes"]), Command: fmString(fm, "command"),
		Run: fmString(fm, "run"), Body: strings.TrimLeft(string(body), "\n"), Timeout: DefaultTimeout}
	if _, specified := fm["writes"]; specified && w.Writes == nil {
		w.Writes = []string{}
	}
	var msgs []string
	if trigger, ok := fm["trigger"].(map[string]any); ok {
		w.Schedule = fmString(trigger, "schedule")
		if w.Schedule == "" && trigger["manual"] != true {
			msgs = append(msgs, "`trigger` should be { schedule: \"<cron>\" } or { manual: true }")
		}
		if w.Schedule != "" && trigger["manual"] == true {
			msgs = append(msgs, "`trigger` should have a schedule or be manual, not both")
		}
	} else {
		msgs = append(msgs, "has no `trigger`; add { schedule: \"<cron>\" } or { manual: true }")
	}
	if w.Schedule != "" {
		if _, err := cronParser.Parse(w.Schedule); err != nil {
			msgs = append(msgs, fmt.Sprintf("`trigger.schedule` %q isn't a cron schedule: %v", w.Schedule, err))
		}
	}
	if t := fmString(fm, "timeout"); t != "" {
		if d, err := time.ParseDuration(t); err == nil {
			w.Timeout = d
		}
	}
	admin := strings.Trim(v.Config.Workflows.Admin, "/")
	switch {
	case w.Command != "" && w.Run != "":
		msgs = append(msgs, "has both `command` and `run`; a workflow is one or the other")
	case w.Command == "" && w.Run == "":
		msgs = append(msgs, "has neither `command` nor `run`; say what it runs")
	case w.Command != "" && (admin == "" || path.Dir(p) != admin):
		msgs = append(msgs, fmt.Sprintf("is a command workflow, which only an admin may add, so it belongs in %s/", cmp.Or(admin, "the vault's admin workflows folder")))
	case w.Run != "":
		if len(w.Requires) > 0 || w.Host != "" {
			msgs = append(msgs, "is a Starlark workflow, which runs anywhere, so it takes no `requires` or `host`")
		}
		if w.Writes != nil {
			msgs = append(msgs, "is a Starlark workflow, which commits exactly what it writes, so it takes no `writes`")
		}
		if strings.Contains(w.Run, "/") || !strings.HasSuffix(w.Run, ".star") {
			msgs = append(msgs, fmt.Sprintf("`run` should be a .star file beside the workflow, not %q", w.Run))
		} else if _, err := os.Stat(v.Abs(path.Join(path.Dir(p), w.Run))); err != nil {
			msgs = append(msgs, fmt.Sprintf("runs %s, which isn't beside it", w.Run))
		}
	}
	for _, g := range w.Writes {
		if !doublestar.ValidatePattern(g) {
			msgs = append(msgs, fmt.Sprintf("`writes` has %q, which isn't a glob", g))
		}
	}
	return w, msgs
}

// MayCommit reports whether a command's run may commit the file at p:
// always, unless the workflow names its writes and none matches.
func (w *Workflow) MayCommit(p string) bool {
	return w.Writes == nil || slices.ContainsFunc(w.Writes, func(g string) bool { return match(g, p) })
}

// Next is when the workflow is next due after last, or the zero time for one
// that never runs on a schedule.
func (w *Workflow) Next(last time.Time) time.Time {
	if w.Schedule == "" {
		return time.Time{}
	}
	s, err := cronParser.Parse(w.Schedule)
	if err != nil {
		return time.Time{}
	}
	return s.Next(last)
}

// Unavailable says why the workflow can't run on this machine, or "".
func (w *Workflow) Unavailable(host string, lookPath func(string) (string, error)) string {
	if w.Host != "" && !strings.EqualFold(w.Host, host) {
		return "runs on " + w.Host
	}
	var missing []string
	for _, r := range w.Requires {
		if _, err := lookPath(r); err != nil {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		return fmt.Sprintf("needs %s, not available here", strings.Join(missing, ", "))
	}
	return ""
}
