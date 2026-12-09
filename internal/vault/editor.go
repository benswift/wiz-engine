package vault

import (
	"strings"
	"time"
)

// What an editor needs to check a record as it is written, before it is
// saved.

// Paths lists the vault's files as validation sees them, for CheckText.
func (v *Vault) Paths() ([]string, error) { return files(v.Root) }

// CheckText checks the file at p as holding data, against the vault's other
// files, all (from Paths), whether or not p exists yet.
func (v *Vault) CheckText(all []string, p string, data []byte, today time.Time) ([]Problem, error) {
	return v.validatePaths(all, []string{p}, map[string][]byte{p: data}, today)
}

// Fields describes the fields of the type claiming p, or returns nil when no
// type claims it. A field whose kind is a shared definition takes that
// definition's kind, and its description when the field has none, so an
// enum's values show whichever way the type reaches them.
func (v *Vault) Fields(p string) []FieldSummary {
	t := v.typeFor(p)
	if t == nil {
		return nil
	}
	fs := fields(t.Schema)
	for i, f := range fs {
		name := strings.TrimSuffix(strings.TrimPrefix(f.Kind, "["), "]")
		def, ok := v.schemaDefs[name].(map[string]any)
		if !ok {
			continue
		}
		d := field(name, def)
		if d.Kind != "" {
			fs[i].Kind = strings.Replace(f.Kind, name, d.Kind, 1)
		}
		if fs[i].Description == "" {
			fs[i].Description = d.Description
		}
	}
	return fs
}
