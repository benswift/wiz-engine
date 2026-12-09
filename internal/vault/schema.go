package vault

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// A schema checks one record type's frontmatter and explains, in plain words,
// what each field should hold.
type schema struct {
	compiled *jsonschema.Schema
	props    map[string]any // the schema's raw "properties"
	defs     map[string]any // the common type's raw "$defs"
	contact  string         // who to ask to add a field
}

// check validates frontmatter fields and returns one problem, without its
// path, per field that doesn't fit. A template may leave required fields for
// the record to fill.
func (s *schema) check(fm map[string]any, template bool) ([]Problem, error) {
	v, err := present(fm)
	if err != nil {
		return nil, err
	}
	err = s.compiled.Validate(v)
	if err == nil {
		return nil, nil
	}
	ve, ok := errors.AsType[*jsonschema.ValidationError](err)
	if !ok {
		return nil, err
	}
	fields := map[string]bool{}
	var unknown, missing, other []string
	for _, leaf := range leaves(ve) {
		switch k := leaf.ErrorKind.(type) {
		case *kind.AdditionalProperties:
			unknown = append(unknown, k.Properties...)
		case *kind.Required:
			if !template {
				missing = append(missing, k.Missing...)
			}
		default:
			if len(leaf.InstanceLocation) > 0 {
				fields[leaf.InstanceLocation[0]] = true
			} else {
				other = append(other, k.LocalizedString(english))
			}
		}
	}
	var out []Problem
	slices.Sort(missing)
	for _, f := range slices.Compact(missing) {
		out = append(out, Problem{Field: f, Message: fmt.Sprintf("has no `%s`; add it: %s", f, s.describe(s.props[f]))})
	}
	for _, f := range slices.Sorted(maps.Keys(fields)) {
		got, _ := json.Marshal(v.(map[string]any)[f], json.Deterministic(true))
		out = append(out, Problem{Field: f, Message: fmt.Sprintf("`%s` should be %s, not `%s`", f, s.describe(s.props[f]), got)})
	}
	slices.Sort(unknown)
	for _, f := range unknown {
		out = append(out, Problem{Field: f, Message: fmt.Sprintf("`%s` isn't a known field; check the spelling against the template, or ask %s to add it", f, s.contact)})
	}
	for _, m := range slices.Compact(slices.Sorted(slices.Values(other))) {
		out = append(out, Problem{Message: fmt.Sprintf("doesn't fit its type: %s; ask %s what it needs", m, s.contact)})
	}
	return out, nil
}

var english = message.NewPrinter(language.English)

func leaves(ve *jsonschema.ValidationError) []*jsonschema.ValidationError {
	if len(ve.Causes) == 0 {
		return []*jsonschema.ValidationError{ve}
	}
	var out []*jsonschema.ValidationError
	for _, c := range ve.Causes {
		out = append(out, leaves(c)...)
	}
	return out
}

// describe says in plain words what a raw schema accepts.
func (s *schema) describe(raw any) string {
	m, _ := raw.(map[string]any)
	if d, ok := m["description"].(string); ok {
		return d
	}
	if ref, ok := m["$ref"].(string); ok {
		_, name, _ := strings.Cut(ref, "#/$defs/")
		return s.describe(s.defs[name])
	}
	if enum, ok := m["enum"].([]any); ok {
		words := make([]string, len(enum))
		for i, e := range enum {
			words[i] = fmt.Sprint(e)
		}
		return "one of " + strings.Join(words, ", ")
	}
	if alts, ok := m["anyOf"].([]any); ok {
		words := make([]string, len(alts))
		for i, a := range alts {
			words[i] = s.describe(a)
		}
		return strings.Join(words, ", or ")
	}
	switch m["type"] {
	case "array":
		return "a list, each item " + s.describe(m["items"])
	case "integer":
		return "a whole number"
	case "number":
		return "a number"
	case "string":
		if m["format"] == "email" {
			return "an email address"
		}
		if m["format"] == "uri" {
			return "a web address starting https://"
		}
		return "text"
	}
	return "valid"
}
