package vault

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain keeps the tests' Git away from the developer's own config.
func TestMain(m *testing.M) {
	config, err := filepath.Abs("../../testdata/gitconfig")
	if err == nil {
		err = errors.Join(os.Setenv("GIT_CONFIG_GLOBAL", config), os.Setenv("GIT_CONFIG_NOSYSTEM", "1"))
	}
	if err != nil {
		panic(err)
	}
	m.Run()
}

// newVault makes a Git repo holding the lx fixture's config and types plus
// the given files.
func newVault(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range fixtureFiles(t) {
		data, err := os.ReadFile(filepath.Join("../../testdata/lx", f))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := files[f]; !ok {
			files[f] = string(data)
		}
	}
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, root, "init", "-q", "-b", "main")
	return root
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=" + gitEmail(args)}, gitArgs(args)...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// gitEmail lets a test commit as someone: a leading "as:<email>" argument.
func gitEmail(args []string) string {
	if e, ok := strings.CutPrefix(args[0], "as:"); ok {
		return e
	}
	return "test@example.com"
}

func gitArgs(args []string) []string {
	if strings.HasPrefix(args[0], "as:") {
		return args[1:]
	}
	return args
}

// messages returns the problems for path p.
func messages(problems []Problem, p string) []string {
	var out []string
	for _, pr := range problems {
		if pr.Path == p {
			out = append(out, pr.Message)
		}
	}
	return out
}

func assertProblem(t *testing.T, problems []Problem, p, fragment string) {
	t.Helper()
	if !slices.ContainsFunc(messages(problems, p), func(m string) bool { return strings.Contains(m, fragment) }) {
		t.Errorf("%s: no problem mentioning %q; got %q", p, fragment, messages(problems, p))
	}
}

// fixtureFiles lists the lx fixture's config and type files.
func fixtureFiles(t *testing.T) []string {
	t.Helper()
	types, err := filepath.Glob("../../testdata/lx/_types/*.md")
	if err != nil || len(types) == 0 {
		t.Fatalf("finding the fixture's types: %v", err)
	}
	out := []string{ConfigFile}
	for _, f := range types {
		out = append(out, TypesFolder+"/"+filepath.Base(f))
	}
	return out
}

// open opens the vault at root.
func open(t *testing.T, root string) *Vault {
	t.Helper()
	v, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func validate(t *testing.T, root string) []Problem {
	t.Helper()
	problems, err := open(t, root).Validate(time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return problems
}

func TestWellFormedVaultHasNoProblems(t *testing.T) {
	t.Parallel()
	root := newVault(t, map[string]string{
		"people/kit-marlowe.md": "---\ntitle: Kit Marlowe\nworks_for: [\"[[orgs/anu]]\"]\n---\n",
		"orgs/anu.md":           "# ANU\n",
		"deliveries/2026-10-16-acme-workshop.md": "---\ntitle: Acme workshop\nstatus: confirmed\nstart_date: 2026-11-02\n" +
			"organizer: \"[[orgs/anu]]\"\nperformer: [\"[[people/kit-marlowe]]\"]\nattendance:\nrevenue: 0\n---\n" +
			"Notes about [[people/kit-marlowe|Kit]], not `[[code]]`.\n",
		"tasks/2026-10-16-send-invoice.md": "---\ntitle: Send invoice\nstatus: open\ndelivery: \"[[deliveries/2026-10-16-acme-workshop]]\"\n---\n",
		"notes/2026-10-16-call.md":         "---\ntitle: Call\nabout: [\"[[people/kit-marlowe]]\", \"[[deliveries/2026-10-16-acme-workshop]]\"]\n---\n![[files/plan.xlsx]]\n",
		"deliveries/2024-02-16-public-talk.md": "---\ntitle: Public talk\nstatus: delivered\nstart_date: 2024-02-16\n" +
			"organizer: \"[[orgs/anu]]\"\nsource: [\"[[archive/events/public-talk-brief]]\", \"SharePoint: 04- Events and Conferences/2024\", \"<abc@example.com>\"]\n---\n",
		"_mail/2024/02/2024-02-01-talk-booking-1a2b3c4d.md": "---\ntitle: Talk booking\nmessage_id: <abc@example.com>\n---\n",
		"archive/events/public-talk-brief.md": "---\ntitle: Public talk brief\nsource: \"SharePoint: 04- Events and Conferences/2024/brief.docx\"\n" +
			"date_modified: 2024-02-01\nencoding_format: docx\n---\n",
		"files/plan.xlsx":                           "\x00binary",
		"files/.gitkeep":                            "",
		"admin/templates/task.md":                   "---\ntitle: New task\nstatus: open # open or done\nagent: # e.g. \"[[people/sam-turner]]\"\n---\n",
		"admin/backlog/tasks/task-1 - Some Task.md": "# Not a record\n",
	})
	if problems := validate(t, root); len(problems) > 0 {
		t.Errorf("expected no problems, got %v", problems)
	}
}

func TestReportsWhatDoesNotFit(t *testing.T) {
	t.Parallel()
	lt, gt := strings.Repeat("<", 7), strings.Repeat(">", 7)
	root := newVault(t, map[string]string{
		"admin/templates/delivery.md":                "---\ntitle: New delivery\nstatus: enquiry\n---\n",
		"deliveries/2026-10-16-bad.md":               "---\ntitle: Bad\nstatus: booked\nrevenue: \"1,200\"\nstart_date: next week\norganiser: \"[[orgs/acme]]\"\n---\n",
		"deliveries/2026-10-17-untitled.md":          "---\ntitle: New delivery\nstatus: enquiry\n---\n",
		"tasks/send-invoice.md":                      "---\ntitle: Send invoice\nagent: \"[[sam-turner]]\"\n---\n",
		"people/sam-turner.md":                       "---\ntitle: Sam Turner\nworks_for: [\"[[orgs/missing]]\"]\n---\n",
		"people/Kit Marlowe.md":                      "---\ntitle: Kit\n---\n",
		"notes/2026-13-40-call.md":                   "---\ntitle: Call\n---\n" + lt + " HEAD\nmine\n=======\ntheirs\n" + gt + " x\n",
		"notes/2026-10-16-call (conflicted copy).md": "---\ntitle: Call\n---\n",
		"orgs/acme.md":                               "---\ntitle: Acme\nurl: [unclosed\n---\n",
		"projects/acme.md":                           "---\ntitle: Acme project\n---\n",
		"docs/plan.md":                               "No title here\n",
		"deliveries/2026-10-18-cites-mail.md":        "---\ntitle: Cites mail\nsource: [\"<missing@example.com>\"]\n---\n",
		"orgs/garbled.md":                            "---\ntitle: Garbled\nsource: [\"[[archive/org-charts/['Sam Turner']]]\"]\n---\n",
		"orgs/unclosed.md":                           "---\ntitle: Unclosed\n---\nSee [[people/sam-turner.\n",
		"deliveries/2026-11-20-by-event.md":          "---\ntitle: By event\n---\n",
		"tasks/2026-11-01-by-deadline.md":            "---\ntitle: By deadline\n---\n",
		"notes/2026-11-02-agenda.md":                 "---\ntitle: Agenda\n---\n",
		"deliveries/2026-10-19-counts.md":            "---\ntitle: Counts\nattendance: lots\n---\n",
		"orgs/contact.md":                            "---\ntitle: Contact\nurl: example.org\nemail: nobody\n---\n",
		"people/ann-lee.md":                          "---\ntitle: Ann Lee\nworks_for: \"[[orgs/contact]]\"\n---\n",
		"docs/about.md":                              "---\ntitle: About\nabout: [3]\n---\n",
	})
	problems := validate(t, root)
	for _, c := range []struct{ path, fragment string }{
		{"deliveries/2026-10-16-bad.md", "`status` should be one of enquiry, confirmed, delivered, cancelled"},
		{"deliveries/2026-10-16-bad.md", "`revenue` should be a number of dollars"},
		{"deliveries/2026-10-16-bad.md", "`start_date` should be a date"},
		{"deliveries/2026-10-16-bad.md", "`organiser` isn't a known field"},
		{"deliveries/2026-10-17-untitled.md", "still has the template's title"},
		{"tasks/send-invoice.md", "start with a date"},
		{"tasks/send-invoice.md", "write it with its folder, as `[[people/sam-turner]]`"},
		{"tasks/send-invoice.md", "`agent` should be a link to a record in people/"},
		{"people/sam-turner.md", "links to `orgs/missing`, which doesn't exist"},
		{"people/Kit Marlowe.md", "lowercase words joined by hyphens"},
		{"notes/2026-13-40-call.md", "isn't a real date"},
		{"notes/2026-13-40-call.md", "conflict markers"},
		{"notes/2026-10-16-call (conflicted copy).md", "leftover copy"},
		{"orgs/acme.md", "isn't valid YAML"},
		{"orgs/acme.md", "shares the filename acme.md"},
		{"projects/acme.md", "shares the filename acme.md"},
		{"docs/plan.md", "has no title"},
		{"deliveries/2026-10-18-cites-mail.md", "no message in _mail/ has that message_id"},
		{"orgs/garbled.md", "isn't a complete link"},
		{"orgs/unclosed.md", "isn't a complete link"},
		{"deliveries/2026-11-20-by-event.md", "dated by its first enquiry"},
		{"tasks/2026-11-01-by-deadline.md", "dated by when it was made"},
		{"deliveries/2026-10-19-counts.md", "`attendance` should be a whole number, not `\"lots\"`"},
		{"orgs/contact.md", "`url` should be a web address starting https://"},
		{"orgs/contact.md", "`email` should be an email address"},
		{"people/ann-lee.md", "`works_for` should be a list, each item a link to a record in orgs/"},
		{"docs/about.md", "`about` should be what it concerns: links to people, orgs, projects, deliveries or events, not `[3]`"},
	} {
		assertProblem(t, problems, c.path, c.fragment)
	}
	if m := messages(problems, "notes/2026-11-02-agenda.md"); len(m) > 0 {
		t.Errorf("a note may be dated ahead, got %q", m)
	}
	if m := messages(problems, "admin/templates/delivery.md"); len(m) > 0 {
		t.Errorf("template should pass, got %q", m)
	}
}

func TestReportsMissingRequiredFields(t *testing.T) {
	t.Parallel()
	task, err := os.ReadFile("../../testdata/lx/_types/task.md")
	if err != nil {
		t.Fatal(err)
	}
	strict := strings.Replace(string(task), "  required: [status]\n", "  required: [status, agent]\n  dependentRequired: {job: [due_date]}\n", 1)
	if strict == string(task) {
		t.Fatal("the fixture's task type no longer requires status")
	}
	root := newVault(t, map[string]string{
		TypesFolder + "/task.md":           strict,
		"people/sam-turner.md":             "---\ntitle: Sam Turner\n---\n",
		"admin/templates/task.md":          "---\ntitle: New task\nstatus: open\nagent: # e.g. \"[[people/sam-turner]]\"\n---\n",
		"tasks/2026-10-16-complete.md":     "---\ntitle: Complete\nstatus: open\nagent: \"[[people/sam-turner]]\"\n---\n",
		"tasks/2026-10-16-no-status.md":    "---\ntitle: No status\nagent: \"[[people/sam-turner]]\"\n---\n",
		"tasks/2026-10-16-blank-status.md": "---\ntitle: Blank status\nstatus:\nagent: \"[[people/sam-turner]]\"\n---\n",
		"tasks/2026-10-16-bare.md":         "---\ntitle: Bare\nstatus: later\n---\n",
		"tasks/2026-10-16-job.md":          "---\ntitle: Job\nstatus: open\nagent: \"[[people/sam-turner]]\"\njob: backup\n---\n",
	})
	problems := validate(t, root)
	for _, c := range []struct{ path, fragment string }{
		{"tasks/2026-10-16-no-status.md", "has no `status`; add it: open, blocked (held up by something outside the vault), done or cancelled (nobody will now do it)"},
		{"tasks/2026-10-16-blank-status.md", "has no `status`"},
		{"tasks/2026-10-16-bare.md", "has no `agent`; add it: a link to a record in people/"},
		{"tasks/2026-10-16-bare.md", "`status` should be open, blocked"},
		{"tasks/2026-10-16-job.md", "doesn't fit its type"},
	} {
		assertProblem(t, problems, c.path, c.fragment)
	}
	for _, p := range []string{"tasks/2026-10-16-complete.md", "admin/templates/task.md"} {
		if m := messages(problems, p); len(m) > 0 {
			t.Errorf("%s should pass, got %q", p, m)
		}
	}
	for _, ts := range open(t, root).Summaries() {
		if ts.Name != "task" {
			continue
		}
		for _, f := range ts.Fields {
			if want := f.Name == "status" || f.Name == "agent"; f.Required != want {
				t.Errorf("task field %s: required %v, want %v", f.Name, f.Required, want)
			}
		}
	}
}

func TestRequiredRole(t *testing.T) {
	t.Parallel()
	v := open(t, newVault(t, map[string]string{}))
	for p, want := range map[string]string{
		"notes/a.md":                  "",
		"AGENTS.md":                   "",
		".claude/skills/wiz/SKILL.md": "",
		"admin/jobs/report.typ":       "",
		"admin/templates/task.md":     "",
		".claude/settings.json":       "admin",
		"admin/tools/identities":      "admin",
		"admin/tools/schemas/x.json":  "admin",
		"_types/task.md":              "admin",
		"mdbase.yaml":                 "admin",
		"admin/tools/workflows/x.md":  "admin",
		"admin/workflows/x.md":        "",
		".gitignore":                  "admin",
		"_mail/t.md":                  "automation",
	} {
		if got := v.requiredRole(p); got != want {
			t.Errorf("requiredRole(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestCheckCommitsReportsChangesOutsideRole(t *testing.T) {
	t.Parallel()
	root := newVault(t, map[string]string{"AGENTS.md": "before roles existed\n"})
	gitRun(t, root, "as:sam@example.com", "add", ".")
	gitRun(t, root, "as:sam@example.com", "commit", "-qm", "init")
	if err := os.MkdirAll(filepath.Join(root, "admin/tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "admin/tools/identities"), []byte("admin ben@example.com\nautomation bot@example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "as:ben@example.com", "add", ".")
	gitRun(t, root, "as:ben@example.com", "commit", "-qm", "roles")
	write := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ email, path, content string }{
		{"sam@example.com", "people/sam-turner.md", "# Sam\n"},
		{"sam@example.com", "admin/tools/x", "x\n"},
		{"sam@example.com", "admin/jobs/report.typ", "x\n"},
		{"sam@example.com", "admin/tools/identities", "admin ben@example.com\nautomation bot@example.com\nadmin sam@example.com\n"},
		{"ben@example.com", "_mail/thread.md", "x\n"},
		{"bot@example.com", "_generated/problems.md", "x\n"},
		{"ben@example.com", "admin/x.md", "x\n"},
	} {
		write(c.path, c.content)
		gitRun(t, root, "as:"+c.email, "add", c.path)
		gitRun(t, root, "as:"+c.email, "commit", "-qm", c.path)
	}
	problems, err := open(t, root).CheckCommits("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range problems {
		got = append(got, p.Path)
	}
	slices.Sort(got)
	want := []string{"_mail/thread.md", "admin/tools/identities", "admin/tools/x"}
	if !slices.Equal(got, want) {
		t.Errorf("flagged %v, want %v", got, want)
	}
}

func TestReportLinksFilesThatExist(t *testing.T) {
	t.Parallel()
	root := newVault(t, map[string]string{"people/kit-marlowe.md": "---\ntitle: Kit Marlowe\n---\n"})
	report := Report(root, []Problem{
		{Path: "people/kit-marlowe.md", Message: "needs a fix"},
		{Path: "people/gone.md", Message: "was removed"},
	})
	for _, want := range []string{"- [[people/kit-marlowe]]: needs a fix\n", "- `people/gone.md`: was removed\n"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if clean := Report(root, nil); !strings.Contains(clean, "No problems found.") {
		t.Errorf("clean report should say so:\n%s", clean)
	}
}

func TestCheckStagedLimitsToPaths(t *testing.T) {
	lt := strings.Repeat("<", 7)
	root := newVault(t, map[string]string{"admin/tools/identities": "admin ben@example.com\n"})
	gitRun(t, root, "as:ben@example.com", "add", ".")
	gitRun(t, root, "as:ben@example.com", "commit", "-qm", "init")
	for p, content := range map[string]string{
		"admin/tools/x":       "x\n",
		"notes/2026-10-16.md": "++ not a header\n" + lt + " HEAD\n",
		"notes/heading.md":    "Title\n=======\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, root, "add", ".")
	t.Setenv("GIT_AUTHOR_EMAIL", "sam@example.com")
	all, err := open(t, root).CheckStaged()
	if err != nil {
		t.Fatal(err)
	}
	assertProblem(t, all, "admin/tools/x", "only be changed by an admin")
	assertProblem(t, all, "notes/2026-10-16.md", "conflict markers")
	if m := messages(all, "notes/heading.md"); len(m) > 0 {
		t.Errorf("a heading underline isn't a marker, got %q", m)
	}
	some, err := open(t, root).CheckStaged("notes/heading.md")
	if err != nil || len(some) > 0 {
		t.Errorf("checking only notes/heading.md: got %v, %v", some, err)
	}
}

// newClone makes a vault, pushes it to a bare remote and returns a clone of it
// and the remote.
func newClone(t *testing.T, files map[string]string) (clone, remote string) {
	t.Helper()
	root := newVault(t, files)
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-qm", "init")
	remote = filepath.Join(t.TempDir(), "remote.git")
	gitRun(t, root, "clone", "-q", "--bare", root, remote)
	clone = filepath.Join(t.TempDir(), "clone")
	gitRun(t, root, "clone", "-q", remote, clone)
	gitRun(t, clone, "config", "user.name", "Sam Turner")
	gitRun(t, clone, "config", "user.email", "sam@example.com")
	return clone, remote
}

func checkStatus(t *testing.T, checks []Check, name, status, fragment string) {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			if c.Status != status || !strings.Contains(c.Detail, fragment) {
				t.Errorf("%s: got %s %q, want %s mentioning %q", name, c.Status, c.Detail, status, fragment)
			}
			return
		}
	}
	t.Errorf("no %s check in %v", name, checks)
}

func TestCheckSetup(t *testing.T) {
	t.Parallel()
	clone, remote := newClone(t, map[string]string{"AGENTS.md": "x\n", "notes/a.md": "# A\n"})
	checks := open(t, clone).CheckSetup()
	checkStatus(t, checks, "identity", "ready", "Sam Turner <sam@example.com>")
	checkStatus(t, checks, "branch", "ready", "main")
	checkStatus(t, checks, "remote", "ready", "remote.git")
	checkStatus(t, checks, "upstream", "ready", "origin/main")
	checkStatus(t, checks, "project access", "ready", "fetched")
	checkStatus(t, checks, "in step", "ready", "up to date")
	checkStatus(t, checks, "guards", "attention", "wiz check -fix")
	checkStatus(t, checks, "location", "attention", "vaults"+string(filepath.Separator)+"wiz-lx")

	gitRun(t, clone, "branch", "--unset-upstream")
	checkStatus(t, open(t, clone).CheckSetup(), "upstream", "attention", "wiz check -fix")

	// A colleague shares a change, and this clone has one of its own.
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, clone, "clone", "-q", remote, other)
	if err := os.WriteFile(filepath.Join(other, "notes/a.md"), []byte("# A\ntheirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, other, "commit", "-qam", "theirs")
	gitRun(t, other, "push", "-q")
	if err := os.WriteFile(filepath.Join(clone, "notes/a.md"), []byte("# A\nmine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "commit", "-qam", "mine")
	if err := open(t, clone).FixSetup(); err != nil {
		t.Fatal(err)
	}
	checks = open(t, clone).CheckSetup()
	checkStatus(t, checks, "in step", "ready", "1 commit of yours not yet shared, 1 commit from colleagues")
	checkStatus(t, checks, "guards", "ready", "on")
	checkStatus(t, checks, "upstream", "ready", "origin/main")

	// Mid-rebase on the clash, then offline.
	_ = exec.CommandContext(t.Context(), "git", "-C", clone, "rebase", "origin/main").Run()
	gitRun(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	checks = open(t, clone).CheckSetup()
	checkStatus(t, checks, "unfinished work", "attention", "rebase was interrupted")
	checkStatus(t, checks, "branch", "attention", "not main")
	checkStatus(t, checks, "project access", "unverified", "couldn't fetch")
}

func TestPlacement(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	want := filepath.Join(home, "vaults", "wiz-lx")
	if err := os.MkdirAll(want, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		root, status string
		says         []string
	}{
		{want, "ready", nil},
		{filepath.Join(home, "wiz"), "attention", []string{"rather than " + want, "wiz vaults -add " + want}},
		{filepath.Join(home, "OneDrive - Australian National University", "wiz"), "attention", []string{"inside OneDrive", "wiz vaults -add " + want}},
	}
	// Windows lets only some accounts make symlinks.
	if link := filepath.Join(home, "lx"); os.Symlink(want, link) == nil {
		cases = append(cases, struct {
			root, status string
			says         []string
		}{link, "ready", nil})
	}
	for _, c := range cases {
		status, detail := placement(c.root, want)
		if status != c.status {
			t.Errorf("%s: %s %q, want %s", c.root, status, detail, c.status)
		}
		for _, s := range c.says {
			if !strings.Contains(detail, s) {
				t.Errorf("%s: %q should say %q", c.root, detail, s)
			}
		}
	}
}

func TestCloneState(t *testing.T) {
	t.Parallel()
	clone, remote := newClone(t, map[string]string{"notes/a.md": "# A\n"})
	if got := open(t, clone).CloneState(); !strings.Contains(got, "up to date with GitLab") {
		t.Errorf("fresh clone: %q", got)
	}
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, clone, "clone", "-q", remote, other)
	if err := os.WriteFile(filepath.Join(other, "notes/b.md"), []byte("# B\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, other, "add", ".")
	gitRun(t, other, "commit", "-qm", "b")
	gitRun(t, other, "push", "-q")
	gitRun(t, clone, "fetch", "-q")
	if err := os.WriteFile(filepath.Join(clone, "notes/c.md"), []byte("# C\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "notes/a.md"), []byte("# A\n\nmore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "commit", "-qam", "a")
	got := open(t, clone).CloneState()
	for _, want := range []string{"1 file changed and not yet shared: notes/c.md", "1 commit not yet shared",
		"1 commit from colleagues not yet incorporated"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

func TestGetLatest(t *testing.T) {
	t.Parallel()
	clone, remote := newClone(t, map[string]string{"notes/a.md": "# A\n", "notes/b.md": "# B\n"})
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, clone, "clone", "-q", remote, other)
	share := func(p, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(other, p), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, other, "commit", "-qam", p)
		gitRun(t, other, "push", "-q")
	}
	getLatest := func() *SyncResult {
		t.Helper()
		r, err := open(t, clone).GetLatest()
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// A colleague's change arrives; an uncommitted edit and an unshared commit
	// stay, and nothing is pushed.
	share("notes/a.md", "# A\ntheirs\n")
	if err := os.WriteFile(filepath.Join(clone, "notes/c.md"), []byte("# C\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "notes/b.md"), []byte("# B\nmine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "commit", "-qam", "mine")
	r := getLatest()
	if r.Status() != Latest+"GitLab" || !strings.Contains(r.String(), "incorporated 1 commit") {
		t.Fatalf("got %s", r)
	}
	if data, _ := os.ReadFile(filepath.Join(clone, "notes/a.md")); string(data) != "# A\ntheirs\n" {
		t.Errorf("a.md = %q", data)
	}
	if _, err := os.Stat(filepath.Join(clone, "notes/c.md")); err != nil {
		t.Error("the uncommitted file was lost")
	}
	if got, _ := git(remote, "show", "main:notes/b.md"); got != "# B\n" {
		t.Errorf("the local commit was pushed: %q", got)
	}

	// A clash is backed out, leaving the local commit as it was.
	share("notes/b.md", "# B\ntheirs\n")
	if r := getLatest(); !strings.HasPrefix(r.Status(), Blocked) || !strings.Contains(r.Status(), "clash") {
		t.Errorf("clash: got %s", r)
	}
	if unfinished(clone) != "" {
		t.Error("the rebase was left open")
	}
	if data, _ := os.ReadFile(filepath.Join(clone, "notes/b.md")); string(data) != "# B\nmine\n" {
		t.Errorf("b.md = %q", data)
	}

	gitRun(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	if r := getLatest(); r.Status() != Stale || !strings.Contains(r.String(), "couldn't reach") {
		t.Errorf("offline: got %s", r)
	}
}

// Not parallel: it shortens lockWait for the whole package.
func TestAnUncommittedEditIsNeverLeftWithConflictMarkers(t *testing.T) {
	t.Parallel()
	clone, remote := newClone(t, map[string]string{"notes/a.md": "# A\n", "notes/b.md": "# B\n"})
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, clone, "clone", "-q", remote, other)
	if err := os.WriteFile(filepath.Join(other, "notes/a.md"), []byte("# A\ntheirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, other, "commit", "-qam", "theirs")
	gitRun(t, other, "push", "-q")
	a := filepath.Join(clone, "notes/a.md")
	if err := os.WriteFile(a, []byte("# A\nmine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Getting the latest, and sharing another file, both stop before the
	// rebase would stash the edit and fail to put it back.
	if err := os.WriteFile(filepath.Join(clone, "notes/b.md"), []byte("# B\nmore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() (*SyncResult, error){
		"get":  func() (*SyncResult, error) { return open(t, clone).GetLatest() },
		"sync": func() (*SyncResult, error) { return open(t, clone).Sync("b", false, false, []string{"notes/b.md"}) },
	} {
		r, err := run()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(r.Status(), Blocked+"these files have changes here that aren't committed") || !strings.Contains(r.String(), "- notes/a.md") {
			t.Errorf("%s: got %s", name, r)
		}
		if data, _ := os.ReadFile(a); string(data) != "# A\nmine\n" {
			t.Errorf("%s: a.md = %q", name, data)
		}
		if stash, _ := git(clone, "stash", "list"); stash != "" {
			t.Errorf("%s: left a stash: %s", name, stash)
		}
	}

	// Committed, it is a clash the rebase reports, with no markers left.
	r, err := open(t, clone).Sync("mine", false, false, []string{"notes/a.md"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Status(), "your changes clash with a colleague's") {
		t.Errorf("got %s", r)
	}
	if data, _ := os.ReadFile(a); string(data) != "# A\nmine\n" {
		t.Errorf("a.md = %q", data)
	}
}

func TestWritesTakeTurns(t *testing.T) {
	clone, _ := newClone(t, map[string]string{"notes/a.md": "# A\n"})
	defer func(d time.Duration) { lockWait = d }(lockWait)
	lockWait = 300 * time.Millisecond

	// Another process holding the lock: a second open of the file, which the
	// operating system treats as a separate holder.
	other, err := os.OpenFile(filepath.Join(clone, ".git", "wiz.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := tryLock(other); err != nil {
		t.Fatal(err)
	}
	if _, err := open(t, clone).GetLatest(); err == nil || !strings.Contains(err.Error(), "another wiz") {
		t.Errorf("while another holds the lock: got %v", err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if r, err := open(t, clone).GetLatest(); err != nil || r.Status() != Latest+"GitLab" {
		t.Errorf("once it's released: got %v, %v", r, err)
	}

	// A write that syncs takes the lock it already holds.
	v := open(t, clone)
	unlock, err := v.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if r, err := v.GetLatest(); err != nil || r.Status() != Latest+"GitLab" {
		t.Errorf("reentrant: got %v, %v", r, err)
	}
}

func TestSync(t *testing.T) {
	t.Parallel()
	lt := strings.Repeat("<", 7)
	clone, remote := newClone(t, map[string]string{
		"admin/tools/identities": "admin ben@example.com\n",
		"notes/2026-10-16-a.md":  "# A\n\none\n",
		"notes/2026-10-16-b.md":  "# B\n",
	})
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, clone, "clone", "-q", remote, other)
	write := func(dir, p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir, p string) string {
		data, _ := os.ReadFile(filepath.Join(dir, p))
		return string(data)
	}
	sync := func(message string, local bool, paths ...string) *SyncResult {
		t.Helper()
		r, err := open(t, clone).Sync(message, local, false, paths)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	remoteHas := func(p, want string) {
		t.Helper()
		if got, _ := git(remote, "show", "main:"+p); got != want {
			t.Errorf("remote %s = %q, want %q", p, got, want)
		}
	}

	// Only the named file is committed; other edits stay as they were.
	write(clone, "notes/2026-10-16-c.md", "# C\n")
	write(clone, "notes/2026-10-16-b.md", "# B\nunshared\n")
	if r := sync("add c", false, "notes/2026-10-16-c.md"); r.Status() != Shared {
		t.Fatalf("got %s", r)
	}
	remoteHas("notes/2026-10-16-c.md", "# C\n")
	remoteHas("notes/2026-10-16-b.md", "# B\n")
	if read(clone, "notes/2026-10-16-b.md") != "# B\nunshared\n" {
		t.Error("an unnamed edit was changed")
	}

	// A colleague's change elsewhere is incorporated, and a deletion is shared.
	gitRun(t, other, "pull", "-q")
	write(other, "notes/2026-10-16-d.md", "# D\n")
	gitRun(t, other, "add", ".")
	gitRun(t, other, "commit", "-qm", "theirs")
	gitRun(t, other, "push", "-q")
	if err := os.Remove(filepath.Join(clone, "notes/2026-10-16-c.md")); err != nil {
		t.Fatal(err)
	}
	if r := sync("remove c", false, "notes/2026-10-16-c.md"); r.Status() != Shared || !strings.Contains(r.String(), "incorporated 1 commit") {
		t.Fatalf("got %s", r)
	}
	if _, err := git(remote, "show", "main:notes/2026-10-16-c.md"); err == nil {
		t.Error("the deletion wasn't shared")
	}
	if r := sync("", false); r.Status() != UpToDate+"GitLab" {
		t.Errorf("with nothing to share, got %s", r)
	}

	// Deletions already staged by git mv and git rm are shared too.
	gitRun(t, clone, "mv", "notes/2026-10-16-d.md", "notes/2026-10-16-g.md")
	if r := sync("rename d", false, "notes/2026-10-16-d.md", "notes/2026-10-16-g.md"); r.Status() != Shared {
		t.Fatalf("got %s", r)
	}
	remoteHas("notes/2026-10-16-g.md", "# D\n")
	gitRun(t, clone, "rm", "-q", "notes/2026-10-16-g.md")
	if r := sync("remove g", false, "notes/2026-10-16-g.md"); r.Status() != Shared {
		t.Fatalf("got %s", r)
	}
	if _, err := git(remote, "show", "main:notes/2026-10-16-g.md"); err == nil {
		t.Error("the staged deletion wasn't shared")
	}
	remoteHas("notes/2026-10-16-b.md", "# B\n")

	// Kept local on request.
	write(clone, "notes/2026-10-16-e.md", "# E\n")
	if r := sync("add e", true, "notes/2026-10-16-e.md"); r.Status() != Local {
		t.Fatalf("got %s", r)
	}
	if _, err := git(remote, "show", "main:notes/2026-10-16-e.md"); err == nil {
		t.Error("-local pushed")
	}

	// The guards refuse an admin path and conflict markers, committing nothing.
	head := revParse(clone, "HEAD")
	write(clone, "admin/tools/x", "x\n")
	write(clone, "notes/2026-10-16-f.md", lt+" HEAD\n")
	for _, p := range []string{"admin/tools/x", "notes/2026-10-16-f.md"} {
		if r := sync("bad", false, p); !strings.HasPrefix(r.Status(), Blocked) || revParse(clone, "HEAD") != head {
			t.Errorf("%s: got %s", p, r)
		}
	}
	gitRun(t, clone, "reset", "-q", "--", "admin/tools/x", "notes/2026-10-16-f.md")

	// A clash is described and abandoned, losing nothing.
	gitRun(t, other, "pull", "-q")
	write(other, "notes/2026-10-16-a.md", "# A\n\ntheirs\n")
	gitRun(t, other, "commit", "-qam", "their a")
	gitRun(t, other, "push", "-q")
	write(clone, "notes/2026-10-16-a.md", "# A\n\nmine\n")
	r := sync("my a", false, "notes/2026-10-16-a.md")
	for _, want := range []string{"## notes/2026-10-16-a.md clashes", "+theirs", "+mine", "test on", "wiz sync -resolve"} {
		if !strings.Contains(r.String(), want) {
			t.Errorf("clash report lacks %q:\n%s", want, r)
		}
	}
	if !strings.HasPrefix(r.Status(), Blocked) || unfinished(clone) != "" || read(clone, "notes/2026-10-16-a.md") != "# A\n\nmine\n" ||
		read(clone, "notes/2026-10-16-b.md") != "# B\nunshared\n" {
		t.Errorf("after a clash: status %q, state %q, a.md %q", r.Status(), unfinished(clone), read(clone, "notes/2026-10-16-a.md"))
	}

	// Resolving the clash: markers first, then the agreed content.
	r, err := open(t, clone).Sync("", false, true, nil)
	if err != nil || !strings.HasPrefix(r.Status(), Blocked+"resolving") || !markerLine.MatchString(read(clone, "notes/2026-10-16-a.md")) {
		t.Fatalf("-resolve: got %v %s", err, r)
	}
	if r := sync("", false); !strings.Contains(r.String(), "notes/2026-10-16-a.md still has conflict markers") {
		t.Errorf("sync with markers left: got %s", r)
	}
	write(clone, "notes/2026-10-16-a.md", "# A\n\ntheirs and mine\n")
	if r := sync("", false); r.Status() != Shared || !strings.Contains(r.String(), "resolved the clash") {
		t.Fatalf("after resolving: got %s", r)
	}
	remoteHas("notes/2026-10-16-a.md", "# A\n\ntheirs and mine\n")
	if read(clone, "notes/2026-10-16-b.md") != "# B\nunshared\n" {
		t.Error("an unnamed edit was lost while resolving")
	}

	// Offline, commits stay local.
	gitRun(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	write(clone, "notes/2026-10-16-g.md", "# G\n")
	if r := sync("add g", false, "notes/2026-10-16-g.md"); r.Status() != Local || !strings.Contains(r.String(), "couldn't reach GitLab") {
		t.Errorf("offline: got %s", r)
	}
}

func TestValidateAfterDeleting(t *testing.T) {
	t.Parallel()
	clone, _ := newClone(t, map[string]string{
		"people/ann-lee.md":           "---\ntitle: Ann Lee\n---\n",
		"notes/2026-10-01-meeting.md": "---\ntitle: Meeting\nabout: [\"[[people/ann-lee]]\"]\n---\n",
		"_mail/2026/10/2026-10-01-hi-1.md": "---\ntitle: Hi\nmessage_id: <hi@x>\n---\n" +
			strings.Repeat("<", 7) + " HEAD\n",
	})
	if err := os.Remove(filepath.Join(clone, "people/ann-lee.md")); err != nil {
		t.Fatal(err)
	}
	problems, err := open(t, clone).Validate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got := Report(clone, problems)
	for _, want := range []string{"links to `people/ann-lee`, which doesn't exist", "[[_mail/2026/10/2026-10-01-hi-1]]: contains Git conflict markers"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

// Backlog task files have spaces in their names, which a clash mustn't split.
func TestSyncResolvesClashInFileWithSpaces(t *testing.T) {
	t.Parallel()
	p := "admin/backlog/tasks/task-1 - A task.md"
	clone, remote := newClone(t, map[string]string{p: "# A task\n\none\n"})
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, clone, "clone", "-q", remote, other)
	for dir, side := range map[string]string{other: "theirs", clone: "mine"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte("# A task\n\n"+side+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, other, "commit", "-qam", "theirs")
	gitRun(t, other, "push", "-q")

	if r, err := open(t, clone).Sync("mine", false, true, []string{p}); err != nil || !strings.Contains(r.String(), "## "+p+" clashes") {
		t.Fatalf("-resolve: got %v %s", err, r)
	}
	if r, err := open(t, clone).Sync("", false, false, nil); err != nil || !strings.Contains(r.String(), p+" still has conflict markers") {
		t.Fatalf("with markers left: got %v %s", err, r)
	}
	if err := os.WriteFile(filepath.Join(clone, p), []byte("# A task\n\nboth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := open(t, clone).Sync("", false, false, nil); err != nil || r.Status() != Shared {
		t.Fatalf("after resolving: got %v %s", err, r)
	}
}

// The guards name the right file whatever prefixes the user's diff settings
// choose, and report a problem once however many refs a push updates.
func TestGuardsNameFilesOnce(t *testing.T) {
	t.Parallel()
	lt := strings.Repeat("<", 7)
	root := newVault(t, map[string]string{"admin/tools/identities": "admin ben@example.com\n"})
	gitRun(t, root, "as:ben@example.com", "add", ".")
	gitRun(t, root, "as:ben@example.com", "commit", "-qm", "init")
	gitRun(t, root, "config", "diff.mnemonicPrefix", "true")
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes/a.md"), []byte(lt+" HEAD\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", ".")
	staged, err := open(t, root).CheckStaged()
	if err != nil {
		t.Fatal(err)
	}
	assertProblem(t, staged, "notes/a.md", "conflict markers")

	if err := os.WriteFile(filepath.Join(root, "admin/tools/x"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", ".")
	gitRun(t, root, "as:sam@example.com", "commit", "-qm", "markers and a tool")
	head := revParse(root, "HEAD")
	hook := fmt.Sprintf("refs/heads/main %s refs/heads/main %s\nrefs/tags/v1 %s refs/tags/v1 %s\nshort line\n", head, zeroSHA, head, zeroSHA)
	updates := ParseRefUpdates(hook)
	if want := []RefUpdate{{head, zeroSHA}, {head, zeroSHA}}; !slices.Equal(updates, want) {
		t.Fatalf("ParseRefUpdates: got %v, want %v", updates, want)
	}
	outgoing, err := open(t, root).CheckOutgoing(updates)
	if err != nil {
		t.Fatal(err)
	}
	if m := messages(outgoing, "notes/a.md"); len(m) != 1 || !strings.Contains(m[0], "conflict markers in commit "+head[:10]) {
		t.Errorf("want one problem naming the commit, got %q", messages(outgoing, "notes/a.md"))
	}
	if m := messages(outgoing, "admin/tools/x"); len(m) != 1 {
		t.Errorf("want one problem with the tool, got %q", m)
	}
}
