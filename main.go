// Command wiz manages vaults: Git repos of typed Markdown records. It
// validates them against their own types, reads and writes records, answers
// queries and shares changes. It runs on macOS, Windows and Linux. Run it
// alone for its commands.
package main

import (
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/benswift/wiz-engine/internal/registry"
	"github.com/benswift/wiz-engine/internal/vault"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

//go:embed PRINCIPLES.md
var principles string

//go:embed VAULT.md
var vaultHelp string

// errProblems signals that the command ran and found problems.
var errProblems = errors.New("problems found")

// now is the clock, which tests may stop.
var now = time.Now

// A command is one wiz subcommand. The table below is the single source for
// dispatch, wiz help and the startup brief.
type command struct {
	name, args, summary string
	run                 func(args []string, stdin io.Reader, stdout io.Writer) error
}

var commands []command

func init() {
	commands = []command{
		{"brief", "[vault]", "what you need at the start of a session: these commands, the clone's state and the record types of every vault this machine knows; outside any vault, every vault's state and types", briefCmd},
		{"query", "[vault...|-all] [-label name=expr]... [-json [-body]] [expr]", "list the records matching a CEL expression over their fields, such as 'type == \"task\" && status == \"open\"'; a field a record lacks is null; each -label names the records its expression matches, and a record takes the first label it matches, as a first column or, with -json, its label", queryCmd},
		{"search", "[vault...|-all] [-like [vault:]path] [-where expr] [-n count] [-json] [words...]", "rank records, best first, by how well they match the words (BM25 over the whole file, and over the title too when it holds every word; plurals match their singulars), or with -like by how alike they are to a record (with -json, as a share of the record's own score, near 1 for a copy); -where keeps those a query's CEL expression matches; given several vaults, it ranks each on its own and gives up to -n from each, so a large vault doesn't crowd out a small one, and ends by naming those where nothing matched. Use it to find records on a topic, what relates to a record, or whether one exists before adding it; grep instead for an exact name, code or phrase, or to find every occurrence", searchCmd},
		{"show", "[vault:]path [-links] [-json]", "print a record, then the records linking to it, in its own vault and the others this machine knows (up to five of each type in each, by path, title and status; -links lists all), or with -json its fields, title, type and body (and with -links, linked_from: every record linking to it)", showCmd},
		{"path", "vault | [vault:]path", "the full path of a vault, or of a file in one", pathCmd},
		{"add", "vault type [-title t] [-set name=value]... [-name words] [-input json] [-once expr] [-m message] [-json]", "write a new record, with its body from standard input (or, with -input json, its fields and a \"body\"); refused if it wouldn't validate, and committed where the vault commits on write; with -once, a record of the type that the CEL expression matches gets the body appended instead, so a job that files the same thing again adds to the open record rather than a copy", addCmd},
		{"update", "[vault:]path... [-set name=value]... [-unset name]... [-m message] [-json]", "change records' fields, keeping the rest as they are; given several, all in one vault, it writes them all or, if any would gain a problem, none, and commits them together where the vault commits on write", updateCmd},
		{"append", "[vault:]path [-m message] [-json]", "add standard input to the end of a record", appendCmd},
		{"rename", "[vault:]path [vault:]newpath [-m message] [-json] | - [-m message] [-json]", "move a file, within its vault or into another, and repair every link to it; - reads tab-separated pairs from standard input and moves them together; refused if a link would break its vault's links_out; lists any text still naming an old location, which it leaves for you to change", renameCmd},
		{"remove", "[vault:]path... [-m message] [-json]", "delete files, committing each vault's in one commit where it commits on write; refused, deleting nothing, while any file in a vault this machine knows links to one, and those links are listed", removeCmd},
		{"types", "[vault...|-all] [-json]", "the record types: where each lives, how its files are named, what it's for and its fields", typesCmd},
		{"validate", "[vault...|-all] [-write] [-commits range] [-json]", "check every record against its type, its links and any paths it gives into vaults this machine knows; run after editing records and fix what it reports about your edits", validateCmd},
		{"lsp", "", "serve the Language Server Protocol to an editor over standard input and output: each record's problems as it is typed, completion of its fields, their values and links, and for a link its record in brief, a way to open it and the records linking to it", lspCmd},
		{"sync", "[vault] [-m message] [-local] [-resolve] [-json] [[vault:]path...] | [vault] -get [-json] | vault vault... [-json] | -all [-get] [-json]", "commit the named files, their vault named by a vault:path when none is given, refusing any a change gives a problem (or, where the vault defers commits, every changed file that validates), get others' changes and share; its last line is the status to end with, it exits non-zero unless it shared all it was asked (or, with -local, committed it), and on a clash it says what to do next; -get only gets others' changes, for reading the latest; given several vaults or -all, it syncs each as a bare sync would and carries on past one that fails; with -json, a \"vaults\" list giving each vault's state (shared, local, up_to_date, latest, stale, blocked, or failed when it couldn't run), status line and the lines before it", syncCmd},
		{"check", "[vault] [-fix]", "check the clone's setup, one tab-separated status, check and detail per line; -fix first turns on the commit and push guards, has main track origin/main and, on Windows, lets Git write long file names", checkCmd},
		{"guard", "commit [[vault:]path...] | push [-hook]", "the checks the Git hooks and wiz sync run before committing and pushing", guardCmd},
		{"workflows", "[vault...|-all]", "list the workflows: what each runs, when, where, and when it last ran here", workflowsCmd},
		{"run", "[vault] workflow [name=value...]", "run a workflow now, here, giving it any name=value arguments", runCmd},
		{"due", "[vault...|-all] [-json]", "run every workflow due on this machine, and those other machines have asked of it; a scheduled workflow that failed stays a failure until a run of it succeeds; the scheduler runs this", dueCmd},
		{"job", "[vault] workflow", "ask the machine a workflow runs on to run it, by sharing a request it picks up on its next wiz due", jobCmd},
		{"vaults", "[-add path]", "list the vaults this machine knows, or register the one at path", vaultsCmd},
		{"version", "", "the installed version",
			func(args []string, _ io.Reader, stdout io.Writer) error {
				if _, err := parse(flag.NewFlagSet("version", flag.ContinueOnError), args); err != nil {
					return err
				}
				_, err := fmt.Fprintln(stdout, version)
				return err
			}},
		{"help", "[principles|vault]", "this list; the principles every vault and change must fit; or how a vault is configured", helpCmd},
	}
}

func main() {
	// wiz runs briefly and makes a lot of garbage parsing every record's
	// frontmatter; collecting half as often makes a query or validation of a
	// large vault about a third quicker, for some more memory at its peak.
	debug.SetGCPercent(200)
	var stdin io.Reader = os.Stdin
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		stdin = strings.NewReader("") // a terminal: nothing was piped in
	}
	err := run(os.Args[1:], stdin, os.Stdout)
	switch {
	case errors.Is(err, errProblems):
		os.Exit(1)
	case err != nil:
		fmt.Fprintln(os.Stderr, "wiz:", err)
		os.Exit(2)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		args = []string{"help"}
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	// The spellings people try first.
	switch args[0] {
	case "-h", "-help", "--help":
		args[0] = "help"
	case "-v", "-version", "--version":
		args[0] = "version"
	}
	for _, c := range commands {
		if c.name != args[0] {
			continue
		}
		if asksHelp(args[1:]) {
			_, err := io.WriteString(stdout, usage(c)+flagHelp(c))
			return err
		}
		return c.run(args[1:], stdin, stdout)
	}
	return fmt.Errorf("unknown command %q; run %s for the list", args[0], exe())
}

// exe is how to run wiz on this computer: the collaborators' install path,
// or plain wiz where it is on the PATH.
func exe() string {
	self, err := os.Executable()
	home, _ := os.UserHomeDir()
	if err == nil && home != "" && strings.HasPrefix(self, filepath.Join(home, ".wiz")) {
		if runtime.GOOS == "windows" {
			return "~/.wiz/bin/wiz.exe"
		}
		return "~/.wiz/bin/wiz"
	}
	return "wiz"
}

// help lists the commands.
func help() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run wiz as %s; add -h after a command for its options. A vault is named as the registry names it (wiz vaults), or is the one holding the working folder.\n", exe())
	for _, c := range commands {
		b.WriteString("- " + usage(c))
	}
	return b.String()
}

// asksHelp reports whether -h appears among a command's arguments, before any
// --. No argument is ever legitimately -h, so wherever it falls it asks for
// the command's line, whose arguments are its options, and runs nothing.
func asksHelp(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "-help", "--help":
			return true
		}
	}
	return false
}

// errHelp is how parse hands back a command's flags when asked for its help.
type errHelp struct{ flags *flag.FlagSet }

func (errHelp) Error() string { return "help was asked for" }

// flagsOf returns the flags c defines, found by asking it for help: every
// command parses its arguments before it does anything, and parse stops there.
func flagsOf(c command) *flag.FlagSet {
	err := c.run([]string{"-h"}, strings.NewReader(""), io.Discard)
	if h, ok := errors.AsType[errHelp](err); ok {
		return h.flags
	}
	return nil
}

// flagHelp says what each of c's options does, one to a line.
func flagHelp(c command) string {
	fs := flagsOf(c)
	if fs == nil {
		return ""
	}
	var b strings.Builder
	fs.VisitAll(func(f *flag.Flag) { fmt.Fprintf(&b, "  -%s: %s\n", f.Name, f.Usage) })
	return b.String()
}

// usage is one command's line: how to run it, and what it does.
func usage(c command) string {
	line := exe() + " " + c.name
	if c.args != "" {
		line += " " + c.args
	}
	return line + ": " + c.summary + "\n"
}

func helpCmd(args []string, _ io.Reader, stdout io.Writer) error {
	args, err := parse(flag.NewFlagSet("help", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	text := help()
	if len(args) > 0 {
		switch args[0] {
		case "principles":
			text = principles
		case "vault":
			text = vaultHelp
		default:
			return fmt.Errorf("no help on %q; try principles or vault", args[0])
		}
	}
	_, err = io.WriteString(stdout, text)
	return err
}

// parse parses flags wherever they appear among the arguments, returning the
// rest in order. Asked for help, it returns the flags as an errHelp instead,
// so a command must call it before doing anything.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	if asksHelp(args) {
		return nil, errHelp{fs}
	}
	fs.SetOutput(io.Discard)
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, fmt.Errorf("%s: %w", fs.Name(), err)
		}
		args = fs.Args()
		if len(args) == 0 {
			return rest, nil
		}
		rest = append(rest, args[0])
		args = args[1:]
	}
}

// openVault opens the vault named name: one in the registry, or the one
// holding the working folder.
func openVault(name string) (*vault.Vault, error) {
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	if dir, ok := reg[name]; ok {
		v, err := open(dir)
		if err != nil {
			return nil, fmt.Errorf("the %s vault: %w", name, err)
		}
		if v.Name() != name {
			return nil, fmt.Errorf("the registry calls %s %q, but its %s names it %q; fix the registry", dir, name, vault.ConfigFile, v.Name())
		}
		return v, nil
	}
	if v, err := here(); err == nil && v.Name() == name {
		return v, nil
	}
	known := reg.Names()
	if len(known) == 0 {
		return nil, fmt.Errorf("no vault called %q: this machine has no registry, and the working folder isn't in that vault", name)
	}
	return nil, fmt.Errorf("no vault called %q; this machine knows %s", name, strings.Join(known, ", "))
}

// here opens the vault holding the working folder.
func here() (*vault.Vault, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root, err := vault.Find(cwd)
	if err != nil {
		return nil, err
	}
	return open(root)
}

// open opens the vault at root. A command workflow's own wiz commands, which
// the runner marks with WIZ_WORKFLOW, leave their writes for it to commit.
func open(root string) (*vault.Vault, error) {
	v, err := vault.Open(root)
	if err == nil && os.Getenv("WIZ_WORKFLOW") != "" {
		v.Batch = true
	}
	return v, err
}

// isVaultName reports whether s names a vault, so it isn't taken as a path.
func isVaultName(s string) bool {
	if !vault.ValidName(s) {
		return false
	}
	reg, err := registry.Load()
	if err != nil {
		return false
	}
	if _, ok := reg[s]; ok {
		return true
	}
	v, err := here()
	return err == nil && v.Name() == s
}

// A shut vault is a registered one that couldn't be opened.
type shut struct {
	name string
	err  error
}

// allVaults opens every registered vault, giving apart those that won't
// open: the scheduler's commands carry on with the rest and report them.
func allVaults() ([]*vault.Vault, []shut, error) {
	reg, err := registry.Load()
	if err != nil {
		return nil, nil, err
	}
	if len(reg) == 0 {
		return nil, nil, errors.New("-all needs a registry of vaults (wiz vaults -add path)")
	}
	var vs []*vault.Vault
	var bad []shut
	for _, n := range reg.Names() {
		v, err := openVault(n)
		if err != nil {
			bad = append(bad, shut{n, err})
			continue
		}
		vs = append(vs, v)
	}
	return vs, bad, nil
}

// selectVaults opens the vaults that leading args name, or every registered
// vault with all, or else the one holding the working folder, and returns the
// remaining args.
func selectVaults(args []string, all bool) ([]*vault.Vault, []string, error) {
	if all {
		vs, shut, err := allVaults()
		if err != nil {
			return nil, nil, err
		}
		if len(shut) > 0 {
			return nil, nil, shut[0].err
		}
		return vs, args, nil
	}
	var vs []*vault.Vault
	for len(args) > 0 && isVaultName(args[0]) {
		v, err := openVault(args[0])
		if err != nil {
			return nil, nil, err
		}
		vs = append(vs, v)
		args = args[1:]
	}
	if len(vs) > 0 {
		return vs, args, nil
	}
	v, err := here()
	if err != nil {
		if len(args) > 0 && looksLikeVault(args[0]) {
			return nil, nil, fmt.Errorf("%q isn't a vault %s; name one of those, or run this inside a vault", args[0], knownVaults())
		}
		return nil, nil, fmt.Errorf("name a vault (%s), or run this inside one: %w", knownVaults(), err)
	}
	return []*vault.Vault{v}, args, nil
}

// looksLikeVault reports whether s could be a vault's name, as a mistyped
// one is.
func looksLikeVault(s string) bool { return vault.ValidName(s) }

// knownVaults says, for a message, which vaults could be named here: those in
// the registry and the one holding the working folder.
func knownVaults() string {
	var names []string
	if reg, err := registry.Load(); err == nil {
		names = reg.Names()
	}
	if v, err := here(); err == nil && !slices.Contains(names, v.Name()) {
		names = append(names, v.Name())
		slices.Sort(names)
	}
	if len(names) == 0 {
		return "this machine knows of none"
	}
	return "this machine knows " + strings.Join(names, ", ")
}

// unexpected is the error for an argument cmd has no use for, saying so when
// it may be a mistyped vault name.
func unexpected(cmd, arg string) error {
	if looksLikeVault(arg) {
		return fmt.Errorf("%s: %q isn't a vault (%s)", cmd, arg, knownVaults())
	}
	return fmt.Errorf("%s: unexpected %q", cmd, arg)
}

// oneVault is selectVaults for commands that act on a single vault.
func oneVault(args []string) (*vault.Vault, []string, error) {
	vs, rest, err := selectVaults(args, false)
	if err != nil {
		return nil, nil, err
	}
	if len(vs) > 1 {
		return nil, nil, errors.New("name one vault")
	}
	return vs[0], rest, nil
}

// fileRef resolves "vault:path", or a path from the working folder, to a
// vault and a slash-separated path within it, which need not exist.
func fileRef(ref string) (*vault.Vault, string, error) {
	if name, p, ok := vault.ParseRef(ref); ok {
		v, err := openVault(name)
		if err != nil {
			return nil, "", err
		}
		p, err = v.Inside(p)
		return v, p, err
	}
	v, err := here()
	if err != nil {
		return nil, "", fmt.Errorf("write %s as vault:path, or run this inside its vault: %w", ref, err)
	}
	p, err := v.Rel(ref)
	return v, p, err
}

// existingRef is fileRef for a file that must exist, found with or without .md.
func existingRef(ref string) (*vault.Vault, string, error) {
	v, p, err := fileRef(ref)
	if err != nil {
		return nil, "", err
	}
	p, err = v.Resolve(p)
	return v, p, err
}

func writeJSON(stdout io.Writer, v any) error {
	return json.MarshalEncode(jsontext.NewEncoder(stdout, jsontext.WithIndent("  ")), v, json.Deterministic(true))
}
