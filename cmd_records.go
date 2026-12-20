package main

import (
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/benswift/wiz-engine/internal/registry"
	"github.com/benswift/wiz-engine/internal/vault"
)

func validateCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	write := fs.Bool("write", false, "write the report to the vault's problems report instead of printing it")
	commits := fs.String("commits", "", "also check this git revision range for changes outside each author's role")
	all := fs.Bool("all", false, "every registered vault")
	asJSON := fs.Bool("json", false, "print the problems as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	vs, rest, err := selectVaults(rest, *all)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return unexpected("validate", rest[0])
	}
	type result struct {
		Vault   string          `json:"vault"`
		Problem []vault.Problem `json:"problems"`
	}
	var results []result
	found := false
	for _, v := range vs {
		problems, err := v.Validate(now())
		if err != nil {
			return err
		}
		if *commits != "" {
			more, err := v.CheckCommits(*commits)
			if err != nil {
				return err
			}
			problems = append(problems, more...)
		}
		found = found || len(problems) > 0
		results = append(results, result{v.Name(), problems})
		if *asJSON {
			continue
		}
		if *write {
			if v.Config.ProblemsReport == "" {
				return fmt.Errorf("the %s vault names no problems_report in %s", v.Name(), vault.ConfigFile)
			}
			if err := os.WriteFile(v.Abs(v.Config.ProblemsReport), []byte(vault.Report(v.Root, problems)), 0o644); err != nil {
				return err
			}
			continue
		}
		report := vault.Listing(v.Root, problems)
		if len(vs) > 1 {
			report = "# " + v.Name() + "\n" + report
		}
		if _, err := io.WriteString(stdout, report); err != nil {
			return err
		}
	}
	if *asJSON {
		if err := writeJSON(stdout, results); err != nil {
			return err
		}
	}
	if found {
		return errProblems
	}
	return nil
}

func queryCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	all := fs.Bool("all", false, "every registered vault")
	asJSON := fs.Bool("json", false, "print the records, with their fields, as JSON")
	body := fs.Bool("body", false, "include each record's body in -json output")
	var labels []vault.Label
	fs.Func("label", "label each record with the name of the first label whose expression it matches, given as name=expression (repeatable)", func(s string) error {
		name, expr, ok := strings.Cut(s, "=")
		if !ok || strings.TrimSpace(name) == "" || strings.TrimSpace(expr) == "" {
			return fmt.Errorf("give -label as name=expression, not %q", s)
		}
		labels = append(labels, vault.Label{Name: strings.TrimSpace(name), Expr: expr})
		return nil
	})
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	vs, rest, err := selectVaults(rest, *all)
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		if looksLikeVault(rest[0]) {
			return fmt.Errorf("query: %q isn't a vault (%s); or if it starts the expression, give that as one argument, quoted", rest[0], knownVaults())
		}
		return errors.New("query: give the expression as one argument, quoted")
	}
	expr := ""
	if len(rest) == 1 {
		expr = rest[0]
	}
	records, names, err := vault.QueryLabelled(vs, expr, labels, *body, now())
	if err != nil {
		return err
	}
	if *asJSON {
		if names == nil {
			return writeJSON(stdout, records)
		}
		out := make([]labelled, len(records))
		for i, r := range records {
			out[i] = labelled{r, names[i]}
		}
		return writeJSON(stdout, out)
	}
	var b strings.Builder
	for i, r := range records {
		name := r.Path
		if len(vs) > 1 {
			name = r.Vault + ":" + r.Path
		}
		if names != nil {
			fmt.Fprintf(&b, "%s\t", names[i])
		}
		fmt.Fprintf(&b, "%s\t%s\n", name, r.Title)
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}

// labelled is a record as query -json gives it with -label: with the name of
// the first label it matches, if any.
type labelled struct {
	vault.Record
	Label string `json:"label,omitempty"`
}

func showCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the record's fields, title, type and body as JSON")
	allLinks := fs.Bool("links", false, "list every record linking to it, not just the first few of each type; with -json, as linked_from")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("show: name one record, as vault:path")
	}
	v, p, err := existingRef(rest[0])
	if err != nil {
		return err
	}
	if *asJSON {
		r, err := v.Get(p)
		if err != nil {
			return err
		}
		if !*allLinks {
			return writeJSON(stdout, r)
		}
		linkers, err := v.Backlinks(p)
		if err != nil {
			return err
		}
		return writeJSON(stdout, linked{r, linkers})
	}
	data, err := os.ReadFile(v.Abs(p))
	if err != nil {
		return err
	}
	if _, err := stdout.Write(data); err != nil {
		return err
	}
	linkers, err := v.Backlinks(p)
	if err != nil {
		return err
	}
	limit := linkedFromLimit
	if *allLinks {
		limit = len(linkers)
	}
	_, err = io.WriteString(stdout, linkedFrom(linkers, limit, vault.Ref{Vault: v, Path: p}.String()))
	return err
}

// linked is a record as show -json -links gives it: with the records linking
// to it, as Backlinks orders them.
type linked struct {
	vault.Record
	LinkedFrom []vault.Record `json:"linked_from"`
}

// linkedFromLimit is how many records of each type show lists as linking to
// a record, so a hub such as the team's own org doesn't bury the record.
const linkedFromLimit = 5

// linkedFrom lists the records linking to ref, as Backlinks orders them, at
// most limit of each vault's of each type, each by path (with its vault when
// that isn't ref's), title and any status.
func linkedFrom(linkers []vault.Record, limit int, ref string) string {
	if len(linkers) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nLinked from:\n")
	more := false
	own, _, _ := vault.ParseRef(ref)
	for i := 0; i < len(linkers); {
		first := linkers[i]
		j := i
		for j < len(linkers) && linkers[j].Type == first.Type && linkers[j].Vault == first.Vault {
			j++
		}
		if first.Vault == own {
			fmt.Fprintf(&b, "%s (%d)\n", first.Type, j-i)
		} else {
			fmt.Fprintf(&b, "%s in %s (%d)\n", first.Type, first.Vault, j-i)
		}
		for _, r := range linkers[i:min(j, i+limit)] {
			p := r.Path
			if r.Vault != own {
				p = r.Vault + ":" + p
			}
			fmt.Fprintf(&b, "  %s\t%s", p, r.Title)
			if s, ok := r.Fields["status"].(string); ok && s != "" {
				fmt.Fprintf(&b, "\t%s", s)
			}
			b.WriteString("\n")
		}
		if j-i > limit {
			fmt.Fprintf(&b, "  and %d more\n", j-i-limit)
			more = true
		}
		i = j
	}
	if more {
		fmt.Fprintf(&b, "To list them all: wiz show -links %s\n", ref)
	}
	return b.String()
}

func pathCmd(args []string, _ io.Reader, stdout io.Writer) error {
	args, err := parse(flag.NewFlagSet("path", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return errors.New("path: name a vault, or a file as vault:path")
	}
	if isVaultName(args[0]) {
		v, err := openVault(args[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, v.Root)
		return err
	}
	v, p, err := fileRef(args[0])
	if err != nil {
		return err
	}
	if resolved, err := v.Resolve(p); err == nil {
		p = resolved
	}
	_, err = fmt.Fprintln(stdout, v.Abs(p))
	return err
}

// fieldFlags are the -set and -unset flags shared by the writing commands.
type fieldFlags struct{ fields []vault.Field }

func (f *fieldFlags) register(fs *flag.FlagSet, unset bool) {
	fs.Func("set", "set a field, as name=value (repeatable); a value is YAML, a [[link]] or a [list]", func(s string) error {
		field, err := vault.ParseSet(s)
		f.fields = append(f.fields, field)
		return err
	})
	if unset {
		fs.Func("unset", "remove a field (repeatable)", func(s string) error {
			f.fields = append(f.fields, vault.Field{Name: s})
			return nil
		})
	}
}

// writeOut is a write as -json gives it: its vault, paths and any commit.
type writeOut struct {
	Vault string `json:"vault"`
	*vault.Write
}

// writesOut gives writes, in several vaults, as -json does.
func writesOut(writes []*vault.Write) []writeOut {
	out := []writeOut{}
	for _, w := range writes {
		out = append(out, writeOut{w.Vault.Name(), w})
	}
	return out
}

func printWrite(stdout io.Writer, asJSON bool, v *vault.Vault, w *vault.Write, verb string) error {
	if asJSON {
		return writeJSON(stdout, writeOut{v.Name(), w})
	}
	var names []string
	for _, p := range w.Paths {
		names = append(names, vault.Ref{Vault: v, Path: p}.String())
	}
	_, err := fmt.Fprintf(stdout, "%s %s (%s)\n", verb, strings.Join(names, ", "), commitNote(v, w))
	return err
}

// commitNote says whether a write was committed, and how to share it.
func commitNote(v *vault.Vault, w *vault.Write) string {
	if w.Committed == "" {
		return fmt.Sprintf("not committed; wiz sync %s commits and shares it", v.Name())
	}
	return fmt.Sprintf("committed %s; wiz sync %s shares it", w.Committed, v.Name())
}

func addCmd(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	var ff fieldFlags
	ff.register(fs, false)
	ttl := fs.String("title", "", "the record's title")
	name := fs.String("name", "", "words for the filename, instead of the title's")
	input := fs.String("input", "body", "what standard input holds: body, or json (an object of fields, with the body as \"body\")")
	once := fs.String("once", "", "a CEL expression, as wiz query takes: when a record of the type matches it, append the body to the first by path instead of adding")
	message := fs.String("m", "", "the commit message, where the vault commits on write")
	asJSON := fs.Bool("json", false, "print what was written as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return errors.New("add: name the vault and the type, as wiz add ben note")
	}
	v, err := openVault(rest[0])
	if err != nil {
		return err
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	body := string(data)
	fields := ff.fields
	if *input == "json" {
		var obj map[string]any
		if err := json.Unmarshal(data, &obj); err != nil {
			return fmt.Errorf("add -input json: %w", err)
		}
		body, _ = obj["body"].(string)
		delete(obj, "body")
		more, err := vault.JSONFields(obj)
		if err != nil {
			return err
		}
		fields = append(more, fields...)
	} else if *input != "body" {
		return fmt.Errorf("add: -input is body or json, not %q", *input)
	}
	if *ttl != "" {
		fields = append(fields, vault.StringField("title", strings.ReplaceAll(*ttl, "\n", " ")))
	}
	if strings.TrimSpace(*once) == "" {
		w, err := v.Add(rest[1], *name, fields, body, *message, now())
		if err != nil {
			return err
		}
		return printWrite(stdout, *asJSON, v, w, "added")
	}
	w, appended, err := v.AddOnce(rest[1], *name, fields, body, *message, *once, now())
	if err != nil {
		return err
	}
	if appended {
		return printWrite(stdout, *asJSON, v, w, "appended to")
	}
	return printWrite(stdout, *asJSON, v, w, "added")
}

func updateCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	var ff fieldFlags
	ff.register(fs, true)
	message := fs.String("m", "", "the commit message, where the vault commits on write")
	asJSON := fs.Bool("json", false, "print what was written as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 || len(ff.fields) == 0 {
		return errors.New("update: name the records, each as vault:path, and the fields to -set or -unset")
	}
	v, first, err := existingRef(rest[0])
	if err != nil {
		return err
	}
	paths := []string{first}
	for _, ref := range rest[1:] {
		other, p, err := existingRef(ref)
		if err != nil {
			return err
		}
		if other.Root != v.Root {
			return fmt.Errorf("update: %s is in the %s vault, and these records must all be in %s; update each vault's on their own", ref, other.Name(), v.Name())
		}
		paths = append(paths, p)
	}
	w, err := v.Update(paths, ff.fields, *message, now())
	if err != nil {
		return err
	}
	return printWrite(stdout, *asJSON, v, w, "updated")
}

func appendCmd(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("append", flag.ContinueOnError)
	message := fs.String("m", "", "the commit message, where the vault commits on write")
	asJSON := fs.Bool("json", false, "print what was written as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("append: name one record, as vault:path, and give the text on standard input")
	}
	text, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(text)) == "" {
		return errors.New("append: nothing on standard input to append")
	}
	v, p, err := existingRef(rest[0])
	if err != nil {
		return err
	}
	w, err := v.Append(p, string(text), *message, now())
	if err != nil {
		return err
	}
	return printWrite(stdout, *asJSON, v, w, "appended to")
}

func renameCmd(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("rename", flag.ContinueOnError)
	message := fs.String("m", "", "the commit message, where the vault commits on write")
	asJSON := fs.Bool("json", false, "print what was written as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	var pairs [][2]string
	switch {
	case len(rest) == 1 && rest[0] == "-":
		data, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		for n, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			from, to, ok := strings.Cut(line, "\t")
			if !ok {
				return fmt.Errorf("rename: line %d of standard input isn't a file and its new path, separated by a tab", n+1)
			}
			pairs = append(pairs, [2]string{from, to})
		}
	case len(rest) == 2:
		pairs = append(pairs, [2]string{rest[0], rest[1]})
	default:
		return errors.New("rename: name the file and its new path, either one as vault:path to move between vaults; or - to read such pairs, a tab between them, from standard input")
	}
	var moves []vault.Move
	opened := map[string]*vault.Vault{} // each vault once, however many pairs name it
	for _, pair := range pairs {
		m, err := movePair(pair[0], pair[1], opened)
		if err != nil {
			return err
		}
		moves = append(moves, m)
	}
	vaults, err := registeredVaults("rename")
	if err != nil {
		return err
	}
	writes, mentions, err := vault.MoveFiles(moves, *message, vaults)
	if err != nil {
		return err
	}
	if *asJSON {
		if mentions == nil {
			mentions = []vault.Mention{}
		}
		return writeJSON(stdout, struct {
			Writes   []writeOut      `json:"writes"`
			Mentions []vault.Mention `json:"mentions"`
		}{writesOut(writes), mentions})
	}
	if err := printMoves(stdout, moves, writes); err != nil {
		return err
	}
	return printMentions(stdout, mentions)
}

// registeredVaults opens every vault the registry names, for cmd, which
// follows links in all of them and so refuses while one won't open.
func registeredVaults(cmd string) ([]*vault.Vault, error) {
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	var vaults []*vault.Vault
	for _, n := range reg.Names() {
		v, err := openVault(n)
		if err != nil {
			where, _ := registry.Path()
			return nil, fmt.Errorf("wiz %s changed nothing, because it follows links in every vault this machine knows, and %w; fix that vault, or take its line out of %s", cmd, err, where)
		}
		vaults = append(vaults, v)
	}
	return vaults, nil
}

func removeCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	message := fs.String("m", "", "the commit message, where the vault commits on write")
	asJSON := fs.Bool("json", false, "print what was written as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("remove: name the files to delete, each as vault:path")
	}
	var removals []vault.Ref
	for _, ref := range rest {
		v, p, err := existingRef(ref)
		if err != nil {
			return err
		}
		removals = append(removals, vault.Ref{Vault: v, Path: p})
	}
	vaults, err := registeredVaults("remove")
	if err != nil {
		return err
	}
	writes, err := vault.RemoveFiles(removals, *message, vaults)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(stdout, struct {
			Writes []writeOut `json:"writes"`
		}{writesOut(writes)})
	}
	for _, w := range writes {
		if err := printWrite(stdout, false, w.Vault, w, "removed"); err != nil {
			return err
		}
	}
	return nil
}

// printMentions lists the text that still names a moved file's old location,
// for a person to change.
func printMentions(stdout io.Writer, mentions []vault.Mention) error {
	if len(mentions) == 0 {
		return nil
	}
	lines := []string{"text still naming an old location, which a move leaves alone; change it by hand:"}
	for _, m := range mentions {
		lines = append(lines, fmt.Sprintf("- %s:%s:%d names %s: %s", m.Vault, m.Path, m.Line, m.Moved, m.Text))
	}
	_, err := fmt.Fprintln(stdout, strings.Join(lines, "\n"))
	return err
}

// printMoves says what each move did, then, for each vault written, which
// other files had links repaired and whether it was committed.
func printMoves(stdout io.Writer, moves []vault.Move, writes []*vault.Write) error {
	moved := map[string]bool{} // vault:path, for either end of a move
	for _, m := range moves {
		moved[m.From.String()] = true
		moved[m.To.String()] = true
		if _, err := fmt.Fprintf(stdout, "renamed %s\n", m); err != nil {
			return err
		}
	}
	for _, w := range writes {
		var relinked []string
		for _, p := range w.Paths {
			if !moved[vault.Ref{Vault: w.Vault, Path: p}.String()] {
				relinked = append(relinked, p)
			}
		}
		line := w.Vault.Name() + ": "
		if len(relinked) > 0 {
			line += "relinked " + strings.Join(relinked, ", ") + "; "
		}
		if _, err := fmt.Fprintln(stdout, line+commitNote(w.Vault, w)); err != nil {
			return err
		}
	}
	return nil
}

// movePair reads one rename: the file, and where it goes. A new path with no
// vault is in the file's own vault, relative to the working folder unless the
// file was named as vault:path.
func movePair(fromRef, toRef string, opened map[string]*vault.Vault) (vault.Move, error) {
	open := func(ref string) (*vault.Vault, string, error) {
		name, p, ok := vault.ParseRef(ref)
		if !ok {
			return nil, ref, nil
		}
		v, seen := opened[name]
		if !seen {
			var err error
			if v, err = openVault(name); err != nil {
				return nil, "", err
			}
			opened[name] = v
		}
		p, err := v.Inside(p)
		return v, p, err
	}
	v, from, err := open(fromRef)
	if err != nil {
		return vault.Move{}, err
	}
	if v != nil {
		from, err = v.Resolve(from)
	} else {
		v, from, err = existingRef(fromRef)
	}
	if err != nil {
		return vault.Move{}, err
	}
	tv, to, err := open(toRef)
	if err != nil {
		return vault.Move{}, err
	}
	if tv == nil {
		// A bare new path is in the file's vault: from the working folder,
		// unless it is relative and the file was named as vault:path.
		tv = v
		if _, _, named := vault.ParseRef(fromRef); named && !filepath.IsAbs(toRef) {
			to, err = v.Inside(toRef)
		} else {
			to, err = v.Rel(toRef)
		}
		if err != nil {
			return vault.Move{}, err
		}
	}
	if filepath.Ext(from) == ".md" && filepath.Ext(to) == "" {
		to += ".md"
	}
	return vault.Move{From: vault.Ref{Vault: v, Path: from}, To: vault.Ref{Vault: tv, Path: to}}, nil
}

// typesCmd prints each vault's record types: where each lives, how its files
// are named, what it's for and its fields.
func typesCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("types", flag.ContinueOnError)
	all := fs.Bool("all", false, "every registered vault")
	asJSON := fs.Bool("json", false, "print the types as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	vs, rest, err := selectVaults(rest, *all)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return unexpected("types", rest[0])
	}
	type result struct {
		Vault       string               `json:"vault"`
		Definitions []vault.FieldSummary `json:"definitions"`
		Types       []vault.TypeSummary  `json:"types"`
	}
	var results []result
	var b strings.Builder
	for _, v := range vs {
		results = append(results, result{v.Name(), v.Definitions(), v.Summaries()})
		if len(vs) > 1 {
			b.WriteString("## " + v.Name() + "\n")
		}
		b.WriteString(v.Ontology())
	}
	if *asJSON {
		return writeJSON(stdout, results)
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}
