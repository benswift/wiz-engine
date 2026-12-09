package vault

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	kebabName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*(\.[a-z0-9]+)+$`)
	datedName = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-[a-z0-9]+(-[a-z0-9]+)*\.md$`)
	// Leftovers from conflicting edits: sync clients' conflicted copies, Git
	// merge tool backups, and Finder-style duplicates.
	conflictedCopy = regexp.MustCompile(`(?i:conflicted copy|sync-conflict)|\.orig$|\.rej$|_(BACKUP|BASE|LOCAL|REMOTE)_[0-9]+| [0-9]+\.\w+$|\([0-9]+\)\.\w+$`)
	markerLine     = regexp.MustCompile(`(?m)^(<{7}|>{7}|\|{7})( |$)`)
)

// A checker holds what checking one record needs from the rest of the vault.
type checker struct {
	v              *Vault
	idx            *linkIndex
	refs           []map[string]bool // per reference rule, the values its targets hold
	templateTitles map[string]bool
	today          time.Time
	// pending holds the content a write is about to give some files, checked
	// in place of what the disk holds.
	pending map[string][]byte
	// workflows reads the vault's workflows once, for the requests that
	// name them.
	workflows func() ([]*Workflow, error)
}

// Validate checks every file in the vault and returns the problems found,
// sorted by path.
func (v *Vault) Validate(today time.Time) ([]Problem, error) {
	paths, err := files(v.Root)
	if err != nil {
		return nil, err
	}
	return v.validate(paths, nil, nil, today)
}

// validatePaths checks only the files at paths, against the rest of the
// vault's files, all, as a write through wiz needs. A file in pending is
// checked as holding that content, whether or not it exists yet, so a write
// is checked before it touches the disk.
func (v *Vault) validatePaths(all, paths []string, pending map[string][]byte, today time.Time) ([]Problem, error) {
	only := map[string]bool{}
	for _, p := range paths {
		only[p] = true
	}
	for p := range pending {
		if !slices.Contains(all, p) {
			all = append(slices.Clone(all), p)
		}
	}
	return v.validate(all, only, pending, today)
}

// read reads the vault's file at p as the check should see it.
func (c *checker) read(p string) ([]byte, error) {
	if data, ok := c.pending[p]; ok {
		return data, nil
	}
	return os.ReadFile(c.v.Abs(p))
}

// validate checks the vault's files at paths, or only those of them in only
// if it isn't nil, reading pending's content for the files it names.
func (v *Vault) validate(paths []string, only map[string]bool, pending map[string][]byte, today time.Time) ([]Problem, error) {
	idx := newLinkIndex(paths)
	idx.vault, idx.root = v, v.Root
	c := &checker{v: v, idx: idx, refs: make([]map[string]bool, len(v.Config.Refs)),
		templateTitles: map[string]bool{}, today: today, pending: pending,
		workflows: sync.OnceValues(func() ([]*Workflow, error) { return v.workflowsIn(paths) })}
	for i := range c.refs {
		c.refs[i] = map[string]bool{}
	}
	var problems []Problem
	report := func(p, format string, args ...any) {
		problems = append(problems, Problem{Path: p, Message: fmt.Sprintf(format, args...)})
	}

	// First the files the records' checks depend on: templates, whose titles
	// a record mustn't keep, and the targets of references. A reference
	// target that isn't a record is checked here too, so it is read once.
	// Checking only some files reads the targets only if they cite any.
	readTargets := only == nil || c.citesAny(only)
	done := map[string]bool{}
	for _, p := range paths {
		isTemplate := v.isTemplate(p)
		var targetOf []int
		for i, r := range v.Config.Refs {
			if readTargets && match(r.Target, p) {
				targetOf = append(targetOf, i)
			}
		}
		if !isTemplate && len(targetOf) == 0 {
			continue
		}
		data, err := c.read(p)
		if err != nil {
			return nil, err
		}
		fm, body, fmErr := splitFrontmatter(data)
		for _, i := range targetOf {
			if fmErr == nil {
				if val := fmString(fm, v.Config.Refs[i].TargetField); val != "" {
					c.refs[i][val] = true
				}
			}
		}
		if isTemplate {
			if fmErr == nil && title(fm, body) != "" {
				c.templateTitles[title(fm, body)] = true
			}
			continue
		}
		if v.typeFor(p) == nil && (only == nil || only[p]) {
			checkFile(p, data, report)
			done[p] = true
		}
	}

	names := map[string][]string{} // filename → paths, for uniqueness
	var todo []string
	for _, p := range paths {
		base := path.Base(p)
		if base == ".gitkeep" || done[p] {
			continue
		}
		if only == nil || only[p] {
			todo = append(todo, p)
		}
		if !v.Config.UniqueFilenames || v.isTemplate(p) {
			continue
		}
		if t := v.typeFor(p); t != nil {
			names[base] = append(names[base], p)
		} else if a, ok := v.asset(p); ok && a.Unique {
			names[base] = append(names[base], p)
		}
	}
	found, err := parallel(todo, c.checkPath)
	if err != nil {
		return nil, err
	}
	for _, ps := range found {
		problems = append(problems, ps...)
	}
	for base, ps := range names {
		if len(ps) > 1 {
			for _, p := range ps {
				if only != nil && !only[p] {
					continue
				}
				report(p, "shares the filename %s with %s; filenames must be unique across the vault, so rename one", base, strings.Join(slices.DeleteFunc(slices.Clone(ps), func(q string) bool { return q == p }), " and "))
			}
		}
	}
	slices.SortStableFunc(problems, func(a, b Problem) int { return cmp.Compare(a.Path, b.Path) })
	return problems, nil
}

// checkPath checks the file at p: as a template, a record, an asset, or a
// file no type or asset rule claims.
func (c *checker) checkPath(p string) ([]Problem, error) {
	v := c.v
	var problems []Problem
	report := func(p, format string, args ...any) {
		problems = append(problems, Problem{Path: p, Message: fmt.Sprintf(format, args...)})
	}
	t, isRecord := v.typeFor(p), true
	var data []byte
	var err error
	if _, writing := c.pending[p]; t == nil && !v.isTemplate(p) && !writing {
		// Only text can hold conflict markers, so of an asset such as a PDF
		// read just enough to see it isn't text.
		data, err = readText(v.Abs(p))
	} else {
		data, err = c.read(p)
	}
	if err != nil {
		return nil, err
	}
	checkFile(p, data, report)

	base := path.Base(p)
	if v.isTemplate(p) {
		if t, isRecord = v.TypeNamed(strings.TrimSuffix(base, ".md")), false; t == nil {
			report(p, "is a template for no known record type; name it after one of the types in %s/", TypesFolder)
			return problems, nil
		}
	}
	if t != nil {
		found, err := c.checkRecord(p, data, t, isRecord)
		if err != nil {
			return nil, err
		}
		return append(problems, found...), nil
	}
	if a, ok := v.asset(p); ok {
		if a.Filename == "kebab" && !kebabName.MatchString(base) {
			report(p, "filenames are lowercase words joined by hyphens, with no spaces; rename it")
		}
		return problems, nil
	}
	if path.Ext(p) == ".md" && !strings.HasPrefix(p, TypesFolder+"/") {
		report(p, "is a Markdown file that no type claims; move it into a record folder, or ask %s to add a type for it", v.Config.Contact)
	}
	return problems, nil
}

// citesAny reports whether any of the files at paths holds a value that a
// reference rule would check.
func (c *checker) citesAny(paths map[string]bool) bool {
	v := c.v
	for p := range paths {
		data, err := c.read(p)
		if err != nil {
			continue
		}
		fm, _, err := splitFrontmatter(data)
		if err != nil {
			continue
		}
		for _, r := range v.Config.Refs {
			if slices.ContainsFunc(fmStrings(fm[r.Field]), r.pattern.MatchString) {
				return true
			}
		}
	}
	return false
}

// isTemplate reports whether p is a record template.
func (v *Vault) isTemplate(p string) bool {
	dir := strings.Trim(v.Config.Templates, "/")
	return dir != "" && strings.HasPrefix(p, dir+"/") && path.Ext(p) == ".md"
}

// checkRecord checks one record of type t, or one template when isRecord is
// false.
func (c *checker) checkRecord(p string, data []byte, t *Type, isRecord bool) ([]Problem, error) {
	var out []Problem
	say := func(format string, args ...any) {
		out = append(out, Problem{Path: p, Message: fmt.Sprintf(format, args...)})
	}
	base := path.Base(p)
	// A type's naming rule holds in its own folder; elsewhere, such as at the
	// root a catch-all claims, any name will do.
	inFolder := t.Folder == "." || strings.HasPrefix(p, t.Folder+"/")
	if isRecord && inFolder {
		switch t.Filename {
		case "dated":
			m := datedName.FindStringSubmatch(base)
			if m == nil {
				say("filenames here start with a date, like 2026-10-16-call-with-acme.md; rename it")
			} else if _, err := time.Parse(time.DateOnly, m[1]); err != nil {
				say("%s isn't a real date; rename it", m[1])
			} else if m[1] > c.today.Format(time.DateOnly) && t.FutureDate != "" {
				say("is dated %s, after today, but %s", m[1], t.FutureDate)
			}
		case "kebab":
			if !kebabName.MatchString(base) {
				say("filenames are lowercase words joined by hyphens, with no spaces; rename it")
			}
		}
	}

	fm, body, err := splitFrontmatter(data)
	if err != nil {
		say("%s; fix it so the fields can be read", err)
		return out, nil
	}
	ttl := title(fm, body)
	switch {
	case ttl == "":
		out = append(out, Problem{Path: p, Field: "title", Message: "has no title; add a `title:` field"})
	case isRecord && c.templateTitles[ttl]:
		out = append(out, Problem{Path: p, Field: "title", Message: fmt.Sprintf("still has the template's title %q; replace it", ttl)})
	}
	if fm != nil {
		found, err := t.schema.check(fm, !isRecord)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			f.Path = p
			out = append(out, f)
		}
	}
	if isRecord && t.Name == RequestType {
		name := fmString(fm, "workflow")
		all, err := c.workflows()
		if err != nil {
			return nil, err
		}
		if w, err := c.v.workflowNamed(all, name); err != nil {
			out = append(out, Problem{Path: p, Field: "workflow", Message: fmt.Sprintf("asks for the workflow %q, which doesn't exist", name)})
		} else if w.Host == "" {
			out = append(out, Problem{Path: p, Field: "workflow", Message: fmt.Sprintf("asks for %s, which runs on any machine, so nothing picks the request up", name)})
		}
	}
	if isRecord && t.Name == WorkflowType {
		_, more := c.v.parseWorkflow(p, data)
		for _, m := range more {
			say("%s", m)
		}
	}
	if isRecord {
		var targets []string
		var broken bool
		if bytes.Contains(body, []byte("[[")) { // spares copying long bodies, such as the archive's
			targets, broken = links(string(body))
		}
		for _, s := range frontmatterStrings(fm) {
			t, b := links(s)
			targets, broken = append(targets, t...), broken || b
			if m := c.idx.checkVaultPath(s); m != "" {
				say("%s", m)
			}
		}
		for _, target := range targets {
			if m := c.idx.check(target); m != "" {
				out = append(out, Problem{Path: p, Link: target, Message: m})
			}
		}
		if broken {
			say("has a `[[` that isn't a complete link; write it as `[[folder/name]]` or remove the brackets")
		}
		for i, r := range c.v.Config.Refs {
			for _, entry := range fmStrings(fm[r.Field]) {
				if r.pattern.MatchString(entry) && !c.refs[i][entry] {
					out = append(out, Problem{Path: p, Field: r.Field, Message: fmt.Sprintf(r.Message, entry)})
				}
			}
		}
	}
	return out, nil
}

// checkFile makes the checks that apply to every file: no leftover copies
// from conflicting edits, and no conflict markers.
func checkFile(p string, data []byte, report func(p, format string, args ...any)) {
	if conflictedCopy.MatchString(path.Base(p)) {
		report(p, "looks like a leftover copy from conflicting edits; merge anything worth keeping into the original, then delete it")
	}
	if isText(data) && hasMarker(data) {
		report(p, "contains Git conflict markers (lines starting <<<<<<<, ||||||| or >>>>>>>); keep the right content from both sides and remove the markers")
	}
}

// hasMarker reports whether data has a Git conflict marker line. The
// substring checks rule out nearly every file far faster than the regexp,
// which can't skip ahead to a line-anchored match.
func hasMarker(data []byte) bool {
	for _, run := range []string{"<<<<<<<", ">>>>>>>", "|||||||"} {
		if bytes.Contains(data, []byte(run)) {
			return markerLine.Match(data)
		}
	}
	return false
}

// sniffLen is how much of a file's start isText looks at, as Git does.
const sniffLen = 8000

// isText reports whether data looks like text rather than binary.
func isText(data []byte) bool {
	return !bytes.Contains(data[:min(len(data), sniffLen)], []byte{0})
}

// readText reads the file at name whole if it is text, or else only as much
// as showed it isn't.
func readText(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // only read
	head := make([]byte, sniffLen)
	n, err := io.ReadFull(f, head)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return head[:n], nil
	}
	if err != nil || !isText(head) {
		return head[:n], err
	}
	rest, err := io.ReadAll(f)
	return append(head, rest...), err
}
