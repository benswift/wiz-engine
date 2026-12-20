package vault

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/benswift/wiz-engine/internal/registry"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/unicode/norm"
)

// A Record is one typed Markdown file, as wiz shows it and queries see it.
type Record struct {
	Vault  string         `json:"vault"`
	Path   string         `json:"path"`
	Type   string         `json:"type"`
	Title  string         `json:"title"`
	Fields map[string]any `json:"fields"`
	Body   string         `json:"body,omitempty"`
}

// Records reads every record a type claims, or only those of the named types,
// with its body when withBody is set. A record whose frontmatter can't be
// read is left out; wiz validate reports it.
func (v *Vault) Records(withBody bool, types ...string) ([]Record, error) {
	paths, err := files(v.Root)
	if err != nil {
		return nil, err
	}
	paths = slices.DeleteFunc(paths, func(p string) bool {
		t := v.typeFor(p)
		return t == nil || len(types) > 0 && !slices.Contains(types, t.Name)
	})
	read, err := parallel(paths, func(p string) (*Record, error) {
		r, err := v.read(p, withBody)
		if errors.Is(err, errUnreadable) {
			return nil, nil
		}
		return &r, err
	})
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, r := range read {
		if r != nil {
			out = append(out, *r)
		}
	}
	return out, nil
}

var errUnreadable = errors.New("the frontmatter can't be read")

// Backlinks reads, without bodies, the other records whose fields link to the
// record at p: the vault's own, then those of each other vault this machine
// knows that may link into it, by vault name. Each vault's are grouped by type
// name, newest first within a dated type and by path within the rest.
func (v *Vault) Backlinks(p string) ([]Record, error) {
	out, err := v.linkers(v.Name(), p)
	if err != nil {
		return nil, err
	}
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	for _, name := range reg.Names() {
		other, err := Open(reg[name])
		if err != nil || other.Name() == v.Name() || !other.Config.LinksOut.Allows(v.Name()) {
			continue // a vault that isn't on this machine links to nothing here
		}
		rs, err := other.linkers(v.Name(), p)
		if err != nil {
			return nil, err
		}
		out = append(out, rs...)
	}
	return out, nil
}

// linkers reads, without bodies, the records in v whose fields link to the
// record at p in the vault called in, as Backlinks orders one vault's.
func (v *Vault) linkers(in, p string) ([]Record, error) {
	all, err := v.Records(false)
	if err != nil {
		return nil, err
	}
	target := linkName(p)
	all = slices.DeleteFunc(all, func(r Record) bool {
		return v.Name() == in && r.Path == p || !slices.ContainsFunc(FieldLinks(r.Fields), func(l string) bool { return LinksTo(v.Name(), in, target, l) })
	})
	slices.SortFunc(all, func(a, b Record) int {
		if c := strings.Compare(a.Type, b.Type); c != 0 {
			return c
		}
		if t := v.TypeNamed(a.Type); t != nil && t.Filename == "dated" {
			return strings.Compare(b.Path, a.Path)
		}
		return strings.Compare(a.Path, b.Path)
	})
	return all, nil
}

// Get reads one record, with its body.
func (v *Vault) Get(p string) (Record, error) {
	if v.typeFor(p) == nil {
		return Record{}, fmt.Errorf("%s isn't a record: no type in %s/ claims it", p, TypesFolder)
	}
	r, err := v.read(p, true)
	if errors.Is(err, errUnreadable) {
		return Record{}, fmt.Errorf("%s: %w; wiz validate %s says why", p, err, v.Name())
	}
	return r, err
}

func (v *Vault) read(p string, withBody bool) (Record, error) {
	data, err := os.ReadFile(v.Abs(p))
	if err != nil {
		return Record{}, err
	}
	fm, body, err := splitFrontmatter(data)
	if err != nil {
		return Record{}, errUnreadable
	}
	fields := map[string]any{}
	if fm != nil {
		clean, err := present(fm)
		if err != nil {
			return Record{}, err
		}
		fields, _ = clean.(map[string]any)
	}
	r := Record{Vault: v.Name(), Path: p, Type: v.TypeOf(p), Title: title(fm, body), Fields: fields}
	if withBody {
		r.Body = string(body)
	}
	return r, nil
}

// Abs is the absolute path of slash-separated p in the vault.
func (v *Vault) Abs(p string) string {
	return filepath.Join(v.Root, filepath.FromSlash(p))
}

// Rel makes an absolute or working-directory-relative path slash-separated
// and relative to the vault, refusing one outside it.
func (v *Vault) Rel(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(v.Root, abs)
	if err != nil || outside(filepath.ToSlash(rel)) {
		return "", fmt.Errorf("%s is outside the %s vault", p, v.Name())
	}
	return filepath.ToSlash(rel), nil
}

// Resolve turns a path within the vault, with or without its .md, into the
// file's slash-separated path.
func (v *Vault) Resolve(p string) (string, error) {
	p, err := v.Inside(p)
	if err != nil {
		return "", err
	}
	for _, cand := range []string{p, p + ".md"} {
		if _, err := os.Stat(v.Abs(cand)); err == nil {
			return cand, nil
		}
	}
	return "", fmt.Errorf("%s:%s doesn't exist", v.Name(), p)
}

// A Field is one name and value to write into a record's frontmatter.
type Field struct {
	Name  string
	Value *yaml.Node // nil removes the field
}

// ParseSet reads "name=value" as a field. The value is YAML, with two
// conveniences for writing records: a wiki-link such as [[people/ann-lee]]
// is a string, and so is each item of a list such as [[[a]], [[b]]].
func ParseSet(s string) (Field, error) {
	name, value, ok := strings.Cut(s, "=")
	if !ok || !fieldName.MatchString(name) {
		return Field{}, fmt.Errorf("--set wants name=value, not %q", s)
	}
	n, err := valueNode(strings.TrimSpace(value))
	if err != nil {
		return Field{}, fmt.Errorf("--set %s: %w", name, err)
	}
	return Field{name, n}, nil
}

var fieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// valueNode turns a --set value into a YAML node.
func valueNode(s string) (*yaml.Node, error) {
	switch {
	case strings.HasPrefix(s, "[[") && !strings.HasPrefix(s, "[[[") && strings.HasSuffix(s, "]]") && strings.Count(s, "[[") == 1:
		return linkNode(s), nil
	case strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]"):
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, item := range splitList(s[1 : len(s)-1]) {
			n, err := valueNode(item)
			if err != nil {
				return nil, err
			}
			seq.Content = append(seq.Content, n)
		}
		return seq, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(s), &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: ""}, nil
	}
	n := doc.Content[0]
	if n.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("%q isn't a single value or a [list]", s)
	}
	return n, nil
}

// splitList splits a list's items at commas outside [[links]] and outside
// an item that is quoted, as YAML quotes one: from its first character, so an
// apostrophe within a word is only an apostrophe.
func splitList(s string) []string {
	var items []string
	depth, start := 0, 0
	var quote rune // the quote an item is inside, or 0
	escaped := false
	for i, r := range s {
		switch {
		case escaped:
			escaped = false
		case quote == '"' && r == '\\', quote == '\'' && r == '\'' && strings.HasPrefix(s[i+1:], "'"):
			escaped = true // \" in double quotes, '' in single
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case (r == '"' || r == '\'') && depth == 0 && strings.TrimSpace(s[start:i]) == "":
			quote = r
		case r == '[':
			depth++
		case r == ']':
			depth--
		case r == ',':
			if depth == 0 {
				items = append(items, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if last := strings.TrimSpace(s[start:]); last != "" || len(items) > 0 {
		items = append(items, last)
	}
	return slices.DeleteFunc(items, func(i string) bool { return i == "" })
}

// StringField is a field holding text exactly as given.
func StringField(name, value string) Field {
	return Field{name, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}}
}

func linkNode(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.DoubleQuotedStyle, Value: s}
}

// JSONFields turns a JSON object's members into fields, in name order, as
// they would be written from --set: dates and links keep the vault's form.
func JSONFields(obj map[string]any) ([]Field, error) {
	names := make([]string, 0, len(obj))
	for k := range obj {
		names = append(names, k)
	}
	slices.Sort(names)
	var out []Field
	for _, k := range names {
		if !fieldName.MatchString(k) {
			return nil, fmt.Errorf("%q isn't a field name", k)
		}
		n, err := jsonNode(obj[k])
		if err != nil {
			return nil, err
		}
		out = append(out, Field{k, n})
	}
	return out, nil
}

var isoDateOnly = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func jsonNode(v any) (*yaml.Node, error) {
	switch v := v.(type) {
	case string:
		switch {
		case strings.HasPrefix(v, "[["):
			return linkNode(v), nil
		case isoDateOnly.MatchString(v):
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!timestamp", Value: v}, nil
		}
	case []any:
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, e := range v {
			n, err := jsonNode(e)
			if err != nil {
				return nil, err
			}
			if n.Kind != yaml.ScalarNode {
				seq.Style = 0
			}
			seq.Content = append(seq.Content, n)
		}
		return seq, nil
	}
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, err
	}
	return &n, nil
}

// setFields writes fields into a record's frontmatter, keeping the order and
// form of the fields it doesn't touch. New fields go at the end.
func setFields(data []byte, fields []Field) ([]byte, error) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	var head, body []byte
	if rest, ok := bytes.CutPrefix(data, []byte("---\n")); ok {
		switch end := bytes.Index(rest, []byte("\n---\n")); {
		case bytes.HasPrefix(rest, []byte("---\n")):
			body = rest[4:]
		case end >= 0:
			head, body = rest[:end+1], rest[end+5:]
		case bytes.HasSuffix(rest, []byte("\n---")):
			head = rest[:len(rest)-3]
		default:
			return nil, errors.New("the frontmatter has no closing --- line")
		}
	} else {
		body = data
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(head, &doc); err != nil {
		return nil, fmt.Errorf("the frontmatter isn't valid YAML: %w", err)
	}
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if len(doc.Content) > 0 {
		if doc.Content[0].Kind != yaml.MappingNode {
			return nil, errors.New("the frontmatter isn't a set of fields")
		}
		m = doc.Content[0]
	}
	for _, f := range fields {
		i := slices.IndexFunc(pairs(m), func(k *yaml.Node) bool { return k.Value == f.Name })
		switch {
		case f.Value == nil && i >= 0:
			m.Content = slices.Delete(m.Content, 2*i, 2*i+2)
		case f.Value == nil:
		case i >= 0:
			m.Content[2*i+1] = f.Value
		default:
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: f.Name}, f.Value)
		}
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	if len(m.Content) > 0 {
		enc := yaml.NewEncoder(&b)
		enc.SetIndent(2)
		if err := enc.Encode(m); err != nil {
			return nil, err
		}
		if err := enc.Close(); err != nil {
			return nil, err
		}
	}
	b.WriteString("---\n")
	b.Write(body)
	return b.Bytes(), nil
}

// pairs returns a mapping's key nodes.
func pairs(m *yaml.Node) []*yaml.Node {
	keys := make([]*yaml.Node, 0, len(m.Content)/2)
	for i := 0; i+1 < len(m.Content); i += 2 {
		keys = append(keys, m.Content[i])
	}
	return keys
}

// Slug turns a title into lowercase words joined by hyphens, as filenames
// are written.
func Slug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFKD.String(strings.ToLower(title)) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		default:
			dash = true
		}
	}
	s := b.String()
	for len(s) > 60 {
		i := strings.LastIndexByte(s[:60], '-')
		if i <= 0 {
			s = s[:60]
			break
		}
		s = s[:i]
	}
	return s
}

// NewPath is where a new record of type t titled title goes, named name
// when that is given.
func (t *Type) NewPath(title, name string, today time.Time) (string, error) {
	slug := Slug(cmp.Or(name, title))
	if slug == "" {
		return "", errors.New("give the record a title, or a filename with -name")
	}
	file := slug + ".md"
	if t.Filename == "dated" {
		file = today.Format(time.DateOnly) + "-" + file
	}
	if t.Folder == "." || t.Folder == "" {
		return file, nil
	}
	return t.Folder + "/" + file, nil
}

// A Write is the outcome of a write through wiz: the files it changed and
// whether they were committed.
type Write struct {
	Vault     *Vault   `json:"-"`
	Paths     []string `json:"paths"`
	Committed string   `json:"committed,omitempty"`
}

// ErrExists is in the error for a new record whose path is taken.
var ErrExists = errors.New("already exists")

// Add writes a new record of type typeName with fields and body, refusing
// it if it doesn't validate, and commits it when the vault's policy says so.
func (v *Vault) Add(typeName, name string, fields []Field, body string, message string, today time.Time) (*Write, error) {
	unlock, err := v.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	t := v.TypeNamed(typeName)
	if t == nil {
		return nil, fmt.Errorf("the %s vault has no %q type; its types are %s", v.Name(), typeName, strings.Join(v.typeNames(), ", "))
	}
	ttl := ""
	for _, f := range fields {
		if f.Name == "title" && f.Value != nil {
			ttl = f.Value.Value
		}
	}
	p, err := t.NewPath(ttl, name, today)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(v.Abs(p)); err == nil {
		return nil, fmt.Errorf("%s:%s %w; update it, or give the new one another title or -name", v.Name(), p, ErrExists)
	}
	// Title first, as every record writes it.
	slices.SortStableFunc(fields, func(a, b Field) int {
		return boolRank(b.Name == "title") - boolRank(a.Name == "title")
	})
	if body != "" && !strings.HasPrefix(body, "\n") {
		body = "\n" + body
	}
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	data, err := setFields([]byte(body), fields)
	if err != nil {
		return nil, err
	}
	if err := v.mayCommit([]string{p}); err != nil {
		return nil, err
	}
	if err := v.writeChecked(p, data, nil, today); err != nil {
		return nil, err
	}
	return v.commitWrite([]string{p}, cmp.Or(message, fmt.Sprintf("%s: add %s", path.Dir(p), path.Base(p))))
}

// AddOnce adds a record as Add does, unless a record of the type already
// matches expr, as Match takes it: then it appends body to the first of them
// by path instead, and adds nothing. The check and the write hold the vault's
// lock together, so two writers can't both add. appended says which it did;
// a blank body appends nothing.
func (v *Vault) AddOnce(typeName, name string, fields []Field, body, message, expr string, today time.Time) (w *Write, appended bool, err error) {
	unlock, err := v.lock()
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	if v.TypeNamed(typeName) == nil {
		return nil, false, fmt.Errorf("the %s vault has no %q type; its types are %s", v.Name(), typeName, strings.Join(v.typeNames(), ", "))
	}
	rs, err := v.Records(false, typeName)
	if err != nil {
		return nil, false, err
	}
	matched, err := Match(rs, expr, today)
	if err != nil {
		return nil, false, err
	}
	if len(matched) == 0 {
		w, err := v.Add(typeName, name, fields, body, message, today)
		return w, false, err
	}
	p := slices.MinFunc(matched, func(a, b Record) int { return strings.Compare(a.Path, b.Path) }).Path
	if strings.TrimSpace(body) == "" {
		return &Write{Vault: v, Paths: []string{p}}, true, nil
	}
	w, err = v.Append(p, body, message, today)
	return w, true, err
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (v *Vault) typeNames() []string {
	var names []string
	for _, t := range v.Types {
		if len(t.Match) > 0 {
			names = append(names, t.Name)
		}
	}
	return names
}

// Update sets and removes fields of the records at paths, all or none: it
// writes nothing if any record would gain a problem, and commits them
// together when the vault's policy says so.
func (v *Vault) Update(paths []string, fields []Field, message string, today time.Time) (*Write, error) {
	unlock, err := v.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	paths = slices.Compact(slices.Sorted(slices.Values(paths)))
	if err := v.mayCommit(paths); err != nil {
		return nil, err
	}
	pending, was := map[string][]byte{}, map[string][]byte{}
	for _, p := range paths {
		if v.typeFor(p) == nil {
			return nil, fmt.Errorf("%s isn't a record: no type in %s/ claims it", p, TypesFolder)
		}
		old, err := os.ReadFile(v.Abs(p))
		if err != nil {
			return nil, err
		}
		was[p] = old
		if pending[p], err = setFields(old, fields); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	all, err := files(v.Root)
	if err != nil {
		return nil, err
	}
	before, err := v.validatePaths(all, paths, nil, today)
	if err != nil {
		return nil, err
	}
	after, err := v.validatePaths(all, paths, pending, today)
	if err != nil {
		return nil, err
	}
	var added []string
	for _, a := range after {
		if !slices.Contains(before, a) {
			if len(paths) > 1 {
				a.Message = v.Name() + ":" + a.Path + ": " + a.Message
			}
			added = append(added, a.Message)
		}
	}
	switch {
	case len(added) > 0 && len(paths) == 1:
		return nil, fmt.Errorf("%s:%s wasn't written, because it would have these problems:\n- %s", v.Name(), paths[0], strings.Join(added, "\n- "))
	case len(added) > 0:
		return nil, fmt.Errorf("nothing was written, because these records would have problems:\n- %s", strings.Join(added, "\n- "))
	}
	for i, p := range paths {
		if err := writeFile(v.Abs(p), pending[p]); err != nil {
			// Put back the records already written, so it is all or none.
			for _, done := range paths[:i] {
				if undo := writeFile(v.Abs(done), was[done]); undo != nil {
					return nil, fmt.Errorf("%w; and %s:%s couldn't be put back as it was: %w", err, v.Name(), done, undo)
				}
			}
			return nil, fmt.Errorf("nothing was written: %w", err)
		}
	}
	msg := fmt.Sprintf("update %d records", len(paths))
	if len(paths) == 1 {
		msg = fmt.Sprintf("%s: update %s", path.Dir(paths[0]), path.Base(paths[0]))
	}
	return v.commitWrite(paths, cmp.Or(message, msg))
}

// Append adds text to the end of the record at p.
func (v *Vault) Append(p, text, message string, today time.Time) (*Write, error) {
	unlock, err := v.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if v.typeFor(p) == nil {
		return nil, fmt.Errorf("%s isn't a record: no type in %s/ claims it", p, TypesFolder)
	}
	old, err := os.ReadFile(v.Abs(p))
	if err != nil {
		return nil, err
	}
	data := bytes.TrimRight(old, "\n")
	data = append(data, "\n\n"...)
	data = append(data, strings.TrimRight(text, "\n")+"\n"...)
	if err := v.mayCommit([]string{p}); err != nil {
		return nil, err
	}
	if err := v.writeChecked(p, data, old, today); err != nil {
		return nil, err
	}
	return v.commitWrite([]string{p}, cmp.Or(message, fmt.Sprintf("%s: append to %s", path.Dir(p), path.Base(p))))
}

// writeChecked writes data to p, where old is what p holds now (nil for a new
// file), unless that would give p problems it doesn't have. It checks data
// before writing anything, so a refused write never touches the disk.
func (v *Vault) writeChecked(p string, data, old []byte, today time.Time) error {
	all, err := files(v.Root)
	if err != nil {
		return err
	}
	var before []Problem
	if old != nil {
		if before, err = v.validatePaths(all, []string{p}, nil, today); err != nil {
			return err
		}
	}
	after, err := v.validatePaths(all, []string{p}, map[string][]byte{p: data}, today)
	if err != nil {
		return err
	}
	var added []string
	for _, a := range after {
		if !slices.Contains(before, a) {
			added = append(added, a.Message)
		}
	}
	if len(added) > 0 {
		return fmt.Errorf("%s:%s wasn't written, because it would have these problems:\n- %s", v.Name(), p, strings.Join(added, "\n- "))
	}
	if err := os.MkdirAll(filepath.Dir(v.Abs(p)), 0o755); err != nil {
		return err
	}
	return writeFile(v.Abs(p), data)
}

// writeFile replaces the file at name with data in one step, so a reader, or
// a wiz stopped partway, finds the old content or the new and never part of
// either. It writes a file beside name and renames it over name.
func writeFile(name string, data []byte) (err error) {
	mode := os.FileMode(0o644)
	if info, err := os.Lstat(name); err == nil {
		if !info.Mode().IsRegular() {
			return os.WriteFile(name, data, mode) // a link: write what it points to
		}
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".wiz-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Chmod(mode); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

// commitsOnWrite reports whether a write here is committed as it is made:
// the vault's policy says so, no workflow run is gathering its writes, and
// the vault is a clone.
func (v *Vault) commitsOnWrite() bool {
	if v.Config.Sync.Commit != "on_write" || v.Batch {
		return false
	}
	_, err := git(v.Root, "rev-parse", "--git-dir")
	return err == nil
}

// commitWrite commits the files a write touched when the vault commits on
// write, and only those.
func (v *Vault) commitWrite(paths []string, message string) (*Write, error) {
	w := &Write{Vault: v, Paths: paths}
	if !v.commitsOnWrite() {
		return w, nil
	}
	r, err := v.sync(message, true, false, paths, time.Now(), false)
	if err != nil {
		return nil, err
	}
	if r.State != SyncLocal {
		return nil, fmt.Errorf("the write is saved but not committed: %s", r.Status())
	}
	w.Committed = revParse(v.Root, "HEAD")[:min(10, len(revParse(v.Root, "HEAD")))]
	return w, nil
}
