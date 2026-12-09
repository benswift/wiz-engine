package main

import (
	"bytes"
	"errors"
	"flag"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/benswift/wiz-engine/internal/registry"
)

// testdata is the absolute path of the fixtures.
var testdata string

// TestMain keeps the tests' Git away from the developer's own config.
func TestMain(m *testing.M) {
	config, err := filepath.Abs("testdata/gitconfig")
	if err == nil {
		testdata = filepath.Dir(config)
		// No test reads the developer's own registry of vaults.
		err = errors.Join(os.Setenv("GIT_CONFIG_GLOBAL", config), os.Setenv("GIT_CONFIG_NOSYSTEM", "1"),
			os.Setenv(registry.Env, filepath.Join(os.TempDir(), "wiz-test-no-registry.toml")))
	}
	if err != nil {
		panic(err)
	}
	m.Run()
}

// newVault makes a Git repo holding the lx fixture's config and types plus
// the given files, and changes into it.
func newVault(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, filepath.Join(testdata, "lx"), files)
	if out, err := exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	t.Chdir(root)
	return root
}

// writeFixture copies a fixture vault's config and types into root, then
// writes files over them.
func writeFixture(t *testing.T, root, fixture string, files map[string]string) {
	t.Helper()
	all := map[string]string{}
	err := filepath.WalkDir(fixture, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(fixture, p)
		all[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(all, files)
	for p, content := range all {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The scheduler treats errProblems (exit 1) as a report and any other error
// (exit 2) as a failed run, so each outcome must map to the right one.
func TestValidateOutcomes(t *testing.T) {
	t.Run("clean vault", func(t *testing.T) {
		newVault(t, map[string]string{"people/kit-marlowe.md": "---\ntitle: Kit Marlowe\n---\n"})
		var out bytes.Buffer
		if err := run([]string{"validate"}, nil, &out); err != nil {
			t.Fatalf("want no error, got %v", err)
		}
		if out.String() != "No problems found.\n" {
			t.Errorf("it should say so, and nothing more:\n%s", out.String())
		}
	})
	t.Run("problems found", func(t *testing.T) {
		newVault(t, map[string]string{"people/kit-marlowe.md": "---\nworks_for: [\"[[orgs/missing]]\"]\n---\n"})
		var out bytes.Buffer
		if err := run([]string{"validate"}, nil, &out); !errors.Is(err, errProblems) {
			t.Fatalf("want errProblems, got %v", err)
		}
		if !strings.HasPrefix(out.String(), "- [[people/kit-marlowe]]: ") {
			t.Errorf("it should list the problems, starting with the file's:\n%s", out.String())
		}
	})
	t.Run("write report", func(t *testing.T) {
		root := newVault(t, map[string]string{"_generated/.gitkeep": "", "people/x.md": "---\n---\n"})
		var out bytes.Buffer
		if err := run([]string{"validate", "-write"}, nil, &out); !errors.Is(err, errProblems) {
			t.Fatalf("want errProblems, got %v", err)
		}
		if out.Len() > 0 {
			t.Errorf("-write should print nothing, got %q", out.String())
		}
		report, err := os.ReadFile(filepath.Join(root, "_generated", "problems.md"))
		if err != nil || !strings.Contains(string(report), "has no title") {
			t.Errorf("problems.md should hold the report: %v\n%s", err, report)
		}
	})
	t.Run("outside a vault", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := run([]string{"validate"}, nil, &bytes.Buffer{}); err == nil || errors.Is(err, errProblems) {
			t.Fatalf("want a failed run, got %v", err)
		}
	})
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"frobnicate"}, {"validate", "-nope"}, {"brief", "-today"}, {"guard", "pull"}, {"run"}} {
		if err := run(args, nil, &bytes.Buffer{}); err == nil || errors.Is(err, errProblems) {
			t.Errorf("%q: want a usage error, got %v", args, err)
		}
	}
	var out bytes.Buffer
	// Each, flag-parsing or not, answers -h with its line, running nothing.
	for _, args := range [][]string{{"add", "-h"}, {"add", "lx", "note", "-h"}, {"run", "lx", "-h"}, {"job", "--help"}} {
		out.Reset()
		want := "wiz " + args[0] + " "
		if err := run(args, nil, &out); err != nil || !strings.HasPrefix(out.String(), want) {
			t.Errorf("%q: want its usage line, got %q, %v", args, out.String(), err)
		}
	}
	out.Reset()
	if err := run([]string{"version"}, nil, &out); err != nil || out.String() != "dev\n" {
		t.Errorf("version: got %q, %v", out.String(), err)
	}
	out.Reset()
	if err := run(nil, nil, &out); err != nil || !strings.Contains(out.String(), "wiz sync [vault] [-m message]") {
		t.Errorf("alone, wiz should list its commands; got %q, %v", out.String(), err)
	}
}

func TestCommands(t *testing.T) {
	root := newVault(t, map[string]string{
		"notes/2026-10-16-a.md":   "# A\n",
		"tasks/.gitkeep":          "",
		"admin/tools/identities":  "admin ben@example.com\n",
		"people/kit-marlowe.md":   "---\ntitle: Kit Marlowe\n---\n",
		"admin/tools/hooks/x.txt": "x\n",
	})
	for _, c := range []struct {
		args    []string
		problem bool // whether it ends with errProblems
		want    []string
	}{
		{[]string{"brief"}, false, []string{"# wiz dev, in the lx vault", "wiz validate", "help principles", "# This clone", "# Record types\n## lx (this vault)\n"}},
		{[]string{"check"}, false, []string{"ready\tidentity\tcommits are signed test <test@example.com>", "attention\tremote\tno origin"}},
		{[]string{"check", "-fix"}, false, []string{"ready\tguards\tcommit and push guards are on"}},
		// Paths are taken from the working directory, here a subfolder.
		{[]string{"sync", "-local", "-m", "add a", "2026-10-16-a.md"}, false, []string{"committed", "Saved locally; not shared"}},
		{[]string{"sync", "-get"}, true, []string{"Not updated; this is the copy from the last update"}},
		{[]string{"guard", "commit"}, true, []string{"Commit refused:\n- admin/tools/hooks/x.txt can only be changed by an admin"}},
	} {
		if c.args[0] == "sync" {
			t.Chdir(filepath.Join(root, "notes"))
		}
		if c.args[0] == "guard" {
			if out, err := exec.CommandContext(t.Context(), "git", "-C", root, "add", "admin/tools/hooks").CombinedOutput(); err != nil {
				t.Fatalf("git add: %v\n%s", err, out)
			}
		}
		var out bytes.Buffer
		err := run(c.args, nil, &out)
		if c.problem != errors.Is(err, errProblems) || (err != nil && !errors.Is(err, errProblems)) {
			t.Errorf("%q: got error %v", c.args, err)
		}
		for _, w := range c.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%q: output lacks %q:\n%s", c.args, w, out.String())
			}
		}
	}
	if out, err := exec.CommandContext(t.Context(), "git", "-C", root, "log", "--name-only", "--format=").Output(); err != nil || string(out) != "notes/2026-10-16-a.md\n" {
		t.Errorf("sync should commit only notes/2026-10-16-a.md, got %q, %v", out, err)
	}
}

// Every command parses its arguments before doing anything, so asking any of
// them for help is safe, and its usage line names every flag it takes.
func TestHelpNamesEveryFlag(t *testing.T) {
	t.Setenv(registry.Env, filepath.Join(t.TempDir(), "vaults.toml"))
	t.Chdir(t.TempDir())
	for _, c := range commands {
		fs := flagsOf(c)
		if fs == nil {
			t.Errorf("%s doesn't parse its arguments first, so -h would run it", c.name)
			continue
		}
		fs.VisitAll(func(f *flag.Flag) {
			if !regexp.MustCompile(`(^|[\[ |])-` + f.Name + `\b`).MatchString(c.args) {
				t.Errorf("%s takes -%s, which its usage %q doesn't name", c.name, f.Name, c.args)
			}
			if f.Usage == "" {
				t.Errorf("%s -%s says nothing of what it does", c.name, f.Name)
			}
		})
	}
	var out bytes.Buffer
	if err := run([]string{"query", "-h"}, nil, &out); err != nil || !strings.HasPrefix(out.String(), "wiz query [vault...|-all]") ||
		!strings.Contains(out.String(), "\n  -body: include each record's body in -json output\n") {
		t.Errorf("query -h should give its line, then its flags: %q, %v", out.String(), err)
	}
	for args, want := range map[string]string{"--version": "dev\n", "-v": "dev\n", "--help": "wiz sync [vault]", "-h": "wiz sync [vault]"} {
		out.Reset()
		if err := run([]string{args}, nil, &out); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("wiz %s: got %q, %v", args, out.String(), err)
		}
	}
}

func TestAMistypedVaultIsNamedAsOne(t *testing.T) {
	_, notesRoot := twoVaults(t, nil, nil)
	// Outside any vault, and inside one.
	for _, dir := range []string{t.TempDir(), notesRoot} {
		t.Chdir(dir)
		for _, args := range [][]string{{"query", "nots", "true"}, {"validate", "nots"}, {"types", "nots"}} {
			_, err := wiz(t, "", args...)
			if err == nil || !strings.Contains(err.Error(), `"nots" isn't a vault`) || !strings.Contains(err.Error(), "this machine knows lx, notes") {
				t.Errorf("in %s, wiz %q should say nots isn't a vault and name those known: %v", dir, args, err)
			}
		}
	}
	// An expression, or search's words, aren't taken for a vault's name.
	if _, err := wiz(t, "", "query", `type == "task"`); err != nil {
		t.Errorf("a query inside a vault: %v", err)
	}
	t.Chdir(t.TempDir())
	if _, err := wiz(t, "", "query", `type == "task"`); err == nil || !strings.Contains(err.Error(), "name a vault (this machine knows lx, notes), or run this inside one") {
		t.Errorf("a query outside any vault should ask for one: %v", err)
	}
}
