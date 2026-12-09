package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/benswift/wiz-engine/internal/registry"
	"github.com/benswift/wiz-engine/internal/vault"
)

// guardCmd checks staged changes before a commit, or outgoing commits before a
// push, for the Git hooks and for Claude to run before committing and pushing.
func guardCmd(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("guard", flag.ContinueOnError)
	hook := fs.Bool("hook", false, "with push, read the refs being pushed from standard input, as the pre-push hook gets them")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("guard: say commit or push")
	}
	rest := args[1:]
	v, err := here()
	if err != nil {
		return err
	}
	var problems []vault.Problem
	var refused string
	switch args[0] {
	case "commit":
		refused = "Commit refused"
		var paths []string
		if paths, err = relPaths(v, rest); err == nil {
			problems, err = v.CheckStaged(paths...)
		}
	case "push":
		refused = "Push refused"
		var updates []vault.RefUpdate
		if *hook {
			text, err := io.ReadAll(stdin)
			if err != nil {
				return err
			}
			updates = vault.ParseRefUpdates(string(text))
		} else {
			u, err := vault.UpstreamUpdate(v.Root)
			if err != nil {
				return err
			}
			updates = []vault.RefUpdate{u}
		}
		problems, err = v.CheckOutgoing(updates)
	default:
		return fmt.Errorf("unknown guard %q; use commit or push", args[0])
	}
	if err != nil {
		return err
	}
	if len(problems) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(refused + ":\n")
	for _, p := range problems {
		fmt.Fprintf(&b, "- %s %s\n", p.Path, p.Message)
	}
	if _, err := io.WriteString(stdout, b.String()); err != nil {
		return err
	}
	return errProblems
}

// relPaths makes paths given from the working folder relative to the vault.
func relPaths(v *vault.Vault, args []string) ([]string, error) {
	paths := make([]string, len(args))
	for i, a := range args {
		if name, p, ok := vault.ParseRef(a); ok {
			if name != v.Name() {
				return nil, fmt.Errorf("%s is in the %s vault, and these files must all be in %s; give each vault's files on their own", a, name, v.Name())
			}
			p, err := v.Inside(p)
			if err != nil {
				return nil, err
			}
			paths[i] = p
			continue
		}
		p, err := v.Rel(a)
		if err != nil {
			return nil, err
		}
		paths[i] = p
	}
	return paths, nil
}

// checkCmd prints the clone's setup checks, one tab-separated line each,
// first making the changes FixSetup makes with -fix.
func checkCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fix := fs.Bool("fix", false, "first make the setup changes that need no choosing")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	v, rest, err := oneVault(rest)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return unexpected("check", rest[0])
	}
	if *fix {
		if err := v.FixSetup(); err != nil {
			return err
		}
	}
	var b strings.Builder
	for _, c := range v.CheckSetup() {
		b.WriteString(c.String() + "\n")
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}

// briefCmd prints what Claude needs at the start of a session (the SessionStart
// hook runs it): the commands, the principles' pointer, the clone's state and
// the types of every vault this machine knows, this one first. Outside any
// vault and naming none, it briefs every vault this machine knows.
func briefCmd(args []string, _ io.Reader, stdout io.Writer) error {
	args, err := parse(flag.NewFlagSet("brief", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if _, err := here(); len(args) == 0 && err != nil {
		return briefAll(stdout)
	}
	v, rest, err := oneVault(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return unexpected("brief", rest[0])
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# wiz %s, in the %s vault\n%s\nBefore changing a type, workflow, skill or design doc, read %s help principles.\n\n# This clone\n%s",
		version, v.Name(), help(), exe(), v.CloneState())
	b.WriteString("\n# Record types\n")
	fmt.Fprintf(&b, "## %s (this vault)\n%s", v.Name(), v.Ontology())
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(reg)) {
		if name == v.Name() {
			continue
		}
		other, err := vault.Open(reg[name])
		if err != nil {
			fmt.Fprintf(&b, "## %s\ncouldn't read it: %v\n", name, err)
			continue
		}
		fmt.Fprintf(&b, "## %s\n%s", name, other.Ontology())
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}

// briefAll prints the commands, then each registered vault's clone state and
// record types.
func briefAll(stdout io.Writer) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if len(reg) == 0 {
		return errors.New("brief: this machine knows no vaults; run it inside one, or register one with wiz vaults -add path")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# wiz %s, outside any vault\n%s\nBefore changing a type, workflow, skill or design doc, read %s help principles. Read a vault's AGENTS.md before writing in it.\n",
		version, help(), exe())
	for _, name := range slices.Sorted(maps.Keys(reg)) {
		fmt.Fprintf(&b, "\n# The %s vault, at %s\n", name, reg[name])
		v, err := vault.Open(reg[name])
		if err != nil {
			fmt.Fprintf(&b, "couldn't read it: %v\n", err)
			continue
		}
		fmt.Fprintf(&b, "## Its clone\n%s\n## Record types\n%s", v.CloneState(), v.Ontology())
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}

// syncCmd commits the named files and shares them, or with -get only gets
// colleagues' changes, ending with a status line.
func syncCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	message := fs.String("m", "", "the commit message for the named files")
	local := fs.Bool("local", false, "commit without sharing")
	resolve := fs.Bool("resolve", false, "on a clash, leave the clashing files with both sides marked, to be resolved")
	get := fs.Bool("get", false, "only get colleagues' changes, committing and sharing nothing")
	all := fs.Bool("all", false, "every registered vault")
	asJSON := fs.Bool("json", false, "print what each vault's sync did as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	// Files named as vault:path name their vault, when no vault is named.
	if !*all && len(rest) > 0 && !isVaultName(rest[0]) {
		if name, _, ok := vault.ParseRef(rest[0]); ok {
			rest = append([]string{name}, rest...)
		}
	}
	// With -all, one vault that won't open doesn't stop the others' syncs.
	var vs []*vault.Vault
	var bad []shut
	if *all {
		vs, bad, err = allVaults()
	} else {
		vs, rest, err = selectVaults(rest, false)
	}
	if err != nil {
		return err
	}
	if *all || len(vs) > 1 {
		if len(rest) > 0 || *message != "" || *local || *resolve {
			return errors.New("sync: several vaults take no files, -m, -local or -resolve; sync each vault on its own for those")
		}
		return syncVaults(vs, bad, *get, *asJSON, stdout)
	}
	v := vs[0]
	paths, err := relPaths(v, rest)
	if err != nil {
		return err
	}
	var result *vault.SyncResult
	if *get {
		if len(paths) > 0 || *message != "" || *local || *resolve {
			return errors.New("sync: -get takes no files, -m, -local or -resolve")
		}
		result, err = v.GetLatest()
	} else {
		result, err = v.SyncAt(*message, *local, *resolve, paths, now())
	}
	if *asJSON {
		// One vault or several, -json gives the same shape, and a sync that
		// couldn't run is in it as failed.
		if werr := writeJSON(stdout, syncsOut{[]syncOut{syncOutOf(v, result, err)}}); werr != nil {
			return werr
		}
		if err != nil {
			return errProblems
		}
	} else if err == nil {
		_, err = io.WriteString(stdout, result.String())
	}
	if err != nil {
		return err
	}
	// A commit asked to stay local has done all it was asked.
	if done := result.OK() || *local && result.Status == vault.Local; !done {
		return errProblems
	}
	return nil
}

// syncsOut is what sync -json prints: each vault's sync, in the order given.
type syncsOut struct {
	Vaults []syncOut `json:"vaults"`
}

// syncOut is one vault's sync as -json gives it.
type syncOut struct {
	Vault  string   `json:"vault"`
	State  string   `json:"state"`
	Status string   `json:"status"`
	Lines  []string `json:"lines"`
}

// syncOutOf gives a vault's sync result, or the error that stopped it, as
// -json does.
func syncOutOf(v *vault.Vault, r *vault.SyncResult, err error) syncOut {
	if err != nil {
		return syncOut{Vault: v.Name(), State: "failed", Status: err.Error(), Lines: []string{}}
	}
	return syncOut{Vault: v.Name(), State: r.State(), Status: r.Status, Lines: append([]string{}, r.Lines...)}
}

// syncVaults syncs each vault as a bare wiz sync (or wiz sync -get) would,
// carrying on past one that fails, and ends with a status line for them all.
// The vaults in bad, which wouldn't open, are among the failed.
func syncVaults(vs []*vault.Vault, bad []shut, get, asJSON bool, stdout io.Writer) error {
	var b strings.Builder
	var failed []string
	outs := []syncOut{}
	for _, v := range bad {
		fmt.Fprintf(&b, "## %s\n%v\n", v.name, v.err)
		failed = append(failed, v.name)
		outs = append(outs, syncOut{Vault: v.name, State: "failed", Status: v.err.Error(), Lines: []string{}})
	}
	for _, v := range vs {
		fmt.Fprintf(&b, "## %s\n", v.Name())
		var result *vault.SyncResult
		var err error
		if get {
			result, err = v.GetLatest()
		} else {
			result, err = v.SyncAt("", false, false, nil, now())
		}
		outs = append(outs, syncOutOf(v, result, err))
		switch {
		case err != nil:
			fmt.Fprintf(&b, "%v\n", err)
			failed = append(failed, v.Name())
		case !result.OK():
			failed = append(failed, v.Name())
			fallthrough
		default:
			b.WriteString(result.String())
		}
	}
	b.WriteString("\n")
	switch {
	case len(failed) > 0 && get:
		fmt.Fprintf(&b, "Not updated: %s; see above\n", strings.Join(failed, ", "))
	case len(failed) > 0:
		fmt.Fprintf(&b, "Not shared: %s; see above\n", strings.Join(failed, ", "))
	case get:
		b.WriteString("Every vault has the latest\n")
	default:
		b.WriteString("Every vault is shared and up to date\n")
	}
	var err error
	if asJSON {
		err = writeJSON(stdout, syncsOut{outs})
	} else {
		_, err = io.WriteString(stdout, b.String())
	}
	if err != nil {
		return err
	}
	if len(failed) > 0 {
		return errProblems
	}
	return nil
}

// vaultsCmd lists the registry, or adds a vault to it.
func vaultsCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("vaults", flag.ContinueOnError)
	add := fs.String("add", "", "register the vault at this path under its own name")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if *add != "" {
		root, err := vault.Find(*add)
		if err != nil {
			return err
		}
		v, err := vault.Open(root)
		if err != nil {
			return err
		}
		reg[v.Name()] = v.Root
		if err := reg.Save(); err != nil {
			return err
		}
	}
	var b strings.Builder
	for _, n := range reg.Names() {
		fmt.Fprintf(&b, "%s\t%s\n", n, reg[n])
	}
	if len(reg) == 0 {
		b.WriteString("no vaults registered; wiz vaults -add path registers one\n")
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}
