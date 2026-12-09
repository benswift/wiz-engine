package vault

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// A Type is one record type, defined by a file in _types/: the paths it
// claims, how its files are named and the JSON Schema its frontmatter meets.
// A type file with no match is a library of definitions for the others.
type Type struct {
	Name string `yaml:"name"`
	// Folder is where wiz add puts a new record of this type.
	Folder string   `yaml:"folder"`
	Match  []string `yaml:"match"`
	// Exclude are paths the type's matches would claim but it leaves alone,
	// such as a vault's AGENTS.md under a catch-all.
	Exclude []string `yaml:"exclude"`
	// Priority breaks ties between types claiming the same path; a catch-all
	// takes a negative one.
	Priority int `yaml:"priority"`
	// Filename is "dated" (YYYY-MM-DD-words.md), "kebab" (words.md) or "any".
	Filename string `yaml:"filename"`
	// FutureDate, for a dated type, is why a filename dated after today is
	// wrong; empty allows it.
	FutureDate string         `yaml:"future_date"`
	Schema     map[string]any `yaml:"schema"`
	// Description is the first paragraph of the type file's body, on one line.
	Description string `yaml:"-"`

	schema  *schema
	builtin bool // defined by the engine, not the vault
}

// typeFor returns the type claiming the record at p, or nil.
func (v *Vault) typeFor(p string) *Type {
	var best *Type
	bestPrefix := -1
	for _, t := range v.Types {
		if slices.ContainsFunc(t.Exclude, func(x string) bool { return match(x, p) }) {
			continue
		}
		for _, m := range t.Match {
			if !match(m, p) {
				continue
			}
			// The longest literal start is the most specific claim.
			prefix := len(m)
			if i := strings.IndexAny(m, "*?[{"); i >= 0 {
				prefix = i
			}
			if best == nil || t.Priority > best.Priority || t.Priority == best.Priority && prefix > bestPrefix {
				best, bestPrefix = t, prefix
			}
		}
	}
	return best
}

// TypeNamed returns the type called name, or nil.
func (v *Vault) TypeNamed(name string) *Type {
	for _, t := range v.Types {
		if t.Name == name && len(t.Match) > 0 {
			return t
		}
	}
	return nil
}

// TypeOf names the type of the record at p, or "" for a file no type claims.
func (v *Vault) TypeOf(p string) string {
	if t := v.typeFor(p); t != nil {
		return t.Name
	}
	return ""
}

func (v *Vault) loadTypes() error {
	files, err := filepath.Glob(filepath.Join(v.Root, TypesFolder, "*.md"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("%s has no type files in %s/", v.Root, TypesFolder)
	}
	slices.Sort(files)
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	var types []*Type
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		fm, body, err := splitFrontmatter(data)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		raw, err := yaml.Marshal(fm)
		if err != nil {
			return err
		}
		var t Type
		if err := yaml.Unmarshal(raw, &t); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		para, _, _ := strings.Cut(strings.TrimSpace(string(body)), "\n\n")
		t.Description = strings.Join(strings.Fields(para), " ")
		want := strings.TrimSuffix(filepath.Base(f), ".md")
		if t.Name != want {
			return fmt.Errorf("%s: `name` should be %q, after its file", f, want)
		}
		if t.Schema == nil {
			t.Schema = map[string]any{}
		}
		doc, err := present(t.Schema)
		if err != nil {
			return err
		}
		if err := c.AddResource(t.Name+".json", doc); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		for _, m := range slices.Concat(t.Match, t.Exclude) {
			if !doublestar.ValidatePattern(m) {
				return fmt.Errorf("%s: %q isn't a valid path pattern", f, m)
			}
		}
		switch t.Filename {
		case "":
			t.Filename = "kebab"
		case "dated", "kebab", "any":
		default:
			return fmt.Errorf("%s: `filename` must be dated, kebab or any, not %q", f, t.Filename)
		}
		if t.Folder == "" && len(t.Match) > 0 {
			t.Folder = path.Dir(strings.SplitN(t.Match[0], "*", 2)[0] + "x")
		}
		types = append(types, &t)
	}
	builtins, err := v.builtinTypes()
	if err != nil {
		return err
	}
	for _, b := range builtins {
		if slices.ContainsFunc(types, func(t *Type) bool { return t.Name == b.Name }) {
			return fmt.Errorf("%s/%s.md: the engine defines the %s type itself; remove it", TypesFolder, b.Name, b.Name)
		}
		doc, err := present(b.Schema)
		if err != nil {
			return err
		}
		if err := c.AddResource(b.Name+".json", doc); err != nil {
			return err
		}
	}
	types = append(types, builtins...)
	for _, t := range types {
		if t.Name == "common" {
			if defs, ok := t.Schema["$defs"].(map[string]any); ok {
				v.schemaDefs = defs
			}
		}
	}
	for _, t := range types {
		if len(t.Match) == 0 {
			continue
		}
		compiled, err := c.Compile(t.Name + ".json")
		if err != nil {
			return fmt.Errorf("type %s: %w", t.Name, err)
		}
		props, _ := t.Schema["properties"].(map[string]any)
		t.schema = &schema{compiled: compiled, props: props, defs: v.schemaDefs, contact: v.Config.Contact}
	}
	slices.SortStableFunc(types, func(a, b *Type) int { return cmp.Compare(a.Name, b.Name) })
	v.Types = types
	return nil
}
