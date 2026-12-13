package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benswift/wiz-engine/internal/vault"
	"github.com/benswift/wiz-engine/internal/workflow"
)

// workflowVaults is twoVaults with a state folder of its own and the notes
// vault holding command workflows, one of them for this machine only.
func workflowVaults(t *testing.T, notes map[string]string) (lxRoot, notesRoot string) {
	t.Helper()
	t.Setenv(workflow.StateEnv, t.TempDir())
	files := map[string]string{
		"workflows/commands/stamp.md": "---\ntitle: Write a stamp\ntrigger: {schedule: \"0 * * * *\"}\n" +
			"command: sh -c 'printf \"# Stamp\\n%s %s%s\\n\" \"$WIZ_VAULT\" \"$WIZ_WORKFLOW\" \"$WIZ_ARG_EXTRA\" > stamp.md; cat'\n---\nfrom the body\n",
		"workflows/commands/fail.md": "---\ntitle: Fail\ntrigger: {manual: true}\ncommand: sh -c 'echo going wrong; exit 3'\n---\n",
		"workflows/commands/here.md": "---\ntitle: Only here\ntrigger: {manual: true}\nhost: " + workflow.Host() +
			"\ncommand: sh -c 'echo \"# Here\" > here.md'\n---\n",
		"workflows/commands/elsewhere.md": "---\ntitle: Elsewhere\ntrigger: {manual: true}\nhost: nowhere-else\ncommand: \"true\"\n---\n",
		"workflows/commands/typeset.md":   "---\ntitle: Typeset\ntrigger: {manual: true}\nrequires: [no-such-program-xyz]\ncommand: no-such-program-xyz\n---\n",
	}
	maps.Copy(files, notes)
	lxRoot, notesRoot = twoVaults(t, nil, files)
	for _, root := range []string{lxRoot, notesRoot} {
		gitIn(t, root, "config", "user.name", "test")
		gitIn(t, root, "config", "user.email", "test@example.com")
	}
	return lxRoot, notesRoot
}

func TestWorkflowsValidate(t *testing.T) {
	workflowVaults(t, map[string]string{
		"workflows/sneaky.md":                    "---\ntitle: Sneaky\ntrigger: {manual: true}\ncommand: rm -rf x\n---\n",
		"workflows/commands/both.md":             "---\ntitle: Both\ntrigger: {manual: true}\ncommand: \"true\"\nrun: both.star\n---\n",
		"workflows/commands/bad-cron.md":         "---\ntitle: Bad cron\ntrigger: {schedule: \"every day\"}\ncommand: \"true\"\n---\n",
		"workflows/commands/extra.md":            "---\ntitle: Extra\ntrigger: {manual: true}\ncommand: \"true\"\nmodel: sonnet\n---\n",
		"workflows/escape.md":                    "---\ntitle: Escape\ntrigger: {manual: true}\nrun: ../escape.star\n---\n",
		"workflows/requests/2026-10-29-ghost.md": "---\ntitle: Run ghost\nworkflow: ghost\nstatus: open\n---\n",
	})
	if _, err := wiz(t, "", "run", "notes", "escape"); err == nil || !strings.Contains(err.Error(), "no workflow \"escape\"") {
		t.Errorf("a workflow with a path in run shouldn't load: %v", err)
	}
	got, err := wiz(t, "", "validate", "notes")
	if !errors.Is(err, errProblems) {
		t.Fatalf("want problems, got %v", err)
	}
	for _, want := range []string{
		"[[workflows/sneaky]]: is a command workflow, which only an admin may add, so it belongs in workflows/commands/",
		"[[workflows/commands/both]]: has both `command` and `run`",
		"[[workflows/commands/bad-cron]]: `trigger.schedule` \"every day\" isn't a cron schedule",
		"[[workflows/commands/extra]]: `model` isn't a known field",
		"[[workflows/requests/2026-10-29-ghost]]: asks for the workflow \"ghost\", which doesn't exist",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	for _, clean := range []string{"stamp", "fail", "here", "elsewhere", "typeset"} {
		if strings.Contains(got, "workflows/commands/"+clean+"]]") {
			t.Errorf("%s should be valid:\n%s", clean, got)
		}
	}
}

func TestRunAndDue(t *testing.T) {
	_, root := workflowVaults(t, nil)

	listed := mustWiz(t, "", "workflows", "notes")
	for _, want := range []string{
		"notes:stamp\tcommand sh -c", "at 0 * * * *, anywhere; never run here; due now",
		"notes:elsewhere\tcommand true, manual, on nowhere-else; unavailable: runs on nowhere-else",
		"notes:typeset\tcommand no-such-program-xyz, manual, anywhere; unavailable: needs no-such-program-xyz, not available here",
	} {
		if !strings.Contains(listed, want) {
			t.Errorf("workflows lacks %q:\n%s", want, listed)
		}
	}

	// A run gets the body on stdin and the vault in its environment, logs
	// its output and commits what it wrote, alone.
	if err := os.WriteFile(filepath.Join(root, "draft.md"), []byte("# Draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := mustWiz(t, "", "run", "notes", "stamp", "extra=!")
	if !strings.Contains(got, "from the body") || !strings.Contains(got, "committed stamp.md") {
		t.Errorf("run: %q", got)
	}
	if s := read(t, filepath.Join(root, "stamp.md")); s != "# Stamp\nnotes stamp!\n" {
		t.Errorf("stamp.md: %q", s)
	}
	if log := gitIn(t, root, "log", "-1", "--name-only", "--format=%s"); log != "stamp: run\n\nstamp.md\n" {
		t.Errorf("the run's commit: %q", log)
	}
	if status := gitIn(t, root, "status", "--porcelain"); status != "?? draft.md\n" {
		t.Errorf("an edit that was already there stays uncommitted: %q", status)
	}

	for _, c := range []struct{ name, want string }{
		{"elsewhere", "elsewhere runs on nowhere-else; ask it to run there with wiz job notes elsewhere"},
		{"typeset", "typeset needs no-such-program-xyz, not available here"},
	} {
		if _, err := wiz(t, "", "run", "notes", c.name); err == nil || err.Error() != c.want {
			t.Errorf("run %s: got %v, want %q", c.name, err, c.want)
		}
	}
	got, err := wiz(t, "", "run", "notes", "fail")
	if !errors.Is(err, errProblems) || !strings.Contains(got, "fail failed: sh exited 3") || !strings.Contains(got, "going wrong") {
		t.Errorf("a failing run: %v %q", err, got)
	}

	// Due runs the scheduled workflow (no remote, so syncing fails and
	// nothing runs), then, with a remote, runs it once per slot.
	if _, err := wiz(t, "", "due", "notes"); !errors.Is(err, errProblems) {
		t.Errorf("due with no remote should fail on syncing, got %v", err)
	}
	remote := filepath.Join(t.TempDir(), "notes.git")
	gitIn(t, root, "clone", "-q", "--bare", root, remote)
	gitIn(t, root, "remote", "add", "origin", remote)
	gitIn(t, root, "fetch", "-q", "origin")
	gitIn(t, root, "branch", "-q", "-u", "origin/main")
	if err := os.Remove(filepath.Join(root, "draft.md")); err != nil {
		t.Fatal(err)
	}
	got = mustWiz(t, "", "due", "notes")
	if !strings.Contains(got, "notes:stamp ok") {
		t.Errorf("due should run stamp: %q", got)
	}
	if got := mustWiz(t, "", "due", "notes"); got != "" {
		t.Errorf("within the same hour nothing is due: %q", got)
	}
	stopClock(t, time.Date(2026, 10, 29, 10, 0, 0, 0, time.UTC))
	if got := mustWiz(t, "", "due", "notes"); !strings.Contains(got, "notes:stamp ok") {
		t.Errorf("the next hour, stamp is due again: %q", got)
	}
}

// writesWhen is where a run's output goes, which calls then at its first write.
type writesWhen struct {
	bytes.Buffer
	then func()
}

func (w *writesWhen) Write(p []byte) (int, error) {
	if w.then != nil {
		w.then()
		w.then = nil
	}
	return w.Buffer.Write(p)
}

func TestAStarlarkRunCommitsOnlyWhatItWrote(t *testing.T) {
	_, root := workflowVaults(t, map[string]string{
		"workflows/report.md":   "---\ntitle: Report\ntrigger: {manual: true}\nrun: report.star\n---\n",
		"workflows/report.star": "def main(ctx):\n    print(\"running\")\n    ctx.add(\"task\", {\"title\": \"From the run\", \"status\": \"open\"})\n",
	})
	// Someone edits a file while the workflow runs.
	out := &writesWhen{then: func() { writeFile(t, filepath.Join(root, "theirs.md"), "# Theirs\n") }}
	if err := run([]string{"run", "notes", "report"}, strings.NewReader(""), out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if log := gitIn(t, root, "log", "-1", "--name-only", "--format=%s"); log != "report: run\n\ntasks/2026-10-29-from-the-run.md\n" {
		t.Errorf("the run's commit: %q", log)
	}
	if status := gitIn(t, root, "status", "--porcelain"); status != "?? theirs.md\n" {
		t.Errorf("the edit made meanwhile should stay uncommitted: %q", status)
	}
}

func TestDueFailsForWhatShouldRunHereAndCant(t *testing.T) {
	_, root := workflowVaults(t, map[string]string{
		"workflows/commands/needs.md": "---\ntitle: Needs\ntrigger: {schedule: \"0 * * * *\"}\nhost: " + workflow.Host() +
			"\nrequires: [no-such-program-xyz]\ncommand: no-such-program-xyz\n---\n",
		// Scheduled for another machine, and needing nothing here: neither is this machine's to report.
		"workflows/commands/theirs.md": "---\ntitle: Theirs\ntrigger: {schedule: \"0 * * * *\"}\nhost: nowhere-else\nrequires: [no-such-program-xyz]\ncommand: \"true\"\n---\n",
		"workflows/commands/both.md":   "---\ntitle: Both\ntrigger: {manual: true}\ncommand: \"true\"\nrun: both.star\n---\n",
	})
	remote := filepath.Join(t.TempDir(), "notes.git")
	gitIn(t, root, "clone", "-q", "--bare", root, remote)
	gitIn(t, root, "remote", "add", "origin", remote)
	gitIn(t, root, "fetch", "-q", "origin")
	gitIn(t, root, "branch", "-q", "-u", "origin/main")

	got, err := wiz(t, "", "due", "notes")
	if !errors.Is(err, errProblems) {
		t.Fatalf("due: %v\n%s", err, got)
	}
	for _, want := range []string{
		"FAILED notes: needs is scheduled to run here and can't: it needs no-such-program-xyz, not available here",
		"FAILED notes: the workflow at workflows/commands/both.md can't be read, so it never runs: ",
		"notes:stamp ok",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("due lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "theirs") {
		t.Errorf("due reported another machine's workflow:\n%s", got)
	}
	// Nothing was stamped, so both are named at every poll until put right.
	got, _ = wiz(t, "", "due", "notes")
	if !strings.Contains(got, "needs is scheduled") || !strings.Contains(got, "both.md can't be read") {
		t.Errorf("a second due in the hour:\n%s", got)
	}
}

// A scheduled workflow that failed isn't run again until its next slot, and
// stays a failure of due until a run of it succeeds: a poll with nothing to
// run hasn't mended it.
func TestAFailedScheduledRunStaysAFailureUntilARunSucceeds(t *testing.T) {
	_, root := workflowVaults(t, map[string]string{
		"workflows/commands/flaky.md": "---\ntitle: Flaky\ntrigger: {schedule: \"0 * * * *\"}\n" +
			"command: sh -c 'test -e mended || { echo going wrong; exit 3; }'\n---\n",
	})
	remote := filepath.Join(t.TempDir(), "notes.git")
	gitIn(t, root, "clone", "-q", "--bare", root, remote)
	gitIn(t, root, "remote", "add", "origin", remote)
	gitIn(t, root, "fetch", "-q", "origin")
	gitIn(t, root, "branch", "-q", "-u", "origin/main")
	stopClock(t, time.Date(2026, 10, 29, 9, 5, 0, 0, time.UTC))

	got, err := wiz(t, "", "due", "notes")
	if !errors.Is(err, errProblems) || !strings.Contains(got, "notes:flaky failed") || !strings.Contains(got, "FAILED notes: flaky failed: sh exited 3") {
		t.Fatalf("the failing run: %v\n%s", err, got)
	}
	type report struct {
		Ran      []map[string]string `json:"ran"`
		Failures []map[string]string `json:"failures"`
	}
	var rep report
	out, err := wiz(t, "", "due", "notes", "-json")
	if !errors.Is(err, errProblems) {
		t.Errorf("a poll with nothing to run, after a failure: %v", err)
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Ran) != 0 || len(rep.Failures) != 1 {
		t.Fatalf("due -json: %v\n%s", err, out)
	}
	if f := rep.Failures[0]; f["vault"] != "notes" || f["workflow"] != "flaky" ||
		!strings.HasPrefix(f["message"], "since 2026-10-29 09:05, and not run again yet: flaky failed: sh exited 3") {
		t.Errorf("the standing failure: %v", f)
	}

	// A run by hand that succeeds mends it; so would the next slot's.
	if err := os.WriteFile(filepath.Join(root, "mended"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mustWiz(t, "", "run", "notes", "flaky")
	rep = report{}
	if err := json.Unmarshal([]byte(mustWiz(t, "", "due", "notes", "-json")), &rep); err != nil || len(rep.Failures) != 0 {
		t.Errorf("due after the mend: %v %v", rep, err)
	}
}

// A command workflow that names its writes commits only those: a change
// elsewhere while it ran, which could as well be someone's edit, is left.
func TestACommandRunCommitsOnlyWithinItsWrites(t *testing.T) {
	_, root := workflowVaults(t, map[string]string{
		"workflows/commands/preview.md": "---\ntitle: Preview\ntrigger: {manual: true}\nwrites: []\ncommand: sh -c 'echo preview > preview.md'\n---\n",
		"workflows/commands/report.md": "---\ntitle: Report\ntrigger: {manual: true}\nwrites: [\"notes/**\"]\n" +
			"command: sh -c 'mkdir -p notes; echo \"# Report\" > notes/2026-10-29-report.md; echo \"# Draft\" > draft.md'\n---\n",
		"workflows/sum.md":           "---\ntitle: Sum\ntrigger: {manual: true}\nwrites: [\"notes/**\"]\nrun: sum.star\n---\n",
		"workflows/sum.star":         "def main(ctx):\n    return \"\"\n",
		"workflows/commands/glob.md": "---\ntitle: Glob\ntrigger: {manual: true}\nwrites: [\"notes/[\"]\ncommand: \"true\"\n---\n",
	})
	if got := mustWiz(t, "", "run", "notes", "report"); !strings.Contains(got, "committed notes/2026-10-29-report.md\n") {
		t.Errorf("run report: %q", got)
	}
	if status := gitIn(t, root, "status", "--porcelain"); status != "?? draft.md\n" {
		t.Errorf("a change outside writes should stay uncommitted: %q", status)
	}
	mustWiz(t, "", "run", "notes", "preview")
	if status := gitIn(t, root, "status", "--porcelain"); status != "?? draft.md\n?? preview.md\n" {
		t.Errorf("writes: [] left %q", status)
	}
	got, _ := wiz(t, "", "validate", "notes")
	for _, want := range []string{"commits exactly what it writes, so it takes no `writes`", "`writes` has \"notes/[\", which isn't a glob"} {
		if !strings.Contains(got, want) {
			t.Errorf("validate lacks %q:\n%s", want, got)
		}
	}
}

func TestJobRequestsARun(t *testing.T) {
	_, root := workflowVaults(t, nil)
	remote := filepath.Join(t.TempDir(), "notes.git")
	gitIn(t, root, "clone", "-q", "--bare", root, remote)
	gitIn(t, root, "remote", "add", "origin", remote)
	gitIn(t, root, "fetch", "-q", "origin")
	gitIn(t, root, "branch", "-q", "-u", "origin/main")

	if _, err := wiz(t, "", "job", "notes", "stamp"); err == nil || !strings.Contains(err.Error(), "runs on any machine") {
		t.Errorf("a workflow with no host can't be asked for: %v", err)
	}
	got := mustWiz(t, "", "job", "notes", "here")
	if !strings.Contains(got, "wrote notes:workflows/requests/2026-10-29-here.md") || !strings.Contains(got, "Shared successfully") {
		t.Fatalf("job: %q", got)
	}
	if shared := gitIn(t, remote, "show", "main:workflows/requests/2026-10-29-here.md"); !strings.Contains(shared, "workflow: here\nstatus: open") {
		t.Errorf("the request should be shared: %q", shared)
	}
	got = mustWiz(t, "", "due", "notes")
	if !strings.Contains(got, "notes:here (asked in workflows/requests/2026-10-29-here.md) ok") {
		t.Errorf("due should run the request: %q", got)
	}
	if shared := gitIn(t, remote, "show", "main:workflows/requests/2026-10-29-here.md"); !strings.Contains(shared, "status: done") {
		t.Errorf("the request should be closed and shared: %q", shared)
	}
	if shared := gitIn(t, remote, "show", "main:here.md"); shared != "# Here\n" {
		t.Errorf("the run's output should be shared: %q", shared)
	}
	// A second request that day takes the next free name.
	if got := mustWiz(t, "", "job", "notes", "here"); !strings.Contains(got, "wrote notes:workflows/requests/2026-10-29-here-2.md") {
		t.Errorf("a second job: %q", got)
	}
}

func TestDueGetsRequestsSharedElsewhere(t *testing.T) {
	_, root := workflowVaults(t, nil)
	remote := filepath.Join(t.TempDir(), "notes.git")
	gitIn(t, root, "clone", "-q", "--bare", root, remote)
	gitIn(t, root, "remote", "add", "origin", remote)
	gitIn(t, root, "fetch", "-q", "origin")
	gitIn(t, root, "branch", "-q", "-u", "origin/main")
	mustWiz(t, "", "due", "notes") // runs the stamp workflow, so nothing else is due

	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, root, "clone", "-q", remote, other)
	request := "workflows/requests/2026-10-29-here.md"
	if err := os.MkdirAll(filepath.Join(other, "workflows/requests"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, request), []byte("---\ntitle: Run here\nworkflow: here\nstatus: open\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, other, "add", request)
	gitIn(t, other, "-c", "user.name=ann", "-c", "user.email=ann@example.com", "commit", "-qm", "ask")
	gitIn(t, other, "push", "-q", "origin", "main")

	got := mustWiz(t, "", "due", "notes")
	if !strings.Contains(got, "notes:here (asked in "+request+") ok") {
		t.Errorf("due should get and run a request shared from another clone: %q", got)
	}
}

func TestOverlappingDue(t *testing.T) {
	_, root := workflowVaults(t, nil)
	v, err := vault.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := v.LockDue()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	got, err := wiz(t, "", "due", "notes", "-json")
	if !errors.Is(err, errProblems) || !strings.Contains(got, "already running") {
		t.Fatalf("second poll: %v %s", err, got)
	}
}

// Run the files people copy from wiz help vault.
func TestBlockedTasksExample(t *testing.T) {
	example := func(name string) string {
		_, rest, ok := strings.Cut(vaultHelp, "`"+name+"`\n\n```")
		if !ok {
			t.Fatalf("missing example %s", name)
		}
		_, rest, _ = strings.Cut(rest, "\n")
		code, _, _ := strings.Cut(rest, "```")
		return code
	}
	_, root := twoVaults(t, nil, map[string]string{
		"workflows/blocked-tasks.md":   example("blocked-tasks.md"),
		"workflows/blocked-tasks.star": example("blocked-tasks.star"),
		"tasks/2026-10-01-a.md":        "---\ntitle: Unblocked\nstatus: open\n---\n",
	})
	t.Setenv(workflow.StateEnv, t.TempDir())
	t.Chdir(root)
	mustWiz(t, "", "validate")
	if got := mustWiz(t, "", "run", "blocked-tasks"); got != "No blocked tasks.\n" {
		t.Fatal(got)
	}
	for _, name := range []string{"Zulu", "Alpha"} {
		writeFile(t, filepath.Join(root, "tasks", "2026-10-01-"+strings.ToLower(name)+".md"), "---\ntitle: "+name+"\nstatus: blocked\n---\n")
	}
	if got := mustWiz(t, "", "run", "blocked-tasks"); got != "- Alpha (tasks/2026-10-01-alpha.md)\n- Zulu (tasks/2026-10-01-zulu.md)\n" {
		t.Fatal(got)
	}
}
