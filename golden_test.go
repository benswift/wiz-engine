package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benswift/wiz-engine/internal/workflow"
)

// update rewrites the golden files from the current output:
// go test -run Golden -update.
var update = flag.Bool("update", false, "rewrite the golden files")

// golden compares got with testdata/golden/name, or rewrites it.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(testdata, "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; run go test -run Golden -update to write it", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from its golden file; if the change is right, run go test -run Golden -update\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

func event(title, start, end string, extra string) string {
	return "---\ntitle: '" + title + "'\nstart_date: '" + start + "'\nend_date: '" + end + "'\n" + extra + "calendar: team\nuid: u\nsource: feed\n---\n"
}

// dancecardVault is the lx fixture with a little of everything the dancecard
// reads, as of 2026-10-23, with Sam Turner as the user.
func dancecardVault(t *testing.T) string {
	t.Helper()
	t.Setenv(workflow.StateEnv, t.TempDir())
	stopClock(t, time.Date(2026, 10, 23, 9, 0, 0, 0, time.UTC))
	root := newVault(t, map[string]string{
		"people/ben-swift.md":            "---\ntitle: Ben Swift\n---\n",
		"people/sam-turner.md":           "---\ntitle: Sam Turner\naliases: [Samuel Turner]\n---\n",
		"orgs/acme.md":                   "---\ntitle: Acme\n---\n",
		"projects/llms-unplugged.md":     "---\ntitle: LLMs Unplugged\naliases: [LX]\n---\n",
		"projects/panic.md":              "---\ntitle: PANIC!\n---\n",
		"tasks/2026-10-01-chase-acme.md": "---\ntitle: Chase Acme\nstatus: open\nagent: \"[[people/ben-swift]]\"\nrequested_by: \"[[people/sam-turner]]\"\ndue_date: 2026-10-20\n---\n",
		"tasks/2026-10-02-book-room.md":  "---\ntitle: Book room\nstatus: open\nagent: \"[[people/sam-turner]]\"\ndue_date: 2026-10-30\ndelivery: \"[[deliveries/2026-09-01-acme-workshop]]\"\n---\n",
		"tasks/2026-10-03-tidy-notes.md": "---\ntitle: Tidy notes\nstatus: open\nagent: \"[[people/sam-turner]]\"\n---\n",
		"tasks/2026-10-04-anyone.md":     "---\ntitle: Anyone\nstatus: open\n---\n",
		"tasks/2026-10-05-finished.md":   "---\ntitle: Finished\nstatus: done\n---\n",
		"deliveries/2026-09-01-acme-workshop.md": "---\ntitle: Acme workshop\nstatus: confirmed\nstart_date: 2026-10-28\n" +
			"organizer: \"[[orgs/acme]]\"\nperformer: [\"[[people/ben-swift]]\"]\nlocation: Birch\n---\n",
		"deliveries/2026-09-02-retreat.md":                   "---\ntitle: Retreat\nstatus: enquiry\nstart_date: 2026-10-20\nend_date: 2026-10-24\n---\n",
		"deliveries/2026-09-03-cancelled.md":                 "---\ntitle: Called off\nstatus: cancelled\nstart_date: 2026-10-25\n---\n",
		"deliveries/2026-09-04-later.md":                     "---\ntitle: Later\nstatus: confirmed\nstart_date: 2026-12-01\n---\n",
		"deliveries/2026-09-05-unmarked.md":                  "---\ntitle: Unmarked\nstatus: confirmed\nstart_date: 2026-10-10\norganizer: \"[[orgs/acme]]\"\nperformer: [\"[[people/sam-turner]]\"]\n---\n",
		"deliveries/2026-10-15-fresh.md":                     "---\ntitle: Fresh\nstatus: enquiry\norganizer: \"[[orgs/acme]]\"\n---\n",
		"deliveries/2026-05-01-revived.md":                   "---\ntitle: Revived\nstatus: enquiry\n---\n",
		"deliveries/2026-03-01-stale.md":                     "---\ntitle: Stale\nstatus: enquiry\nstart_date: 2026-04-01\n---\n",
		"deliveries/2026-02-01-next-year.md":                 "---\ntitle: Next year\nstatus: enquiry\nstart_date: 2027-02-01\n---\n",
		"deliveries/2026-10-01-tour.md":                      "---\ntitle: Tour\nstatus: confirmed\nstart_date: 2026-11-17\nend_date: 2026-11-20\n---\n",
		"notes/2026-10-20-booking.md":                        "---\ntitle: Booking\nsource: [\"<ask@x>\"]\nabout: [\"[[deliveries/2026-05-01-revived]]\"]\n---\n",
		"notes/2026-10-19-circle.md":                         "---\ntitle: Circle\nabout: [\"[[events/team/2026/2026-11-19-circle-workshop-aa0001]]\"]\n---\n",
		"events/team/2026/2026-10-21-past-meeting-aa0002.md": event("Past meeting", "2026-10-21T10:00:00+11:00", "2026-10-21T11:00:00+11:00", "all_day: false\n"),
		"events/team/2026/2026-10-22-conference-aa0003.md":   event("Conference", "2026-10-22", "2026-10-23", "all_day: true\nlocation: Sydney\nbusy: out of office\n"),
		"events/team/2026/2026-10-26-standup-aa0004.md":      event("Standup", "2026-10-26T09:00:00+11:00", "2026-10-26T09:30:00+11:00", "all_day: false\nbusy: tentative\n"),
		"events/team/2026/2026-11-18-unplugged-aa0005.md":    event("LLMs unplugged in Melbourne", "2026-11-18", "2026-11-18", "all_day: true\n"),
		"events/team/2026/2026-11-19-circle-workshop-aa0001.md": event("Advisory Circle - Workshop 2", "2026-11-19T09:30:00+11:00",
			"2026-11-19T15:30:00+11:00", "all_day: false\nlocation: Melbourne\n"),
		"events/team/2026/2026-11-20-too-far-aa0006.md":      event("Too far", "2026-11-20T09:00:00+11:00", "2026-11-20T09:30:00+11:00", "all_day: false\n"),
		"events/team/2026/2026-12-03-cer-delivery-aa0007.md": event("CER DELIVERY", "2026-12-03T09:00:00+11:00", "2026-12-03T17:00:00+11:00", "all_day: false\n"),
		"events/team/2026/2026-12-04-panic-aa0008.md":        event("PANIC! at the museum (free)", "2026-12-04", "2026-12-05", "all_day: true\n"),
		"events/team/2026/2026-12-06-workshopping-aa0009.md": event("Workshopping the plan", "2026-12-06T09:00:00+11:00", "2026-12-06T10:00:00+11:00", "all_day: false\n"),
		"_mail/2026/10/2026-10-10-old-1.md":                  "---\ntitle: Old\ndate_sent: '2026-10-10T09:00:00+11:00'\nsender: A <a@x.org>\nmessage_id: <old@x>\nsummary: Old news\n---\nOld news\n",
		"_mail/2026/10/2026-10-20-ask-1.md": "---\ntitle: Workshop booking\ndate_sent: '2026-10-20T09:00:00+11:00'\nsender: Ann Lee <ann@acme.org>\nmessage_id: <ask@x>\nsummary: Can we book a workshop?\n---\n" +
			"You don't often get email from ann@acme.org. Learn why this is important<https://aka.ms/x>\nCan we book a workshop?\n",
		"_mail/2026/10/2026-10-22-ask-2.md": "---\ntitle: 'RE: Workshop booking'\ndate_sent: '2026-10-22T09:00:00+11:00'\nsender: Ben Swift <ben@x.org>\nmessage_id: <reply@x>\nin_reply_to: <ask@x>\nsummary: Yes, the 28th.\n---\n" +
			"Yes, the 28th.\n\n**From:** Ann Lee\nCan we book a workshop?\n",
		"_mail/2026/10/2026-10-21-other-1.md": "---\ntitle: Newsletter\ndate_sent: '2026-10-21T09:00:00+11:00'\nsender: news@x.org\nmessage_id: <news@x>\nsummary: News\n---\nNews\n",
	})
	gitIn(t, root, "config", "user.name", "samuel turner")
	if got, err := wiz(t, "", "validate"); err != nil {
		t.Fatalf("the fixture should validate: %v\n%s", err, got)
	}
	return root
}

func TestGoldenDancecard(t *testing.T) {
	dancecardVault(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"dancecard.txt", []string{"ahead=14"}},
		{"dancecard-wide.txt", []string{"ahead=42", "back=14"}},
		{"dancecard-no-mail.txt", []string{"ahead=14", "mail=false"}},
	} {
		got := mustWiz(t, "", append([]string{"run", "dancecard"}, c.args...)...)
		golden(t, c.name, got)
	}
	golden(t, "unrecorded-deliveries.txt", mustWiz(t, "", "run", "unrecorded-deliveries"))
	golden(t, "types.txt", mustWiz(t, "", "types"))
}

func TestStarlarkWorkflowsWriteThroughTheVault(t *testing.T) {
	_, root := workflowVaults(t, map[string]string{
		"workflows/tidy.md": "---\ntitle: Tidy\ntrigger: {manual: true}\nrun: tidy.star\n---\n",
		"workflows/tidy.star": `
def main(ctx):
    print("blocked before:", [r["title"] for r in ctx.query('type == "task" && status == "blocked"')])
    p = ctx.add("task", {"title": "Chase " + ctx.args["who"], "status": "open", "about": ["[[notes:people/ann-lee]]"]}, body = "From the tidy workflow.")
    ctx.update(p, {"status": "blocked"})
    ctx.append(p, "Waiting on Ann.")
    ann = ctx.get("notes:people/ann-lee")
    linked = [r["title"] for r in ctx.backlinks(ann)]
    print("backlinks:", linked)
    print("blocked:", [r["title"] for r in ctx.query('type == "task" && status == "blocked"')])
    return "wrote %s\n" % p
`,
		"workflows/greedy.md":   "---\ntitle: Greedy\ntrigger: {manual: true}\nrun: greedy.star\n---\n",
		"workflows/greedy.star": "load(\"other.star\", \"x\")\ndef main(ctx):\n    return None\n",
		"workflows/loop.md":     "---\ntitle: Loop\ntrigger: {manual: true}\ntimeout: 1s\nrun: loop.star\n---\n",
		"workflows/loop.star":   "def main(ctx):\n    while True:\n        pass\n",
		"workflows/bad.md":      "---\ntitle: Bad\ntrigger: {manual: true}\nrun: bad.star\n---\n",
		"workflows/bad.star":    "def main(ctx):\n    ctx.add(\"task\", {\"title\": \"Bad\", \"status\": \"maybe\"})\n",
		"people/ann-lee.md":     "---\ntitle: Ann Lee\n---\n",
	})
	got := mustWiz(t, "", "run", "notes", "tidy", "who=Ann")
	task := "tasks/2026-10-29-chase-ann.md"
	if !strings.Contains(got, "backlinks: [\"Chase Ann\"]") || !strings.Contains(got, "blocked before: []\n") || !strings.Contains(got, "\nblocked: [\"Chase Ann\"]") || !strings.Contains(got, "wrote "+task) {
		t.Errorf("tidy: %q", got)
	}
	if s := read(t, filepath.Join(root, task)); s != "---\ntitle: Chase Ann\nabout: [\"[[notes:people/ann-lee]]\"]\nstatus: blocked\n---\n\nFrom the tidy workflow.\n\nWaiting on Ann.\n" {
		t.Errorf("the task:\n%s", s)
	}
	// All of a run's writes land in one commit named after it.
	if log := gitIn(t, root, "log", "-1", "--name-only", "--format=%s"); log != "tidy: run\n\n"+task+"\n" {
		t.Errorf("the run's commit: %q", log)
	}
	for name, want := range map[string]string{
		"greedy": "a workflow is one file, with nothing to load",
		"loop":   "timed out after 1s",
		"bad":    "`status` should be one of open, blocked, done",
	} {
		got, err := wiz(t, "", "run", "notes", name)
		if !errors.Is(err, errProblems) || !strings.Contains(got, want) {
			t.Errorf("%s: want a failure mentioning %q, got %v %q", name, want, err, got)
		}
	}
}

func TestGoldenCLIContract(t *testing.T) {
	t.Setenv(workflow.StateEnv, t.TempDir())
	_, root := twoVaults(t, nil, map[string]string{
		"people/sam.md":            "---\ntitle: Sam\n---\n",
		"tasks/2026-10-01-call.md": "---\ntitle: Call\nagent: '[[people/sam]]'\nstatus: open\n---\n",
	})
	addRemote(t, root)
	for _, args := range [][]string{
		{"query", "notes", "-json", "-label", `todo=status == "open"`, `type == "task"`},
		{"show", "-json", "-links", "notes:people/sam"},
		{"sync", "notes", "-json"},
		{"due", "notes", "-json"},
	} {
		golden(t, "contract-"+args[0]+".json", mustWiz(t, "", args...))
	}
}
