package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benswift/wiz-engine/internal/registry"
	"github.com/benswift/wiz-engine/internal/vault"
)

// twoVaults makes an lx vault and a notes vault, registers both, stops the
// clock at 2026-10-29 and changes into neither.
func twoVaults(t *testing.T, lx, notes map[string]string) (lxRoot, notesRoot string) {
	t.Helper()
	lxRoot, notesRoot = t.TempDir(), t.TempDir()
	writeFixture(t, lxRoot, filepath.Join(testdata, "lx"), lx)
	writeFixture(t, notesRoot, filepath.Join(testdata, "notes"), notes)
	for _, root := range []string{lxRoot, notesRoot} {
		gitIn(t, root, "init", "-q", "-b", "main")
		gitIn(t, root, "add", ".")
		gitIn(t, root, "commit", "-qm", "init")
	}
	t.Setenv(registry.Env, filepath.Join(t.TempDir(), "vaults.toml"))
	if err := (registry.Registry{"lx": lxRoot, "notes": notesRoot}).Save(); err != nil {
		t.Fatal(err)
	}
	stopClock(t, time.Date(2026, 10, 29, 9, 0, 0, 0, time.UTC))
	t.Chdir(t.TempDir())
	return lxRoot, notesRoot
}

// writeFile writes a file the test makes outside the fixture, folders and all.
func writeFile(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setHome makes dir the home folder, which Go reads from USERPROFILE on
// Windows and HOME elsewhere.
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func stopClock(t *testing.T, at time.Time) {
	t.Helper()
	was := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = was })
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// wiz runs a command and returns its output, failing the test on an error
// other than errProblems unless wantErr is set.
func wiz(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(args, strings.NewReader(stdin), &out)
	if err != nil && !errors.Is(err, errProblems) {
		return out.String(), err
	}
	return out.String(), err
}

func mustWiz(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	out, err := wiz(t, stdin, args...)
	if err != nil {
		t.Fatalf("wiz %q: %v\n%s", args, err, out)
	}
	return out
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestQueryShowAndPath(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{
		"people/kit-marlowe.md":            "---\ntitle: Kit Marlowe\n---\n",
		"tasks/2026-10-01-send-invoice.md": "---\ntitle: Send invoice\nstatus: open\nagent: \"[[people/kit-marlowe]]\"\n---\n",
	}, map[string]string{
		"tasks/2026-10-02-ring-ann.md": "---\ntitle: Ring Ann\nstatus: open\ndue_date: 2026-11-01\ntags: [phone]\n---\nAbout the grant.\n",
		"tasks/2026-10-03-file-tax.md": "---\ntitle: File tax\nstatus: done\n---\n",
		"loose-thought.md":             "# Loose thought\n",
		"AGENTS.md":                    "How this vault works.\n",
		"data/student-db.json":         "{}\n",
	})

	got := mustWiz(t, "", "query", "notes", `type == "task" && status == "open"`)
	if got != "tasks/2026-10-02-ring-ann.md\tRing Ann\n" {
		t.Errorf("open tasks in notes: %q", got)
	}
	got = mustWiz(t, "", "query", "-all", `type == "task" && status == "open"`)
	for _, want := range []string{"lx:tasks/2026-10-01-send-invoice.md\tSend invoice\n", "notes:tasks/2026-10-02-ring-ann.md\tRing Ann\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("-all lacks %q:\n%s", want, got)
		}
	}
	// Dates compare as text, a missing field is null, and a failing
	// expression doesn't match.
	if got := mustWiz(t, "", "query", "notes", `due_date != null && due_date < "2026-11-02" && "phone" in tags`); !strings.Contains(got, "ring-ann") {
		t.Errorf("date and list query: %q", got)
	}
	// A field no record has is null too, a macro's own variable isn't taken
	// for a field, and what isn't an expression says where it goes wrong.
	if got := mustWiz(t, "", "query", "notes", `type == "task" && never_heard_of == null && status == "done"`); got != "tasks/2026-10-03-file-tax.md\tFile tax\n" {
		t.Errorf("a field no record has: %q", got)
	}
	if got := mustWiz(t, "", "query", "notes", `tags != null && tags.exists(title, title == "phone")`); !strings.Contains(got, "ring-ann") || strings.Count(got, "\n") != 1 {
		t.Errorf("a macro variable named as a field: %q", got)
	}
	if _, err := wiz(t, "", "query", "notes", `type = "task"`); err == nil || !strings.Contains(err.Error(), "Syntax error") {
		t.Errorf("a malformed query: %v", err)
	}
	if _, err := wiz(t, "", "query", "notes", `nosuchfunction(status)`); err == nil || !strings.Contains(err.Error(), "nosuchfunction") {
		t.Errorf("an unknown function: %v", err)
	}
	if got := mustWiz(t, "", "query", "notes", `"phone" in tags`); strings.Count(got, "\n") != 1 {
		t.Errorf("records without tags shouldn't match or fail: %q", got)
	}
	if got := mustWiz(t, "", "query", "notes", `type == "note"`); got != "loose-thought.md\tLoose thought\n" {
		t.Errorf("the catch-all claims a root file: %q", got)
	}
	if got := mustWiz(t, "", "query", "notes", `body.contains("grant")`); !strings.Contains(got, "ring-ann") {
		t.Errorf("body query: %q", got)
	}
	var records []map[string]any
	if err := json.Unmarshal([]byte(mustWiz(t, "", "query", "notes", "-json", `title == "Ring Ann"`)), &records); err != nil || len(records) != 1 {
		t.Fatalf("-json: %v %v", records, err)
	}
	if f := records[0]["fields"].(map[string]any); f["due_date"] != "2026-11-01" || records[0]["vault"] != "notes" || records[0]["body"] != nil {
		t.Errorf("-json record: %v", records[0])
	}
	if err := json.Unmarshal([]byte(mustWiz(t, "", "query", "notes", "-json", "-body")), &records); err != nil || len(records) == 0 {
		t.Fatalf("-json -body: %v %v", records, err)
	}
	if !slices.ContainsFunc(records, func(r map[string]any) bool { return r["body"] == "About the grant.\n" }) {
		t.Errorf("-json -body with no expression should include bodies: %v", records)
	}
	if _, err := wiz(t, "", "query", "notes", `status ==`); err == nil {
		t.Error("a malformed query should fail")
	}

	if got := mustWiz(t, "", "show", "notes:tasks/2026-10-02-ring-ann"); !strings.Contains(got, "About the grant.") {
		t.Errorf("show without .md: %q", got)
	}
	var shown map[string]any
	if err := json.Unmarshal([]byte(mustWiz(t, "", "show", "-json", "lx:people/kit-marlowe.md")), &shown); err != nil || shown["type"] != "person" || shown["title"] != "Kit Marlowe" {
		t.Errorf("show -json: %v %v", shown, err)
	}
	if got := mustWiz(t, "", "path", "lx"); strings.TrimSpace(got) != lxRoot {
		t.Errorf("path lx: %q", got)
	}
	if got := mustWiz(t, "", "path", "notes:data/student-db.json"); strings.TrimSpace(got) != filepath.Join(notesRoot, "data", "student-db.json") {
		t.Errorf("path of a file: %q", got)
	}
	if got := mustWiz(t, "", "vaults"); got != "lx\t"+lxRoot+"\nnotes\t"+notesRoot+"\n" {
		t.Errorf("vaults: %q", got)
	}
}

func TestQueryLabelsEachRecordByTheFirstLabelItMatches(t *testing.T) {
	twoVaults(t, nil, map[string]string{
		"tasks/2026-10-01-a.md": "---\ntitle: A\nstatus: open\ntags: [urgent]\n---\n",
		"tasks/2026-10-02-b.md": "---\ntitle: B\nstatus: blocked\ntags: [urgent]\n---\nRing them.\n",
		"tasks/2026-10-03-c.md": "---\ntitle: C\nstatus: blocked\n---\n",
		"tasks/2026-10-04-d.md": "---\ntitle: D\nstatus: open\n---\n",
	})
	// A label sees the body, though the query doesn't print it.
	if got := mustWiz(t, "", "query", "notes", "-label", `mentions=body.contains("ring")`, `title == "A"`); got != "\ttasks/2026-10-01-a.md\tA\n" {
		t.Errorf("a label over a body without the word:\n%s", got)
	}
	if got := mustWiz(t, "", "query", "notes", "-label", `mentions=body.contains("Ring")`, `title == "B"`); got != "mentions\ttasks/2026-10-02-b.md\tB\n" {
		t.Errorf("a label over the body:\n%s", got)
	}
	// A list operation on a missing field (C and D have no tags) matches nothing.
	args := []string{"query", "notes", "-label", `urgent="urgent" in tags`, "-label", `blocked=status == "blocked"`, `type == "task"`}
	want := "urgent\ttasks/2026-10-01-a.md\tA\nurgent\ttasks/2026-10-02-b.md\tB\nblocked\ttasks/2026-10-03-c.md\tC\n\ttasks/2026-10-04-d.md\tD\n"
	if got := mustWiz(t, "", args...); got != want {
		t.Errorf("query -label:\n%s", got)
	}
	var records []struct {
		Title string `json:"title"`
		Label string `json:"label"`
	}
	if err := json.Unmarshal([]byte(mustWiz(t, "", append(args[:len(args)-1:len(args)-1], "-json", `type == "task"`)...)), &records); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range records {
		got = append(got, r.Title+"="+r.Label)
	}
	if strings.Join(got, " ") != "A=urgent B=urgent C=blocked D=" {
		t.Errorf("query -label -json: %v", got)
	}
	for _, bad := range []string{"urgent", "=true", "x=true &&"} {
		if _, err := wiz(t, "", "query", "notes", "-label", bad); err == nil {
			t.Errorf("-label %q should be refused", bad)
		}
	}
}

func TestShowListsWhatLinksToARecord(t *testing.T) {
	files := map[string]string{
		"orgs/acme.md":            "---\ntitle: Acme\n---\n",
		"people/ann-lee.md":       "---\ntitle: Ann Lee\nworks_for: [\"[[orgs/acme]]\"]\n---\nSee [[people/bo-kim]].\n",
		"people/bo-kim.md":        "---\ntitle: Bo Kim\nworks_for: [\"[[lx:orgs/acme.md]]\", \"[[notes:orgs/acme]]\"]\n---\n",
		"notes/2026-10-01-met.md": "---\ntitle: Met Ann\nabout: [\"[[people/ann-lee]]\", \"[[orgs/acme]]\"]\n---\n",
	}
	for i := 1; i <= 6; i++ {
		files[fmt.Sprintf("tasks/2026-10-%02d-ring-ann.md", i)] = fmt.Sprintf("---\ntitle: Ring Ann %d\nstatus: open\nagent: \"[[people/ann-lee]]\"\n---\n", i)
	}
	// A link with no vault is to a record in its own vault.
	twoVaults(t, files, map[string]string{
		"notes/2026-10-02-acme.md":  "---\ntitle: About Acme\nabout: [\"[[lx:orgs/acme]]\"]\n---\n",
		"notes/2026-10-03-other.md": "---\ntitle: Another Acme\nabout: [\"[[orgs/acme]]\"]\n---\n",
	})

	// Grouped by type; dated types newest first, the rest by path; a
	// link in a body isn't a backlink. Another vault's follow, by its name.
	want := "---\ntitle: Acme\n---\n" +
		"\nLinked from:\n" +
		"note (1)\n  notes/2026-10-01-met.md\tMet Ann\n" +
		"person (2)\n  people/ann-lee.md\tAnn Lee\n  people/bo-kim.md\tBo Kim\n" +
		"note in notes (1)\n  notes:notes/2026-10-02-acme.md\tAbout Acme\n"
	if got := mustWiz(t, "", "show", "lx:orgs/acme"); got != want {
		t.Errorf("show an org:\n%s\nwant:\n%s", got, want)
	}
	if got := mustWiz(t, "", "show", "lx:people/bo-kim"); got != files["people/bo-kim.md"] {
		t.Errorf("a record nothing links to shows alone: %q", got)
	}

	// Five of each type, with each status, then how to see the rest.
	got := mustWiz(t, "", "show", "lx:people/ann-lee")
	for _, want := range []string{
		"task (6)\n  tasks/2026-10-06-ring-ann.md\tRing Ann 6\topen\n",
		"  tasks/2026-10-02-ring-ann.md\tRing Ann 2\topen\n  and 1 more\n",
		"To list them all: wiz show -links lx:people/ann-lee.md\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("show lacks %q:\n%s", want, got)
		}
	}
	got = mustWiz(t, "", "show", "-links", "lx:people/ann-lee")
	if !strings.Contains(got, "tasks/2026-10-01-ring-ann.md") || strings.Contains(got, "more") {
		t.Errorf("show -links lists every one:\n%s", got)
	}

	// -json stays the record alone, unless -links asks for every linker.
	var shown map[string]any
	if err := json.Unmarshal([]byte(mustWiz(t, "", "show", "-json", "lx:orgs/acme")), &shown); err != nil || shown["title"] != "Acme" || shown["linked_from"] != nil {
		t.Errorf("show -json: %v %v", shown, err)
	}
	var linked struct {
		Title      string `json:"title"`
		LinkedFrom []struct {
			Path   string         `json:"path"`
			Type   string         `json:"type"`
			Title  string         `json:"title"`
			Fields map[string]any `json:"fields"`
		} `json:"linked_from"`
	}
	if err := json.Unmarshal([]byte(mustWiz(t, "", "show", "-json", "-links", "lx:people/ann-lee")), &linked); err != nil {
		t.Fatal(err)
	}
	if n := len(linked.LinkedFrom); linked.Title != "Ann Lee" || n != 7 {
		t.Fatalf("show -json -links: %d linkers of %q", n, linked.Title)
	}
	if first := linked.LinkedFrom[0]; first.Type != "note" || first.Path != "notes/2026-10-01-met.md" || first.Title != "Met Ann" {
		t.Errorf("show -json -links leads with %+v", first)
	}
	if last := linked.LinkedFrom[6]; last.Path != "tasks/2026-10-01-ring-ann.md" || last.Fields["status"] != "open" {
		t.Errorf("show -json -links ends with %+v", last)
	}
	if got := mustWiz(t, "", "show", "-json", "-links", "lx:people/bo-kim"); !strings.Contains(got, `"linked_from": []`) {
		t.Errorf("a record nothing links to has an empty linked_from:\n%s", got)
	}
}

func TestWritesInADeferredVault(t *testing.T) {
	_, root := twoVaults(t, nil, map[string]string{"people/ann-lee.md": "---\ntitle: Ann Lee\n---\n"})

	got := mustWiz(t, "", "add", "notes", "task", "-title", "Ring Ann: about the grant", "-set", "status=open", "-set", "about=[[[people/ann-lee]]]")
	task := "tasks/2026-10-29-ring-ann-about-the-grant.md"
	if !strings.Contains(got, "notes:"+task) || !strings.Contains(got, "not committed") {
		t.Errorf("add: %q", got)
	}
	if want := "---\ntitle: 'Ring Ann: about the grant'\nstatus: open\nabout: [\"[[people/ann-lee]]\"]\n---\n"; read(t, filepath.Join(root, task)) != want {
		t.Errorf("new task:\n%s\nwant:\n%s", read(t, filepath.Join(root, task)), want)
	}

	// A write that wouldn't validate leaves nothing behind.
	if out, err := wiz(t, "", "add", "notes", "task", "-title", "Bad", "-set", "status=maybe"); err == nil || !strings.Contains(err.Error(), "`status` should be one of open, blocked, done") {
		t.Errorf("an invalid add should be refused: %v %q", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "tasks/2026-10-29-bad.md")); err == nil {
		t.Error("the refused record was left behind")
	}

	// The body comes from standard input, or with the fields as JSON.
	mustWiz(t, "Met Ann about the grant.\n", "add", "notes", "note", "-title", "Grant chat")
	if got := read(t, filepath.Join(root, "notes/2026-10-29-grant-chat.md")); got != "---\ntitle: Grant chat\n---\n\nMet Ann about the grant.\n" {
		t.Errorf("note with body:\n%q", got)
	}
	mustWiz(t, `{"title": "Read paper", "status": "open", "due_date": "2026-11-05", "about": ["[[people/ann-lee]]"], "body": "Before Friday."}`,
		"add", "notes", "task", "-input", "json")
	if got := read(t, filepath.Join(root, "tasks/2026-10-29-read-paper.md")); got != "---\ntitle: Read paper\nabout: [\"[[people/ann-lee]]\"]\ndue_date: 2026-11-05\nstatus: open\n---\n\nBefore Friday.\n" {
		t.Errorf("JSON add:\n%s", got)
	}
	if _, err := wiz(t, `{"title": "Twice", "status": "open", "status": "done"}`, "add", "notes", "task", "-input", "json"); err == nil {
		t.Error("JSON with a duplicate field should be refused")
	}

	// Updates keep the other fields where they were.
	mustWiz(t, "", "update", "notes:"+task, "-set", "due_date=2026-11-01", "-set", "status=blocked", "-unset", "about")
	if want := "---\ntitle: 'Ring Ann: about the grant'\nstatus: blocked\ndue_date: 2026-11-01\n---\n"; read(t, filepath.Join(root, task)) != want {
		t.Errorf("updated task:\n%s", read(t, filepath.Join(root, task)))
	}
	if _, err := wiz(t, "", "update", "notes:"+task, "-set", "due_date=soon"); err == nil {
		t.Error("an invalid update should be refused")
	}
	mustWiz(t, "Left a message.\n", "append", "notes:"+task)
	if got := read(t, filepath.Join(root, task)); !strings.HasSuffix(got, "---\n\nLeft a message.\n") {
		t.Errorf("appended:\n%q", got)
	}

	// Sync commits what validates and leaves the rest.
	if err := os.WriteFile(filepath.Join(root, "broken.md"), []byte("---\ntitle: Broken\nfrom: nowhere\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := wiz(t, "", "sync", "notes", "-local")
	if err != nil || !strings.Contains(got, "broken.md has problems, so it stays uncommitted") || !strings.Contains(got, "Saved locally") {
		t.Errorf("sync: %v\n%s", err, got)
	}
	if status := gitIn(t, root, "status", "--porcelain"); status != "?? broken.md\n" {
		t.Errorf("only broken.md should be left: %q", status)
	}

	// A new file nothing claims, such as a stray build output, is left alone;
	// one an asset rule claims is committed.
	for p, text := range map[string]string{"old/poster.pdf": "%PDF", "data/scores.csv": "a,b\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = wiz(t, "", "sync", "notes", "-local")
	if !strings.Contains(got, "old/poster.pdf is new and nothing in mdbase.yaml claims it") {
		t.Errorf("sync should leave the stray file: %q", got)
	}
	if status := gitIn(t, root, "status", "--porcelain"); status != "?? broken.md\n?? old/\n" {
		t.Errorf("only broken.md and the stray file should be left: %q", status)
	}
}

// addRemote gives root a bare origin that main tracks, and returns a second
// clone of it, as a colleague's.
func addRemote(t *testing.T, root string) (other string) {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, root, "clone", "-q", "--bare", root, remote)
	gitIn(t, root, "remote", "add", "origin", remote)
	gitIn(t, root, "fetch", "-q", "origin")
	gitIn(t, root, "branch", "-q", "-u", "origin/main")
	other = filepath.Join(t.TempDir(), "other")
	gitIn(t, root, "clone", "-q", remote, other)
	return other
}

// A remote with no main branch has nothing to be ahead of or behind, which
// mustn't read as up to date.
func TestSyncToARemoteWithNoMainIsBlocked(t *testing.T) {
	_, root := twoVaults(t, nil, map[string]string{"people/ann-lee.md": "---\ntitle: Ann Lee\n---\n"})
	remote := filepath.Join(t.TempDir(), "empty.git")
	gitIn(t, root, "init", "-q", "--bare", remote)
	gitIn(t, root, "remote", "add", "origin", remote)
	for _, args := range [][]string{{"sync", "notes"}, {"sync", "notes", "-get"}} {
		got, err := wiz(t, "", args...)
		if !errors.Is(err, errProblems) || !strings.Contains(got, "Sharing blocked: origin has no main branch") || !strings.Contains(got, "git push -u origin main") {
			t.Errorf("%q: %v\n%s", args, err, got)
		}
	}
}

func TestSyncAll(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{"clash.md": "mine\n"}, map[string]string{"people/ann-lee.md": "---\ntitle: Ann Lee\n---\n"})
	lxOther, notesOther := addRemote(t, lxRoot), addRemote(t, notesRoot)

	// The deferred vault commits what validates; both end up shared.
	writeFile(t, filepath.Join(notesRoot, "people/bo-chan.md"), "---\ntitle: Bo Chan\n---\n")
	got := mustWiz(t, "", "sync", "-all")
	for _, want := range []string{"## lx\nNothing to share; up to date with", "## notes\n", "pushed 1 commit", "\nEvery vault is shared and up to date\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("sync -all should say %q:\n%s", want, got)
		}
	}
	gitIn(t, notesOther, "pull", "-q")
	if _, err := os.Stat(filepath.Join(notesOther, "people/bo-chan.md")); err != nil {
		t.Errorf("notes should have shared bo-chan.md: %v", err)
	}

	// A clash in lx stops lx only, and the last line names it.
	writeFile(t, filepath.Join(lxOther, "clash.md"), "theirs\n")
	gitIn(t, lxOther, "commit", "-qam", "theirs")
	gitIn(t, lxOther, "push", "-q", "origin", "main")
	writeFile(t, filepath.Join(lxRoot, "clash.md"), "ours\n")
	gitIn(t, lxRoot, "commit", "-qam", "ours")
	writeFile(t, filepath.Join(notesRoot, "people/cy-dunn.md"), "---\ntitle: Cy Dunn\n---\n")
	got, err := wiz(t, "", "sync", "lx", "notes")
	if !errors.Is(err, errProblems) || !strings.Contains(got, "your changes clash with a colleague's") ||
		!strings.Contains(got, "pushed 1 commit") || !strings.HasSuffix(got, "\nNot shared: lx; see above\n") {
		t.Errorf("sync with a clash in lx: %v\n%s", err, got)
	}

	got, err = wiz(t, "", "sync", "-all", "-get")
	if !errors.Is(err, errProblems) || !strings.Contains(got, "## notes\nHas the latest from") || !strings.HasSuffix(got, "\nNot updated: lx; see above\n") {
		t.Errorf("sync -all -get with a clash in lx: %v\n%s", err, got)
	}

	if _, err := wiz(t, "", "sync", "-all", "-m", "msg"); err == nil || !strings.Contains(err.Error(), "several vaults take no files") {
		t.Errorf("sync -all -m should be refused: %v", err)
	}
}

func TestSyncJSONGivesEachVaultsState(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, nil, map[string]string{"people/ann-lee.md": "---\ntitle: Ann Lee\n---\n"})
	addRemote(t, lxRoot)
	addRemote(t, notesRoot)
	gitIn(t, notesRoot, "config", "user.name", "test")
	gitIn(t, notesRoot, "config", "user.email", "test@example.com")

	type out struct {
		Vault  string   `json:"vault"`
		State  string   `json:"state"`
		Status string   `json:"status"`
		Lines  []string `json:"lines"`
	}
	decode := func(text string, v any) {
		t.Helper()
		if err := json.Unmarshal([]byte(text), v); err != nil {
			t.Fatalf("%v:\n%s", err, text)
		}
	}

	writeFile(t, filepath.Join(notesRoot, "people/bo-chan.md"), "---\ntitle: Bo Chan\n---\n")
	var all struct {
		Vaults []out `json:"vaults"`
	}
	text, err := wiz(t, "", "sync", "-local", "-json", "-m", "bo", "notes:people/bo-chan.md")
	decode(text, &all)
	if one := all.Vaults[0]; err != nil || len(all.Vaults) != 1 || one.Vault != "notes" || one.State != "local" || one.Status != vault.Local {
		t.Errorf("sync -local -json: %v\n%s", err, text)
	}
	// A sync that can't run is in the same shape, as failed.
	text, err = wiz(t, "", "sync", "notes", "-json", "notes:people/bo-chan.md")
	decode(text, &all)
	if !errors.Is(err, errProblems) || all.Vaults[0].State != "failed" || !strings.Contains(all.Vaults[0].Status, "commit message") {
		t.Errorf("sync -json without -m: %v\n%s", err, text)
	}

	decode(mustWiz(t, "", "sync", "-all", "-json"), &all)
	if len(all.Vaults) != 2 || all.Vaults[0].State != "up_to_date" || all.Vaults[1].State != "shared" || len(all.Vaults[1].Lines) == 0 {
		t.Errorf("sync -all -json: %+v", all)
	}
}

// One registered vault that won't open is a failure of sync -all and due
// -all, which still see to the others.
func TestAVaultThatWontOpenDoesntStopTheOthers(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, nil, map[string]string{"people/ann-lee.md": "---\ntitle: Ann Lee\n---\n"})
	addRemote(t, lxRoot)
	addRemote(t, notesRoot)
	gitIn(t, notesRoot, "config", "user.name", "test")
	gitIn(t, notesRoot, "config", "user.email", "test@example.com")
	gone := filepath.Join(t.TempDir(), "gone")
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	reg["gone"] = gone
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(notesRoot, "people/bo-chan.md"), "---\ntitle: Bo Chan\n---\n")

	var synced struct {
		Vaults []struct {
			Vault string `json:"vault"`
			State string `json:"state"`
		} `json:"vaults"`
	}
	text, err := wiz(t, "", "sync", "-all", "-json")
	if jerr := json.Unmarshal([]byte(text), &synced); jerr != nil || !errors.Is(err, errProblems) {
		t.Fatalf("sync -all -json: %v %v\n%s", err, jerr, text)
	}
	states := map[string]string{}
	for _, v := range synced.Vaults {
		states[v.Vault] = v.State
	}
	if states["gone"] != "failed" || states["notes"] != "shared" {
		t.Errorf("sync -all -json: %s", text)
	}
	if text, err := wiz(t, "", "sync", "-all"); !errors.Is(err, errProblems) || !strings.Contains(text, "## gone\n") || !strings.Contains(text, "Not shared: gone;") {
		t.Errorf("sync -all: %v\n%s", err, text)
	}

	var due struct {
		Failures []struct {
			Vault string `json:"vault"`
		} `json:"failures"`
	}
	text, err = wiz(t, "", "due", "-all", "-json")
	if jerr := json.Unmarshal([]byte(text), &due); jerr != nil || !errors.Is(err, errProblems) || len(due.Failures) != 1 || due.Failures[0].Vault != "gone" {
		t.Errorf("due -all -json: %v %v\n%s", err, jerr, text)
	}
	// A query over every vault that left one out would mislead, so it fails.
	if _, err := wiz(t, "", "query", "-all", "true"); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("query -all with a vault that won't open: %v", err)
	}
}

func TestBriefOutsideAnyVault(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, nil, nil)
	got, err := wiz(t, "", "brief")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# wiz dev, outside any vault", "wiz validate",
		"# The lx vault, at " + lxRoot + "\n## Its clone\n", "# The notes vault, at " + notesRoot + "\n", "## Record types\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

func TestWritesCommitInAnOnWriteVault(t *testing.T) {
	root, _ := twoVaults(t, map[string]string{"people/kit-marlowe.md": "---\ntitle: Kit Marlowe\n---\n"}, nil)
	gitIn(t, root, "config", "user.name", "test")
	gitIn(t, root, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(root, "people/kit-marlowe.md"), []byte("---\ntitle: Kit Marlowe\njob_title: Producer\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := mustWiz(t, "", "add", "lx", "task", "-title", "Send invoice", "-set", "status=open", "-set", "agent=[[people/kit-marlowe]]")
	if !strings.Contains(got, "committed") {
		t.Errorf("add in lx should commit: %q", got)
	}
	if files := gitIn(t, root, "show", "--name-only", "--format=%s", "HEAD"); files != "tasks: add 2026-10-29-send-invoice.md\n\ntasks/2026-10-29-send-invoice.md\n" {
		t.Errorf("the commit should hold only the new task: %q", files)
	}
	if status := gitIn(t, root, "status", "--porcelain"); status != " M people/kit-marlowe.md\n" {
		t.Errorf("the other edit should stay uncommitted: %q", status)
	}
	// Within a workflow's run, a write is left for the runner to commit.
	t.Setenv("WIZ_WORKFLOW", "nightly")
	if got := mustWiz(t, "", "add", "lx", "task", "-title", "Chase invoice", "-set", "status=open"); !strings.Contains(got, "not committed") {
		t.Errorf("add within a workflow shouldn't commit: %q", got)
	}
}

func TestAWriteThatCouldntBeCommittedWritesNothing(t *testing.T) {
	root, _ := twoVaults(t, map[string]string{"events/2026-10-01-talk.md": "---\ntitle: Talk\n---\n"}, nil)
	gitIn(t, root, "config", "user.name", "test")
	gitIn(t, root, "config", "user.email", "test@example.com")
	clean := func(what string) {
		t.Helper()
		if status := gitIn(t, root, "status", "--porcelain", "--untracked-files=all"); status != "" {
			t.Errorf("%s left the vault changed: %q", what, status)
		}
	}

	// events/ is automation's, which this author isn't.
	event := "lx:events/2026-10-01-talk.md"
	for _, args := range [][]string{
		{"update", event, "-set", "title=Changed"},
		{"append", event},
		{"remove", event},
		{"rename", event, "lx:events/2026-10-01-chat.md"},
	} {
		if _, err := wiz(t, "More.\n", args...); err == nil || !strings.Contains(err.Error(), "events/2026-10-01-talk.md is written only by automation") {
			t.Errorf("wiz %q: %v", args, err)
		}
		clean(args[0])
	}

	// Off main, nothing can be committed, so nothing is written.
	gitIn(t, root, "checkout", "-q", "-b", "side")
	if _, err := wiz(t, "", "add", "lx", "task", "-title", "Send invoice", "-set", "status=open"); err == nil || !strings.Contains(err.Error(), "nothing was written to the lx vault: this clone isn't on main") {
		t.Errorf("add off main: %v", err)
	}
	clean("add")
}

func TestRenameRepairsLinks(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{
		"people/kit.md":             "---\ntitle: Kit Marlowe\n---\n",
		"notes/2026-10-01-call.md":  "---\ntitle: Call\nabout: [\"[[people/kit]]\"]\n---\nWith [[people/kit|Kit]] and [[people/kitty]].\n",
		"tasks/2026-10-01-thank.md": "---\ntitle: Thank\nagent: \"[[people/kit]]\"\n---\n",
	}, map[string]string{
		"thoughts.md": "# Thoughts\nAsk [[lx:people/kit]] about [[people/kit]].\n",
	})
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "rename", "lx:people/kit.md", "people/kit-marlowe.md")
	if got := read(t, filepath.Join(lxRoot, "notes/2026-10-01-call.md")); got != "---\ntitle: Call\nabout: [\"[[people/kit-marlowe]]\"]\n---\nWith [[people/kit-marlowe|Kit]] and [[people/kitty]].\n" {
		t.Errorf("relinked note:\n%s", got)
	}
	if files := gitIn(t, lxRoot, "show", "--name-only", "--no-renames", "--format=", "HEAD"); files != "notes/2026-10-01-call.md\npeople/kit-marlowe.md\npeople/kit.md\ntasks/2026-10-01-thank.md\n" {
		t.Errorf("the rename's commit: %q", files)
	}
	// Another vault's links into lx follow, and its own same-named links don't.
	if got := read(t, filepath.Join(notesRoot, "thoughts.md")); got != "# Thoughts\nAsk [[lx:people/kit-marlowe]] about [[people/kit]].\n" {
		t.Errorf("cross-vault link:\n%s", got)
	}
}

func TestRenameRefusesInASecondCloneOfARegisteredVault(t *testing.T) {
	files := map[string]string{
		"people/kit.md":            "---\ntitle: Kit Marlowe\n---\n",
		"notes/2026-10-01-call.md": "---\ntitle: Call\nabout: [\"[[people/kit]]\"]\n---\n",
	}
	lxRoot, _ := twoVaults(t, files, nil)
	clone := filepath.Join(t.TempDir(), "lx")
	gitIn(t, lxRoot, "clone", "-q", lxRoot, clone)
	t.Chdir(clone)
	if out, err := wiz(t, "", "rename", "people/kit.md", "people/kit-marlowe.md"); err == nil || !strings.Contains(err.Error(), "nothing was moved") {
		t.Fatalf("a rename in a second clone should be refused: %v\n%s", err, out)
	}
	for _, root := range []string{lxRoot, clone} {
		if got := read(t, filepath.Join(root, "notes/2026-10-01-call.md")); got != files["notes/2026-10-01-call.md"] {
			t.Errorf("%s changed:\n%s", root, got)
		}
	}

	// The registered clone, reached by another path to it, is the same vault.
	link := filepath.Join(t.TempDir(), "lx-link")
	if err := os.Symlink(lxRoot, link); err != nil {
		t.Skipf("can't make a symlink here: %v", err)
	}
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	t.Chdir(link)
	mustWiz(t, "", "rename", "people/kit.md", "people/kit-marlowe.md")
	if got := read(t, filepath.Join(lxRoot, "notes/2026-10-01-call.md")); !strings.Contains(got, "[[people/kit-marlowe]]") {
		t.Errorf("a rename through a symlink to the registered clone:\n%s", got)
	}
}

func TestRenameReportsTheVaultItWroteIn(t *testing.T) {
	// The relinked people/me.md has a namesake in lx, which must not claim the write.
	twoVaults(t, map[string]string{"people/me.md": "---\ntitle: Me in lx\n---\n"}, map[string]string{
		"people/old.md": "---\ntitle: Old\n---\n",
		"people/me.md":  "---\ntitle: Me\n---\nSee [[people/old]].\n",
	})
	got := mustWiz(t, "", "rename", "notes:people/old.md", "people/new.md")
	if got != "renamed notes:people/old.md to notes:people/new.md\nnotes: relinked people/me.md; not committed; wiz sync notes commits and shares it\n" {
		t.Errorf("got %q", got)
	}
}

func TestValidateChecksPathsIntoKnownVaults(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{"people/kit.md": "---\ntitle: Kit Marlowe\n---\n"}, nil)
	setHome(t, filepath.Dir(lxRoot))
	lxHome := "~/" + filepath.Base(lxRoot)
	lx, notes := filepath.ToSlash(lxRoot), filepath.ToSlash(notesRoot)
	note := func(name, source string, tags ...string) {
		fm := "---\ntitle: " + name + "\nsource: \"" + source + "\"\n"
		if len(tags) > 0 {
			fm += "tags: [\"" + strings.Join(tags, "\", \"") + "\"]\n"
		}
		writeFile(t, filepath.Join(notesRoot, name+".md"), fm+"---\n")
	}
	note("file", lx+"/people/kit.md")
	note("folder", lxHome+"/people/")
	note("record", lx+"/people/kit")
	note("own", notes+"/file.md")
	note("root", lx)
	note("elsewhere", "/nowhere/at/all/people/kit.md", "~/projects/gone")
	note("lookalike", lx+"-old/people/gone.md")
	writeFile(t, filepath.Join(lxRoot, ".gitignore"), "*.pdf\noutput/\n")
	note("ignored", lx+"/typst/poster/poster.pdf", lxHome+"/typst/poster/output")
	note("gone", lx+"/people/ann.md", lxHome+"/typst/poster", notes+"/data/missing.csv")
	got, err := wiz(t, "", "validate", "notes")
	if !errors.Is(err, errProblems) {
		t.Fatalf("got %v:\n%s", err, got)
	}
	var found []string
	for line := range strings.Lines(got) {
		if strings.Contains(line, "which isn't in the") {
			found = append(found, strings.TrimSpace(line))
		}
	}
	slices.Sort(found)
	want := []string{
		"- [[gone]]: names `" + lx + "/people/ann.md`, which isn't in the lx vault; fix the path, or take it out if the file has gone",
		"- [[gone]]: names `" + lxHome + "/typst/poster`, which isn't in the lx vault; fix the path, or take it out if the file has gone",
		"- [[gone]]: names `" + notes + "/data/missing.csv`, which isn't in the notes vault; fix the path, or take it out if the file has gone",
	}
	slices.Sort(want)
	if !slices.Equal(found, want) {
		t.Errorf("path problems:\n%s\nwant:\n%s\nall:\n%s", strings.Join(found, "\n"), strings.Join(want, "\n"), got)
	}
}

func TestUnclaimedMarkdownIsReported(t *testing.T) {
	newVault(t, map[string]string{"stray/thing.md": "# Thing\n", "people/x.md": "---\ntitle: X\n---\n"})
	got, err := wiz(t, "", "validate")
	if !errors.Is(err, errProblems) || !strings.Contains(got, "[[stray/thing]]: is a Markdown file that no type claims") {
		t.Errorf("got %v:\n%s", err, got)
	}
}

func TestValidateJSON(t *testing.T) {
	root := newVault(t, map[string]string{"stray/thing.md": "# Thing\n"})
	decode := func() []map[string]any {
		t.Helper()
		got, _ := wiz(t, "", "validate", "-json")
		var results []map[string]any
		if err := json.Unmarshal([]byte(got), &results); err != nil || len(results) != 1 {
			t.Fatalf("validate -json: %v\n%s", err, got)
		}
		return results
	}
	problems, _ := decode()[0]["problems"].([]any)
	if len(problems) != 1 {
		t.Fatalf("want one problem, got %v", problems)
	}
	if p := problems[0].(map[string]any); len(p) != 2 || p["path"] != "stray/thing.md" || !strings.Contains(p["message"].(string), "no type claims") {
		t.Errorf("problem: %v", p)
	}
	if err := os.Remove(filepath.Join(root, "stray/thing.md")); err != nil {
		t.Fatal(err)
	}
	if problems, ok := decode()[0]["problems"].([]any); !ok || len(problems) != 0 {
		t.Errorf("a clean vault's problems should be [], got %#v", decode()[0]["problems"])
	}
}

// An editor puts a problem on the field or link it names.
func TestValidateJSONNamesTheFieldOrLink(t *testing.T) {
	newVault(t, map[string]string{
		"tasks/2026-10-01-plan.md": "---\ntitle: Plan\nstatus: maybe\nbogus: 1\n---\n\nAsk [[people/nobody]].\n",
	})
	got, _ := wiz(t, "", "validate", "-json")
	var results []struct {
		Problems []vault.Problem `json:"problems"`
	}
	if err := json.Unmarshal([]byte(got), &results); err != nil {
		t.Fatalf("validate -json: %v\n%s", err, got)
	}
	var about []string
	for _, p := range results[0].Problems {
		about = append(about, p.Field+"|"+p.Link)
	}
	slices.Sort(about)
	if want := []string{"bogus|", "status|", "|people/nobody"}; !slices.Equal(about, want) {
		t.Errorf("got %q, want %q", about, want)
	}
}

func TestEscapedAliasesInTables(t *testing.T) {
	lxRoot, _ := twoVaults(t, map[string]string{
		"people/kit.md":            "---\ntitle: Kit Marlowe\n---\n",
		"notes/2026-10-01-call.md": "---\ntitle: Call\n---\n| who | why |\n|---|---|\n| [[people/kit\\|Kit]] | [[people/kit#role\\|lead]] |\n",
	}, nil)
	if got := mustWiz(t, "", "validate", "lx"); strings.Contains(got, "doesn't exist") {
		t.Errorf("escaped aliases should resolve:\n%s", got)
	}
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "rename", "lx:people/kit.md", "people/kit-marlowe.md")
	if got := read(t, filepath.Join(lxRoot, "notes/2026-10-01-call.md")); got != "---\ntitle: Call\n---\n| who | why |\n|---|---|\n| [[people/kit-marlowe\\|Kit]] | [[people/kit-marlowe#role\\|lead]] |\n" {
		t.Errorf("relinked table:\n%s", got)
	}
}

func TestCrossVaultLinks(t *testing.T) {
	twoVaults(t, map[string]string{
		"people/kit-marlowe.md":     "---\ntitle: Kit Marlowe\n---\n",
		"notes/2026-10-01-leaky.md": "---\ntitle: Leaky\n---\nSee [[notes:thoughts]].\n",
	}, map[string]string{
		"thoughts.md":  "# Thoughts\nAsk [[lx:people/kit-marlowe|Kit]], not [[lx:people/nobody]] or [[elsewhere:x/y]]. [[notes:people/me]]\n",
		"people/me.md": "---\ntitle: Me\n---\n",
	})
	got, err := wiz(t, "", "validate", "-all")
	if !errors.Is(err, errProblems) {
		t.Fatalf("want problems, got %v\n%s", err, got)
	}
	for _, want := range []string{
		"[[notes/2026-10-01-leaky]]: links into the notes vault, but the lx vault links to nothing outside it",
		"[[thoughts]]: links to `lx:people/nobody`, which doesn't exist in the lx vault",
		"[[thoughts]]: links into the elsewhere vault, which this machine doesn't know",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	for _, clean := range []string{"kit-marlowe", "people/me"} {
		if strings.Contains(got, clean+"`") {
			t.Errorf("%s should resolve:\n%s", clean, got)
		}
	}
}

func TestLinksOutListsTheVaultsLinkedInto(t *testing.T) {
	config, err := os.ReadFile(filepath.Join(testdata, "notes", "mdbase.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	lxRoot, notesRoot := twoVaults(t, map[string]string{
		"people/kit.md": "---\ntitle: Kit Marlowe\n---\n",
	}, map[string]string{
		"mdbase.yaml": string(config) + "links_out: [elsewhere]\n",
		"thoughts.md": "# Thoughts\nAsk [[lx:people/kit]].\n",
	})
	got, err := wiz(t, "", "validate", "notes")
	if !errors.Is(err, errProblems) || !strings.Contains(got, "[[thoughts]]: links into the lx vault, but the notes vault links only into elsewhere; take the link out, or ask an admin to add lx to `links_out`") {
		t.Errorf("got %v:\n%s", err, got)
	}
	// A rename in lx leaves alone a vault that may not link into it.
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "rename", "lx:people/kit.md", "people/kit-marlowe.md")
	if got := read(t, filepath.Join(notesRoot, "thoughts.md")); got != "# Thoughts\nAsk [[lx:people/kit]].\n" {
		t.Errorf("relinked a vault that may not link into lx:\n%s", got)
	}
}

func TestLinksOutMustNameVaults(t *testing.T) {
	config, err := os.ReadFile(filepath.Join(testdata, "notes", "mdbase.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"all", "[Ben Vault]"} {
		twoVaults(t, nil, map[string]string{"mdbase.yaml": string(config) + "links_out: " + bad + "\n"})
		if _, err := wiz(t, "", "validate", "notes"); err == nil || !strings.Contains(err.Error(), "`links_out` must be none or a list of vault names") {
			t.Errorf("links_out: %s: got %v", bad, err)
		}
	}
}

func TestRenameMovesBetweenVaults(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{
		"people/kit.md": "---\ntitle: Kit Marlowe\n---\n",
	}, map[string]string{
		"people/ann.md": "---\ntitle: Ann\n---\nWorks with [[lx:people/kit]] and [[people/bo|Bo]], not `[[toml]]`.\n",
		"people/bo.md":  "---\ntitle: Bo\n---\n",
		"thoughts.md":   "# Thoughts\nAsk [[people/ann]] about [[people/bo]].\n",
	})
	for _, root := range []string{lxRoot, notesRoot} {
		gitIn(t, root, "config", "user.name", "test")
		gitIn(t, root, "config", "user.email", "test@example.com")
	}
	// Ann alone would leave lx linking to Bo in notes, which lx may not.
	_, err := wiz(t, "", "rename", "notes:people/ann.md", "lx:people/ann.md")
	if err == nil || !strings.Contains(err.Error(), "lx:people/ann.md would link to notes:people/bo, but the lx vault links to nothing outside it") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(notesRoot, "people/ann.md")); err != nil {
		t.Errorf("a refused move moved the file: %v", err)
	}
	if _, err := wiz(t, "notes:people/ann.md\tlx:people/ann.md\nnotes:people/ann.md\tlx:people/ann2.md\n", "rename", "-"); err == nil || !strings.Contains(err.Error(), "notes:people/ann.md is moved twice") {
		t.Errorf("moving a file twice should be refused: %v", err)
	}
	// Moved together, their links stay inside lx, and notes follows them.
	got := mustWiz(t, "notes:people/ann.md\tlx:people/ann.md\nnotes:people/bo.md\tlx:people/bo.md\n", "rename", "-")
	// Each move once, from and to, then each vault's relinks and commit.
	if !regexp.MustCompile(`^renamed notes:people/ann.md to lx:people/ann.md\nrenamed notes:people/bo.md to lx:people/bo.md\n` +
		`(lx: committed [0-9a-f]+; wiz sync lx shares it\nnotes: relinked thoughts.md; not committed; wiz sync notes commits and shares it\n|` +
		`notes: relinked thoughts.md; not committed; wiz sync notes commits and shares it\nlx: committed [0-9a-f]+; wiz sync lx shares it\n)$`).MatchString(got) {
		t.Errorf("what the rename said:\n%s", got)
	}
	if got := read(t, filepath.Join(lxRoot, "people/ann.md")); got != "---\ntitle: Ann\n---\nWorks with [[people/kit]] and [[people/bo|Bo]], not `[[toml]]`.\n" {
		t.Errorf("moved record's links:\n%s", got)
	}
	if got := read(t, filepath.Join(notesRoot, "thoughts.md")); got != "# Thoughts\nAsk [[lx:people/ann]] about [[lx:people/bo]].\n" {
		t.Errorf("links into the moved records:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(notesRoot, "people/ann.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the source still has the record: %v", err)
	}
	if files := gitIn(t, lxRoot, "show", "--name-only", "--format=", "HEAD"); files != "people/ann.md\npeople/bo.md\n" {
		t.Errorf("lx's commit: %q", files)
	}
	if got, err := wiz(t, "", "validate", "-all"); err != nil {
		t.Errorf("after the move: %v\n%s", err, got)
	}
}

func TestRenameNamesTextThatStillMentionsTheOldPath(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{
		"people/kit.md": "---\ntitle: Kit Marlowe\n---\nAnn's record was notes:people/ann.\n",
	}, map[string]string{
		"people/ann.md": "---\ntitle: Ann\n---\n",
		"thoughts.md": "# Thoughts\nSee [[people/ann]].\nRun `wiz show notes:people/ann.md` for her.\n" +
			"Her file is people/ann.md, as `[[people/ann]]` in code; people/annex.md and otherpeople/ann.md are others.\n",
	})
	for _, root := range []string{lxRoot, notesRoot} {
		gitIn(t, root, "config", "user.name", "test")
		gitIn(t, root, "config", "user.email", "test@example.com")
	}
	writeFile(t, filepath.Join(notesRoot, "tools/find.sh"), "#!/bin/sh\ncat "+filepath.ToSlash(notesRoot)+"/people/ann.md\n")
	setHome(t, filepath.Dir(notesRoot))
	writeFile(t, filepath.Join(lxRoot, "AGENTS.md"), "Ann was at ~/"+filepath.Base(notesRoot)+"/people/ann.md.\nCole is people/kit.md.\n")
	got := mustWiz(t, "", "rename", "notes:people/ann.md", "lx:people/ann.md")
	_, hints, ok := strings.Cut(got, "text still naming an old location, which a move leaves alone; change it by hand:\n")
	if !ok {
		t.Fatalf("no mentions reported:\n%s", got)
	}
	want := []string{
		"- lx:AGENTS.md:1 names notes:people/ann.md: Ann was at ~/" + filepath.Base(notesRoot) + "/people/ann.md.",
		"- lx:people/kit.md:4 names notes:people/ann.md: Ann's record was notes:people/ann.",
		"- notes:thoughts.md:3 names notes:people/ann.md: Run `wiz show notes:people/ann.md` for her.",
		"- notes:thoughts.md:4 names notes:people/ann.md: Her file is people/ann.md, as `[[people/ann]]` in code; people/annex.md and otherpeople/ann.md are others.",
		"- notes:tools/find.sh:2 names notes:people/ann.md: cat " + filepath.ToSlash(notesRoot) + "/people/ann.md",
	}
	if hints != strings.Join(want, "\n")+"\n" {
		t.Errorf("mentions:\n%s\nwant:\n%s", hints, strings.Join(want, "\n"))
	}
	var out struct {
		Writes []struct {
			Vault string `json:"vault"`
		} `json:"writes"`
		Mentions []vault.Mention `json:"mentions"`
	}
	if err := json.Unmarshal([]byte(mustWiz(t, "", "rename", "-json", "lx:people/kit.md", "lx:people/kit-marlowe.md")), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Writes) != 1 || out.Writes[0].Vault != "lx" || len(out.Mentions) != 1 {
		t.Fatalf("rename -json: %+v", out)
	}
	if m := out.Mentions[0]; m.Vault != "lx" || m.Path != "AGENTS.md" || m.Moved != "lx:people/kit.md" || m.Line != 2 {
		t.Errorf("rename -json mention: %+v", m)
	}
}

func TestRenameRefusesAMoveIntoAVaultItsLinkersMayNotReach(t *testing.T) {
	lxRoot, _ := twoVaults(t, map[string]string{
		"people/kit.md":            "---\ntitle: Kit Marlowe\n---\n",
		"notes/2026-10-01-call.md": "---\ntitle: Call\nabout: [\"[[people/kit]]\"]\n---\n",
	}, nil)
	_, err := wiz(t, "", "rename", "lx:people/kit.md", "notes:people/kit.md")
	if err == nil || !strings.Contains(err.Error(), "lx:notes/2026-10-01-call.md would link to notes:people/kit") {
		t.Fatalf("got %v", err)
	}
	if got := read(t, filepath.Join(lxRoot, "notes/2026-10-01-call.md")); !strings.Contains(got, "[[people/kit]]") {
		t.Errorf("a refused move rewrote a link:\n%s", got)
	}
}

func TestRenameNeedsATypeInTheOtherVault(t *testing.T) {
	twoVaults(t, nil, map[string]string{"people/ann.md": "---\ntitle: Ann\n---\n"})
	if _, err := wiz(t, "", "rename", "notes:people/ann.md", "lx:somewhere/ann.md"); err == nil || !strings.Contains(err.Error(), "no type in the lx vault claims somewhere/ann.md") {
		t.Errorf("got %v", err)
	}
}

func TestRenameWithinAVaultLeavesItsOtherLinksAlone(t *testing.T) {
	lxRoot, _ := twoVaults(t, map[string]string{
		"notes/2026-10-01-leaky.md": "---\ntitle: Leaky\n---\nSee [[notes:thoughts]].\n",
	}, map[string]string{"thoughts.md": "# Thoughts\n"})
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "rename", "lx:notes/2026-10-01-leaky.md", "notes/2026-10-01-still-leaky.md")
	if got := read(t, filepath.Join(lxRoot, "notes/2026-10-01-still-leaky.md")); !strings.Contains(got, "[[notes:thoughts]]") {
		t.Errorf("rewrote a link the rename didn't touch:\n%s", got)
	}
}

func TestRenameMendsALinkByMovingItsTarget(t *testing.T) {
	// lx may not link into notes, so moving the target into lx mends the link.
	lxRoot, _ := twoVaults(t, map[string]string{
		"notes/2026-10-01-leaky.md": "---\ntitle: Leaky\n---\nSee [[notes:people/ann]].\n",
	}, map[string]string{"people/ann.md": "---\ntitle: Ann\n---\n"})
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "rename", "notes:people/ann.md", "lx:people/ann.md")
	if got := read(t, filepath.Join(lxRoot, "notes/2026-10-01-leaky.md")); !strings.Contains(got, "See [[people/ann]].") {
		t.Errorf("left the link pointing at the old vault:\n%s", got)
	}
}

func TestARefusedWriteTouchesNothing(t *testing.T) {
	_, root := twoVaults(t, nil, map[string]string{"tasks/2026-10-02-ring-ann.md": "---\ntitle: Ring Ann\nstatus: open\n---\n"})
	task := filepath.Join(root, "tasks/2026-10-02-ring-ann.md")
	long := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(task, long, long); err != nil {
		t.Fatal(err)
	}
	if _, err := wiz(t, "", "update", "notes:tasks/2026-10-02-ring-ann", "-set", "status=maybe"); err == nil {
		t.Fatal("an invalid update should be refused")
	}
	if info, err := os.Stat(task); err != nil || !info.ModTime().Equal(long) {
		t.Errorf("the refused update rewrote the file: %v %v", info.ModTime(), err)
	}
	// A refused record doesn't leave its folder behind either.
	if _, err := wiz(t, "", "add", "notes", "note", "-title", "Bad", "-set", "nonsense=1"); err == nil {
		t.Fatal("an invalid add should be refused")
	}
	if _, err := os.Stat(filepath.Join(root, "notes")); err == nil {
		t.Error("the refused add made its folder")
	}
	// A write that goes through leaves only the record.
	mustWiz(t, "", "update", "notes:tasks/2026-10-02-ring-ann", "-set", "status=done")
	if got := read(t, task); got != "---\ntitle: Ring Ann\nstatus: done\n---\n" {
		t.Errorf("updated task:\n%s", got)
	}
	if status := gitIn(t, root, "status", "--porcelain", "--untracked-files=all"); status != " M tasks/2026-10-02-ring-ann.md\n" {
		t.Errorf("the write left more than the record: %q", status)
	}
}

func TestUpdateWritesSeveralRecordsOrNone(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, nil, map[string]string{
		"tasks/2026-10-02-ring-ann.md": "---\ntitle: Ring Ann\nstatus: open\n---\n",
		"tasks/2026-10-03-ring-bo.md":  "---\ntitle: Ring Bo\nstatus: open\n---\n",
	})
	ann, bo := "notes:tasks/2026-10-02-ring-ann.md", "notes:tasks/2026-10-03-ring-bo.md"

	// One record that would gain a problem keeps the other from being written.
	writeFile(t, filepath.Join(notesRoot, "tasks/2026-10-03-ring-bo.md"), "---\ntitle: Ring Bo\nstatus: open\ndue_date: someday\n---\n")
	gitIn(t, notesRoot, "commit", "-qam", "bo has a problem already")
	if _, err := wiz(t, "", "update", ann, bo, "-set", "status=maybe"); err == nil ||
		!strings.Contains(err.Error(), "nothing was written") || !strings.Contains(err.Error(), "notes:tasks/2026-10-02-ring-ann.md: ") {
		t.Fatalf("an update giving a record a problem: %v", err)
	}
	if status := gitIn(t, notesRoot, "status", "--porcelain"); status != "" {
		t.Fatalf("a refused update wrote: %q", status)
	}
	// A problem a record already had doesn't stop it.
	mustWiz(t, "", "update", ann, bo, "-set", "status=done")
	for _, f := range []string{"tasks/2026-10-02-ring-ann.md", "tasks/2026-10-03-ring-bo.md"} {
		if got := read(t, filepath.Join(notesRoot, f)); !strings.Contains(got, "status: done") {
			t.Errorf("%s:\n%s", f, got)
		}
	}

	// Where the vault commits on write, the records share one commit.
	writeFile(t, filepath.Join(lxRoot, "tasks/2026-10-04-send-invoice.md"), "---\ntitle: Send invoice\nstatus: open\n---\n")
	writeFile(t, filepath.Join(lxRoot, "tasks/2026-10-05-chase-invoice.md"), "---\ntitle: Chase invoice\nstatus: open\n---\n")
	gitIn(t, lxRoot, "add", ".")
	gitIn(t, lxRoot, "commit", "-qm", "tasks")
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "update", "lx:tasks/2026-10-04-send-invoice.md", "lx:tasks/2026-10-05-chase-invoice.md", "-set", "status=done", "-m", "invoices done")
	if files := gitIn(t, lxRoot, "show", "--name-only", "--format=%s", "HEAD"); files != "invoices done\n\ntasks/2026-10-04-send-invoice.md\ntasks/2026-10-05-chase-invoice.md\n" {
		t.Errorf("the commit: %q", files)
	}

	if _, err := wiz(t, "", "update", ann, "lx:tasks/2026-10-04-send-invoice.md", "-set", "status=open"); err == nil ||
		!strings.Contains(err.Error(), "these records must all be in notes") {
		t.Errorf("an update across vaults: %v", err)
	}
}

func TestUpdatePutsBackWhatItWroteWhenALaterWriteFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder that can't be written to")
	}
	_, root := twoVaults(t, nil, map[string]string{
		"people/ann-lee.md":            "---\ntitle: Ann Lee\n---\n",
		"tasks/2026-10-02-ring-ann.md": "---\ntitle: Ring Ann\nstatus: open\n---\n",
	})
	tasks := filepath.Join(root, "tasks")
	if err := os.Chmod(tasks, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(tasks, 0o755) })
	// people/ sorts first, so Ann is written before the task's write fails.
	_, err := wiz(t, "", "update", "notes:people/ann-lee.md", "notes:tasks/2026-10-02-ring-ann.md", "-set", "title=Changed")
	if err == nil || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("an update that can't write its second record: %v", err)
	}
	if got := read(t, filepath.Join(root, "people/ann-lee.md")); got != "---\ntitle: Ann Lee\n---\n" {
		t.Errorf("the first record wasn't put back:\n%s", got)
	}
}

func TestRenameStaysWithinVaults(t *testing.T) {
	_, root := twoVaults(t, nil, map[string]string{"tasks/2026-10-02-ring-ann.md": "---\ntitle: Ring Ann\nstatus: open\n---\n"})
	writeFile(t, filepath.Join(root, "tasks/2026-10-03-new.md"), "---\ntitle: New\nstatus: open\n---\n") // untracked
	for _, from := range []string{"notes:tasks/2026-10-02-ring-ann.md", "notes:tasks/2026-10-03-new.md"} {
		for _, to := range []string{"notes:../escaped.md", "../escaped.md", "notes:tasks/../../escaped.md"} {
			if _, err := wiz(t, "", "rename", from, to); err == nil || !strings.Contains(err.Error(), "outside the notes vault") {
				t.Errorf("rename %s %s should be refused as outside the vault: %v", from, to, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escaped.md")); err == nil {
		t.Error("a file left its vault")
	}
	if status := gitIn(t, root, "status", "--porcelain"); status != "?? tasks/2026-10-03-new.md\n" {
		t.Errorf("the refused renames changed the vault: %q", status)
	}
}

func TestRenameUndoesABatchThatFailsPartway(t *testing.T) {
	lxRoot, _ := twoVaults(t, map[string]string{
		"people/ann.md":            "---\ntitle: Ann\n---\n",
		"people/bob.md":            "---\ntitle: Bob\n---\n",
		"notes/2026-10-01-call.md": "---\ntitle: Call\n---\nWith [[people/ann]] and [[people/bob]].\n",
	}, nil)
	writeFile(t, filepath.Join(lxRoot, "people/cy.md"), "---\ntitle: Cy\n---\n") // untracked
	// The first two moves go through; the third needs a folder where the
	// first has just put a file.
	_, err := wiz(t, "lx:people/ann.md\tpeople/staff/ann.md\nlx:people/cy.md\tpeople/staff/cy.md\nlx:people/bob.md\tpeople/staff/ann.md/bob.md\n", "rename", "-")
	if err == nil || !strings.Contains(err.Error(), "nothing was moved") {
		t.Fatalf("the batch should fail and say nothing moved: %v", err)
	}
	if status := gitIn(t, lxRoot, "status", "--porcelain"); status != "?? people/cy.md\n" {
		t.Errorf("the failed batch left changes: %q", status)
	}
	if _, err := os.Stat(filepath.Join(lxRoot, "people/staff")); err == nil {
		t.Error("the failed batch left the folder it made")
	}
	if got := read(t, filepath.Join(lxRoot, "notes/2026-10-01-call.md")); !strings.Contains(got, "[[people/ann]] and [[people/bob]]") {
		t.Errorf("the failed batch relinked a note:\n%s", got)
	}
}

func TestRemoveDeletesFilesAndCommitsWhereTheVaultDoes(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{
		"tasks/2026-10-01-thank.md": "---\ntitle: Thank\nstatus: open\n---\n",
	}, map[string]string{"thoughts.md": "# Thoughts\n", "ideas.md": "# Ideas\n"})
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	got := mustWiz(t, "", "remove", "lx:tasks/2026-10-01-thank", "notes:thoughts.md", "notes:thoughts.md")
	head := strings.TrimSpace(gitIn(t, lxRoot, "rev-parse", "--short=10", "HEAD"))
	if want := "removed lx:tasks/2026-10-01-thank.md (committed " + head + "; wiz sync lx shares it)\n" +
		"removed notes:thoughts.md (not committed; wiz sync notes commits and shares it)\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if subject := gitIn(t, lxRoot, "log", "-1", "--format=%s"); subject != "tasks: remove 2026-10-01-thank.md\n" {
		t.Errorf("lx's commit: %q", subject)
	}
	if status := gitIn(t, lxRoot, "status", "--porcelain"); status != "" {
		t.Errorf("lx left uncommitted: %q", status)
	}
	// Syncing the removed file has nothing left to commit.
	out, err := wiz(t, "", "sync", "lx", "-local", "-m", "again", filepath.Join(lxRoot, "tasks/2026-10-01-thank.md"))
	if err != nil || out != "no changes to commit in tasks/2026-10-01-thank.md\nSaved locally; not shared\n" {
		t.Errorf("sync of a removed file: %v\n%s", err, out)
	}
	if status := gitIn(t, notesRoot, "status", "--porcelain"); status != " D thoughts.md\n" {
		t.Errorf("notes, which defers commits: %q", status)
	}
	if got := mustWiz(t, "", "remove", "-json", "notes:ideas.md"); got != "{\n  \"writes\": [\n    {\n      \"vault\": \"notes\",\n      \"paths\": [\n        \"ideas.md\"\n      ]\n    }\n  ]\n}\n" {
		t.Errorf("-json: %s", got)
	}
}

func TestRemoveRefusesWhileAnythingLinksToTheFile(t *testing.T) {
	lx := map[string]string{
		"people/kit.md":             "---\ntitle: Kit Marlowe\n---\n",
		"notes/2026-10-01-call.md":  "---\ntitle: Call\nabout: [\"[[people/kit]]\"]\n---\nWith [[people/kit|Kit]].\n",
		"tasks/2026-10-01-thank.md": "---\ntitle: Thank\nagent: \"[[people/kit]]\"\n---\n",
		"notes/2026-10-02-chat.md":  "---\ntitle: Chat\n---\nWith [[kit]].\n",
		"notes/2026-10-03-code.md":  "---\ntitle: Code\n---\nWrite `[[people/kit]]` for a link.\n",
	}
	lxRoot, _ := twoVaults(t, lx, map[string]string{
		"thoughts.md": "# Thoughts\nAsk [[lx:people/kit]] about [[people/kit]].\n",
	})
	out, err := wiz(t, "", "remove", "lx:people/kit.md")
	want := "nothing was removed, because these still link to it:\n" +
		"- lx:notes/2026-10-01-call.md links to [[people/kit]]\n" +
		"- lx:notes/2026-10-02-chat.md links to [[kit]]\n" +
		"- lx:tasks/2026-10-01-thank.md links to [[people/kit]]\n" +
		"- notes:thoughts.md links to [[lx:people/kit]]\n" +
		"Take the links out, or remove the linking files too"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q\n%s", err, want, out)
	}
	if got := read(t, filepath.Join(lxRoot, "people/kit.md")); got != lx["people/kit.md"] {
		t.Errorf("refused, yet people/kit.md changed:\n%s", got)
	}

	// Removing the linkers with it leaves nothing linking.
	gitIn(t, lxRoot, "config", "user.name", "test")
	gitIn(t, lxRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "remove", "lx:people/kit.md", "lx:notes/2026-10-01-call.md", "lx:notes/2026-10-02-chat.md",
		"lx:tasks/2026-10-01-thank.md", "notes:thoughts.md")
	if files := gitIn(t, lxRoot, "show", "--name-only", "--format=%s", "HEAD"); files != "remove 4 files\n\nnotes/2026-10-01-call.md\nnotes/2026-10-02-chat.md\npeople/kit.md\ntasks/2026-10-01-thank.md\n" {
		t.Errorf("the removal's commit: %q", files)
	}
}

func TestRemoveRefusesAFolder(t *testing.T) {
	twoVaults(t, map[string]string{"people/kit.md": "---\ntitle: Kit Marlowe\n---\n"}, nil)
	if _, err := wiz(t, "", "remove", "lx:people"); err == nil || !strings.Contains(err.Error(), "lx:people is a folder; name the files in it") {
		t.Fatalf("got %v", err)
	}
}

func TestSyncTakesFilesAsVaultPaths(t *testing.T) {
	_, notesRoot := twoVaults(t, map[string]string{"people/kit.md": "---\ntitle: Kit Marlowe\n---\n"}, map[string]string{"thoughts.md": "# Thoughts\n"})
	gitIn(t, notesRoot, "config", "user.name", "test")
	gitIn(t, notesRoot, "config", "user.email", "test@example.com")
	writeFile(t, filepath.Join(notesRoot, "thoughts.md"), "# Thoughts\nMore.\n")
	writeFile(t, filepath.Join(notesRoot, "ideas.md"), "# Ideas\n")

	// Outside any vault, the files name the vault to sync.
	out, err := wiz(t, "", "sync", "-local", "-m", "thoughts", "notes:thoughts.md")
	if err != nil || !strings.HasSuffix(out, "Saved locally; not shared\n") {
		t.Fatalf("sync by vault:path: %v\n%s", err, out)
	}
	if files := gitIn(t, notesRoot, "show", "--name-only", "--format=%s", "HEAD"); files != "thoughts\n\nthoughts.md\n" {
		t.Errorf("the commit: %q", files)
	}
	if status := gitIn(t, notesRoot, "status", "--porcelain"); status != "?? ideas.md\n" {
		t.Errorf("committed more than it was given: %q", status)
	}

	for _, args := range [][]string{
		{"sync", "notes", "-local", "-m", "x", "lx:people/kit.md"},
		{"sync", "-local", "-m", "x", "notes:ideas.md", "lx:people/kit.md"},
	} {
		if _, err := wiz(t, "", args...); err == nil || !strings.Contains(err.Error(), "lx:people/kit.md is in the lx vault, and these files must all be in notes") {
			t.Errorf("wiz %q: %v", args, err)
		}
	}
	for _, args := range [][]string{{"path", "notes:../x.md"}, {"sync", "-local", "-m", "x", "notes:../x.md"}} {
		if _, err := wiz(t, "", args...); err == nil || !strings.Contains(err.Error(), "notes:../x.md is outside the notes vault") {
			t.Errorf("wiz %q: %v", args, err)
		}
	}
}

func TestSyncOfAMovedFileCommitsTheWholeMove(t *testing.T) {
	_, notesRoot := twoVaults(t, nil, map[string]string{"thoughts.md": "# Thoughts\n", "ideas.md": "# Ideas\n"})
	gitIn(t, notesRoot, "config", "user.name", "test")
	gitIn(t, notesRoot, "config", "user.email", "test@example.com")
	mustWiz(t, "", "rename", "notes:thoughts.md", "notes:musings.md")
	writeFile(t, filepath.Join(notesRoot, "ideas.md"), "# Ideas\nMore.\n")

	// Naming only the file's new path still commits the move, not a copy
	// that leaves the old path's removal staged.
	out, err := wiz(t, "", "sync", "-local", "-m", "move", "notes:musings.md", "notes:ideas.md")
	if err != nil || !strings.HasSuffix(out, "Saved locally; not shared\n") {
		t.Fatalf("sync: %v\n%s", err, out)
	}
	if files := gitIn(t, notesRoot, "show", "--name-status", "--no-renames", "--format=", "HEAD"); files != "M\tideas.md\nA\tmusings.md\nD\tthoughts.md\n" {
		t.Errorf("the commit: %q", files)
	}
	if status := gitIn(t, notesRoot, "status", "--porcelain"); status != "" {
		t.Errorf("left uncommitted: %q", status)
	}
}

func TestSyncHoldsANamedFileToTheChecksOfAWrite(t *testing.T) {
	_, root := twoVaults(t, nil, map[string]string{
		"people/ann.md": "---\ntitle: Ann\nfrom: nowhere\n---\n",
		"people/bob.md": "---\ntitle: Bob\n---\n",
	})
	gitIn(t, root, "config", "user.name", "test")
	gitIn(t, root, "config", "user.email", "test@example.com")

	// An edit that links to nothing is refused, and nothing is committed.
	writeFile(t, filepath.Join(root, "people/bob.md"), "---\ntitle: Bob\n---\n\nWorks with [[people/cy]].\n")
	out, err := wiz(t, "", "sync", "-local", "-m", "bob", "notes:people/bob.md")
	if err == nil || !strings.Contains(out, "people/bob.md links to `people/cy`, which doesn't exist") || !strings.Contains(out, "nothing was committed") {
		t.Fatalf("sync of a dangling link: %v\n%s", err, out)
	}
	if log := gitIn(t, root, "log", "--format=%s"); log != "init\n" {
		t.Errorf("committed anyway: %q", log)
	}

	// Once the link resolves, both commit together.
	writeFile(t, filepath.Join(root, "people/cy.md"), "---\ntitle: Cy\n---\n")
	if out, _ := wiz(t, "", "sync", "-local", "-m", "bob and cy", "notes:people/bob.md", "notes:people/cy.md"); !strings.Contains(out, "committed") {
		t.Errorf("sync once the link resolves:\n%s", out)
	}

	// A problem the file already had doesn't hold back an unrelated edit.
	writeFile(t, filepath.Join(root, "people/ann.md"), "---\ntitle: Ann Lee\nfrom: nowhere\n---\n")
	out, err = wiz(t, "", "sync", "-local", "-m", "ann", "notes:people/ann.md")
	if !strings.Contains(out, "committed") {
		t.Errorf("sync of an already-flawed file: %v\n%s", err, out)
	}
}

func TestAOneLetterVaultIsReferencedAndADriveIsNot(t *testing.T) {
	config, err := os.ReadFile(filepath.Join(testdata, "notes", "mdbase.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_, notesRoot := twoVaults(t, nil, map[string]string{"thoughts.md": "# Thoughts\nSee [[n:ideas]].\n"})
	nRoot := t.TempDir()
	writeFixture(t, nRoot, filepath.Join(testdata, "notes"), map[string]string{
		"mdbase.yaml": strings.Replace(string(config), "name: notes", "name: n", 1),
		"ideas.md":    "# Ideas\n",
	})
	gitIn(t, nRoot, "init", "-q", "-b", "main")
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	reg["n"] = nRoot
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}

	if got := mustWiz(t, "", "show", "n:ideas.md"); got != "# Ideas\n" {
		t.Errorf("show n:ideas.md: %q", got)
	}
	// A link into n reads the reference the same way.
	if got := mustWiz(t, "", "validate", "notes"); got != "No problems found.\n" {
		t.Errorf("validate notes, which links to [[n:ideas]]:\n%s", got)
	}
	if got := mustWiz(t, "", "path", "n:ideas.md"); got != filepath.Join(nRoot, "ideas.md")+"\n" {
		t.Errorf("path n:ideas.md: %q", got)
	}
	// Run in notes, c:/ideas.md is a path there, not a vault called c.
	t.Chdir(notesRoot)
	for _, ref := range []string{"c:/ideas.md", `c:\ideas.md`} {
		if _, err := wiz(t, "", "show", ref); err == nil || strings.Contains(err.Error(), "vault called") {
			t.Errorf("show %s: %v", ref, err)
		}
	}
}

func TestEveryCommandKeepsAVaultPathInsideItsVault(t *testing.T) {
	twoVaults(t, map[string]string{"people/kit.md": "---\ntitle: Kit Marlowe\n---\n"}, map[string]string{"thoughts.md": "# Thoughts\n"})
	for _, args := range [][]string{
		{"path", "notes:../x.md"},
		{"show", "notes:../x.md"},
		{"update", "notes:../x.md", "-set", "title=x"},
		{"append", "notes:../x.md"},
		{"remove", "notes:../x.md"},
		{"rename", "notes:../x.md", "notes:y.md"},
		{"rename", "notes:thoughts.md", "notes:../y.md"},
		{"rename", "notes:thoughts.md", "../y.md"},
		{"search", "-like", "notes:../x.md"},
		{"sync", "-local", "-m", "x", "notes:../x.md"},
	} {
		_, err := wiz(t, "more\n", args...)
		if err == nil || !strings.Contains(err.Error(), "is outside the notes vault") {
			t.Errorf("wiz %q: %v", args, err)
		}
	}
}

func TestRenameTakesAnAbsoluteNewPathFromTheFolder(t *testing.T) {
	_, notesRoot := twoVaults(t, nil, map[string]string{"thoughts.md": "# Thoughts\n"})
	mustWiz(t, "", "rename", "notes:thoughts.md", filepath.Join(notesRoot, "musings.md"))
	if got := read(t, filepath.Join(notesRoot, "musings.md")); got != "# Thoughts\n" {
		t.Errorf("musings.md: %q", got)
	}
}

func TestEveryWriteGivesTheSameJSON(t *testing.T) {
	twoVaults(t, nil, nil)
	// notes defers its commits, so no write here has a commit to name.
	one := "{\n  \"vault\": \"notes\",\n  \"paths\": [\n    \"notes/2026-10-29-call.md\"\n  ]\n}\n"
	if got := mustWiz(t, "", "add", "notes", "note", "-title", "Call", "-json"); got != one {
		t.Errorf("add -json: %s", got)
	}
	if got := mustWiz(t, "", "update", "notes:notes/2026-10-29-call.md", "-set", "title=A call", "-json"); got != one {
		t.Errorf("update -json: %s", got)
	}
	if got := mustWiz(t, "More.\n", "append", "notes:notes/2026-10-29-call.md", "-json"); got != one {
		t.Errorf("append -json: %s", got)
	}
	many := "{\n  \"writes\": [\n    {\n      \"vault\": \"notes\",\n      \"paths\": [\n        \"notes/2026-10-29-call.md\",\n        \"notes/2026-10-29-chat.md\"\n      ]\n    }\n  ],\n  \"mentions\": []\n}\n"
	if got := mustWiz(t, "", "rename", "-json", "notes:notes/2026-10-29-call.md", "notes:notes/2026-10-29-chat.md"); got != many {
		t.Errorf("rename -json: %s", got)
	}
}

func TestRenameAndRemoveRefuseWhileARegisteredVaultWontOpen(t *testing.T) {
	_, notesRoot := twoVaults(t, nil, map[string]string{"thoughts.md": "# Thoughts\n"})
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	reg["gone"] = filepath.Join(t.TempDir(), "gone")
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	where, err := registry.Path()
	if err != nil {
		t.Fatal(err)
	}
	for cmd, args := range map[string][]string{
		"remove": {"remove", "notes:thoughts.md"},
		"rename": {"rename", "notes:thoughts.md", "notes:musings.md"},
	} {
		_, err := wiz(t, "", args...)
		if err == nil || !strings.HasPrefix(err.Error(), "wiz "+cmd+" changed nothing, because it follows links in every vault this machine knows, and the gone vault: ") ||
			!strings.HasSuffix(err.Error(), "; fix that vault, or take its line out of "+where) {
			t.Errorf("wiz %s: %v", cmd, err)
		}
	}
	if got := read(t, filepath.Join(notesRoot, "thoughts.md")); got != "# Thoughts\n" {
		t.Errorf("thoughts.md changed: %q", got)
	}
}

// add -once appends to the first record of the type that matches, so a job
// that files the same failure again adds to the open task rather than a copy;
// once nothing matches, it adds a record as add does.
func TestAddOnceAppendsToAMatchingRecord(t *testing.T) {
	_, notesRoot := twoVaults(t, nil, map[string]string{
		"tasks/2026-10-20-other.md": "---\ntitle: Rebuild the index\nstatus: open\nunit: other.service\n---\n",
	})
	open := `unit == "disk.service" && status == "open"`
	add := func(body string, more ...string) string {
		args := append([]string{"add", "notes", "task", "-title", "disk.service failed", "-set", "status=open", "-set", "unit=disk.service", "-once", open}, more...)
		return mustWiz(t, body, args...)
	}
	if got := add("First failure.\n"); !strings.HasPrefix(got, "added notes:tasks/2026-10-29-disk-service-failed.md ") {
		t.Errorf("add -once with nothing matching: %q", got)
	}
	if got := add("Second failure.\n", "-json"); got != "{\n  \"vault\": \"notes\",\n  \"paths\": [\n    \"tasks/2026-10-29-disk-service-failed.md\"\n  ]\n}\n" {
		t.Errorf("add -once -json gives a write's one shape: %s", got)
	}
	if got := add(""); !strings.HasPrefix(got, "appended to notes:tasks/2026-10-29-disk-service-failed.md ") {
		t.Errorf("add -once with a blank body names the match: %q", got)
	}
	data, err := os.ReadFile(filepath.Join(notesRoot, "tasks/2026-10-29-disk-service-failed.md"))
	if err != nil || !strings.HasSuffix(string(data), "First failure.\n\nSecond failure.\n") {
		t.Errorf("the open task should hold both failures: %q %v", data, err)
	}
	mustWiz(t, "", "update", "notes:tasks/2026-10-29-disk-service-failed.md", "-set", "status=done")
	if got := add("Third failure.\n", "-name", "disk service failed again"); !strings.HasPrefix(got, "added notes:tasks/2026-10-29-disk-service-failed-again.md ") {
		t.Errorf("add -once once the match is done: %q", got)
	}
	if _, err := wiz(t, "", "add", "notes", "task", "-title", "x", "-set", "status=open", "-once", "unit =="); err == nil {
		t.Error("add -once with a broken expression should fail")
	}
}

func TestMidnightQuery(t *testing.T) {
	twoVaults(t, nil, map[string]string{
		"notes/2026-10-29-test.md": "---\ntitle: Test\nwhen: 2026-10-29T00:00:00+11:00\n---\n",
		"people/sam.md":            "---\ntitle: Sam\n---\n",
	})
	for expr, people := range map[string]bool{`type == "note" && title == "Test"`: false, `type == "note" || type == "person"`: true} {
		got := mustWiz(t, "", "query", "notes", "-json", expr)
		if !strings.Contains(got, "2026-10-29T00:00:00+11:00") || strings.Contains(got, "people/sam") != people {
			t.Errorf("%s: %s", expr, got)
		}
	}
}
