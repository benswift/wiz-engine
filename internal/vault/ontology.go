package vault

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// A TypeSummary is a record type in brief: where its records live, how they
// are named, what the type is for and its fields.
type TypeSummary struct {
	Name        string         `json:"name"`
	Folder      string         `json:"folder"`
	Filename    string         `json:"filename"`
	Description string         `json:"description,omitempty"`
	Fields      []FieldSummary `json:"fields"`
}

// A FieldSummary is one frontmatter field, or shared definition, in brief: its kind
// (a definition's name, the values it takes, [kind] for a list, or "" for
// text), whether every record must have it, and its description.
type FieldSummary struct {
	Name        string `json:"name"`
	Kind        string `json:"kind,omitempty"`
	Required    bool   `json:"required,omitzero"`
	Description string `json:"description,omitempty"`
}

func (f FieldSummary) String() string {
	s := f.Name
	if f.Kind != "" {
		s += ": " + f.Kind
	}
	if f.Required {
		s += ", required"
	}
	if f.Description != "" {
		s += " (" + f.Description + ")"
	}
	return s
}

// Summaries describes the vault's own record types, leaving out libraries of
// definitions and the types the engine defines.
func (v *Vault) Summaries() []TypeSummary {
	var out []TypeSummary
	for _, t := range v.Types {
		if len(t.Match) == 0 || t.builtin {
			continue
		}
		out = append(out, TypeSummary{t.Name, t.Folder, t.Filename, t.Description, fields(t.Schema)})
	}
	return out
}

// Definitions describes the shared definitions the vault's types use.
func (v *Vault) Definitions() []FieldSummary {
	used := map[string]bool{}
	for _, t := range v.Types {
		if len(t.Match) > 0 && !t.builtin {
			refs(t.Schema, used)
		}
	}
	var out []FieldSummary
	for _, name := range slices.Sorted(maps.Keys(v.schemaDefs)) {
		if def, ok := v.schemaDefs[name].(map[string]any); ok && used[name] {
			out = append(out, field(name, def))
		}
	}
	return out
}

// Ontology is the vault's types for the startup brief: the fields every type
// shares and the shared definitions said once, then a line per type of where
// it lives and what it's for, and its other fields.
func (v *Vault) Ontology() string {
	types := v.Summaries()
	var common []FieldSummary
	if len(types) > 1 {
		for _, f := range types[0].Fields {
			if !slices.ContainsFunc(types[1:], func(t TypeSummary) bool { return !slices.Contains(t.Fields, f) }) {
				common = append(common, f)
			}
		}
	}
	var b strings.Builder
	if len(common) > 0 {
		b.WriteString("Every type has: " + join(common) + "\n")
	}
	if defs := v.Definitions(); len(defs) > 0 {
		b.WriteString("Shared definitions: " + join(defs) + "\n")
	}
	names := map[string]string{"dated": "YYYY-MM-DD-words.md", "kebab": "words.md", "any": "any name"}
	for _, t := range types {
		fmt.Fprintf(&b, "- %s, in %s/ as %s", t.Name, t.Folder, names[t.Filename])
		if t.Description != "" {
			b.WriteString(": " + t.Description)
		}
		rest := slices.DeleteFunc(slices.Clone(t.Fields), func(f FieldSummary) bool { return slices.Contains(common, f) })
		if len(rest) > 0 {
			b.WriteString("\n  " + join(rest))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func join(fs []FieldSummary) string {
	s := make([]string, len(fs))
	for i, f := range fs {
		s[i] = f.String()
	}
	return strings.Join(s, "; ")
}

// fields describes a schema's properties, in name order.
func fields(schema map[string]any) []FieldSummary {
	m, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]any)
	var out []FieldSummary
	for _, name := range slices.Sorted(maps.Keys(m)) {
		s, _ := m[name].(map[string]any)
		f := field(name, s)
		f.Required = slices.Contains(required, any(name))
		out = append(out, f)
	}
	return out
}

func field(name string, s map[string]any) FieldSummary {
	desc, _ := s["description"].(string)
	return FieldSummary{Name: name, Kind: kindOf(s), Description: desc}
}

// kindOf is a schema in a word or two: the definition it refers to, the values
// it takes, its type, or "" for text.
func kindOf(s map[string]any) string {
	if ref, ok := s["$ref"].(string); ok {
		_, name, _ := strings.Cut(ref, "#/$defs/")
		return name
	}
	if vals, ok := s["enum"].([]any); ok {
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = fmt.Sprint(v)
		}
		return strings.Join(parts, "|")
	}
	if c, ok := s["const"]; ok {
		return fmt.Sprint(c)
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if alts, ok := s[key].([]any); ok {
			parts := make([]string, len(alts))
			for i, a := range alts {
				am, _ := a.(map[string]any)
				if parts[i] = kindOf(am); parts[i] == "" {
					parts[i] = "text"
				}
			}
			return strings.Join(parts, " or ")
		}
	}
	switch t, _ := s["type"].(string); t {
	case "array":
		items, _ := s["items"].(map[string]any)
		k := kindOf(items)
		if k == "" {
			k = "text"
		}
		return "[" + k + "]"
	case "integer":
		return "int"
	case "string":
		f, _ := s["format"].(string)
		return f
	default:
		return t
	}
}

// refs adds the names of the shared definitions a schema refers to.
func refs(s any, used map[string]bool) {
	switch s := s.(type) {
	case map[string]any:
		if ref, ok := s["$ref"].(string); ok {
			if _, name, ok := strings.Cut(ref, "#/$defs/"); ok {
				used[name] = true
			}
		}
		for _, v := range s {
			refs(v, used)
		}
	case []any:
		for _, v := range s {
			refs(v, used)
		}
	}
}
