package main

import (
	"encoding/json/v2"
	"strings"
	"testing"
)

func TestSearch(t *testing.T) {
	twoVaults(t, map[string]string{
		"notes/2026-10-05-grant-panel.md": "---\ntitle: Grant panel\n---\nThe panel read our grant budget and the grant milestones.\n",
		"notes/2026-10-06-kitchen.md":     "---\ntitle: Kitchen roster\n---\nWho cleans the kitchen.\n",
	}, map[string]string{
		"notes/2026-10-01-arc-grant.md":   "---\ntitle: ARC Discovery grant\n---\nDrafting the grant budget: salaries, travel, equipment and the milestones.\n",
		"notes/2026-10-02-grant-chat.md":  "---\ntitle: Chat with Ann\n---\nAnn mentioned a grant in passing, then we talked about her garden and the weather.\n",
		"notes/2026-10-03-cafe.md":        "---\ntitle: Café lunch\n---\nLunch with the team.\n",
		"tasks/2026-10-04-ring-ann.md":    "---\ntitle: Ring Ann about the grant budget\nstatus: open\n---\n",
		"tasks/2026-10-05-file-grant.md":  "---\ntitle: File the grant report\nstatus: done\n---\n",
		"notes/2026-10-07-unrelated.md":   "---\ntitle: Bike repair\n---\nNew chain and brake pads.\n",
		"notes/2026-10-08-unreadable.md":  "---\ntitle: [unclosed\n---\ngrant\n",
		"notes/2026-10-09-grant-again.md": "---\ntitle: Grant milestones\nabout: [\"[[notes/2026-10-01-arc-grant]]\"]\n---\nMilestones for the grant budget, with salaries and travel.\n",
	})

	// Plurals match their singulars; a record without the word, or whose
	// frontmatter can't be read, isn't listed; the densest match comes
	// first.
	got := mustWiz(t, "", "search", "notes", "grants")
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 5 || strings.Contains(got, "unreadable") || strings.Contains(got, "cafe") {
		t.Errorf("search grants:\n%s", got)
	}
	if !strings.HasPrefix(lines[len(lines)-1], "notes/2026-10-02-grant-chat.md\t") {
		t.Errorf("the record mentioning grants in passing should come last:\n%s", got)
	}
	if got := mustWiz(t, "", "search", "notes", "-n", "1", "garden", "weather"); got != "notes/2026-10-02-grant-chat.md\tChat with Ann\n" {
		t.Errorf("search -n 1: %q", got)
	}
	if got := mustWiz(t, "", "search", "notes", "CAFE"); got != "notes/2026-10-03-cafe.md\tCafé lunch\n" {
		t.Errorf("case and accents should fold: %q", got)
	}
	if got := mustWiz(t, "", "search", "notes", "-where", `type == "task" && status == "open"`, "grant"); got != "tasks/2026-10-04-ring-ann.md\tRing Ann about the grant budget\n" {
		t.Errorf("search -where: %q", got)
	}

	// -like ranks records by the record's own distinctive terms, without
	// listing the record, and searches its vault unless told otherwise.
	got = mustWiz(t, "", "search", "-like", "notes:notes/2026-10-01-arc-grant")
	if !strings.HasPrefix(got, "notes/2026-10-09-grant-again.md\t") || strings.Contains(got, "arc-grant") {
		t.Errorf("search -like:\n%s", got)
	}
	if got := mustWiz(t, "", "search", "lx", "-like", "notes:notes/2026-10-01-arc-grant"); !strings.HasPrefix(got, "notes/2026-10-05-grant-panel.md\t") {
		t.Errorf("search lx -like a notes record:\n%s", got)
	}

	got = mustWiz(t, "", "search", "-all", "milestones")
	if !strings.Contains(got, "lx:notes/2026-10-05-grant-panel.md\t") || !strings.Contains(got, "notes:notes/2026-10-09-grant-again.md\t") {
		t.Errorf("search -all names each record's vault:\n%s", got)
	}
	var found []map[string]any
	if err := json.Unmarshal([]byte(mustWiz(t, "", "search", "notes", "-json", "-n", "1", "bike")), &found); err != nil || len(found) != 1 {
		t.Fatalf("search -json: %v %v", found, err)
	}
	if f := found[0]; f["vault"] != "notes" || f["type"] != "note" || f["title"] != "Bike repair" || f["score"].(float64) <= 0 {
		t.Errorf("search -json: %v", f)
	}

	for _, args := range [][]string{{"search", "notes"}, {"search", "notes", "-", "!"}, {"search", "-like", "notes:notes/2026-10-01-arc-grant", "grant"}} {
		if _, err := wiz(t, "", args...); err == nil {
			t.Errorf("wiz %q should fail", args)
		}
	}
}

// Given several vaults, search ranks each on its own and gives each its own
// places, so a vault full of dense matches can't crowd out a small one.
func TestSearchGivesEachVaultItsOwnPlaces(t *testing.T) {
	lx := map[string]string{"notes/2026-10-06-kitchen.md": "---\ntitle: Kitchen roster\n---\nWho cleans the kitchen.\n"}
	for _, day := range []string{"01", "02", "03", "04", "05"} {
		lx["notes/2026-10-"+day+"-grant.md"] = "---\ntitle: Grant " + day + "\n---\nGrant, grant, grant: the grant.\n"
	}
	twoVaults(t, lx, map[string]string{
		"notes/2026-10-01-garden.md": "---\ntitle: Garden\n---\nAnn talked about her garden, the weather, the tomatoes, the roses, the compost and, once, a grant.\n",
	})

	got := mustWiz(t, "", "search", "-all", "-n", "2", "grant")
	if want := "lx:notes/2026-10-01-grant.md\tGrant 01\nlx:notes/2026-10-02-grant.md\tGrant 02\nnotes:notes/2026-10-01-garden.md\tGarden\n"; got != want {
		t.Errorf("search -all -n 2 grant:\n%s\nwant:\n%s", got, want)
	}
	// With fewer places than vaults, the later vault still gives its best.
	if got := mustWiz(t, "", "search", "-all", "-n", "1", "grant"); got != "lx:notes/2026-10-01-grant.md\tGrant 01\nnotes:notes/2026-10-01-garden.md\tGarden\n" {
		t.Errorf("search -all -n 1 grant:\n%s", got)
	}
	if got := mustWiz(t, "", "search", "-all", "kitchen"); got != "lx:notes/2026-10-06-kitchen.md\tKitchen roster\nnothing matched in notes\n" {
		t.Errorf("search -all kitchen: %q", got)
	}
	var found []map[string]any
	if err := json.Unmarshal([]byte(mustWiz(t, "", "search", "-all", "-json", "-n", "2", "grant")), &found); err != nil || len(found) != 3 || found[2]["vault"] != "notes" {
		t.Errorf("search -all -json: %v %v", found, err)
	}
}

// A record whose title holds every word comes before records that only
// repeat them, however short; a title holding some of the words gains
// nothing over the body's own score.
func TestSearchPutsARecordNamedByTheWordsFirst(t *testing.T) {
	notes := map[string]string{
		"notes/2026-10-01-ann-lee.md": "---\ntitle: Ann Lee\n---\nColleague in the studio. Runs the workshops, and edits the newsletter with the team each month.\n",
		"notes/2026-10-02-lee-st.md":  "---\ntitle: Lee Street\n---\nThe office on Lee Street.\n",
	}
	for _, day := range []string{"03", "04", "05"} {
		notes["notes/2026-10-"+day+"-meeting.md"] = "---\ntitle: Meeting " + day + "\n---\nAnn Lee, Ann Lee and Ann Lee: ann.lee@example.org.\n"
	}
	twoVaults(t, nil, notes)
	lines := strings.Split(mustWiz(t, "", "search", "notes", "ann", "lee"), "\n")
	if !strings.HasPrefix(lines[0], "notes/2026-10-01-ann-lee.md\t") {
		t.Errorf("search ann lee should list Ann Lee first:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.HasPrefix(lines[len(lines)-2], "notes/2026-10-02-lee-st.md\t") {
		t.Errorf("a title holding one of the words gains nothing:\n%s", strings.Join(lines, "\n"))
	}
}

// -like scores a record as a share of the record's own score, so a copy is
// near 1 and a weaker match well below it, whichever record is asked about.
func TestSearchLikeScoresAShareOfTheRecordsOwn(t *testing.T) {
	text := "Drafting the grant budget: salaries, travel, equipment and the milestones.\n"
	twoVaults(t, nil, map[string]string{
		"notes/2026-10-01-arc-grant.md":  "---\ntitle: ARC Discovery grant\n---\n" + text,
		"notes/2026-10-02-arc-copy.md":   "---\ntitle: ARC Discovery grant\n---\n" + text,
		"notes/2026-10-03-grant-chat.md": "---\ntitle: Chat with Ann\n---\nAnn mentioned the grant budget, then her garden.\n",
		"notes/2026-10-04-bike.md":       "---\ntitle: Bike repair\n---\nNew chain and brake pads.\n",
		"notes/2026-10-05-weather.md":    "---\ntitle: Weather\n---\nRain all week.\n",
		"notes/2026-10-06-kitchen.md":    "---\ntitle: Kitchen roster\n---\nWho cleans the kitchen.\n",
	})
	var found []struct {
		Path  string  `json:"path"`
		Score float64 `json:"score"`
	}
	if err := json.Unmarshal([]byte(mustWiz(t, "", "search", "-like", "notes:notes/2026-10-01-arc-grant", "-json")), &found); err != nil || len(found) < 2 {
		t.Fatalf("search -like -json: %v %v", found, err)
	}
	if found[0].Path != "notes/2026-10-02-arc-copy.md" || found[0].Score < 0.95 || found[0].Score > 1.05 {
		t.Errorf("a copy should score near 1: %v", found)
	}
	if found[1].Score > 0.5 {
		t.Errorf("a weaker match should score well below a copy: %v", found)
	}
}
