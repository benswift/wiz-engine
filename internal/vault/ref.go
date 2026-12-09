package vault

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A Ref names a file: a vault and the slash-separated path in it.
type Ref struct {
	Vault *Vault
	Path  string
}

// String writes the Ref as vault:path, as the CLI reads one.
func (r Ref) String() string { return r.Vault.Name() + ":" + r.Path }

// vaultName is the shape of a vault's name: lowercase words joined by hyphens.
var vaultName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidName reports whether s has the shape of a vault's name.
func ValidName(s string) bool { return vaultName.MatchString(s) }

// ParseRef splits a reference to a file in a named vault, such as
// lx:people/ann-lee, into the vault's name and the path in it, as both the
// CLI and cross-vault links write one. ok is false for anything else: a path
// with no vault, or one starting with a Windows drive (c:\..., c:/...).
func ParseRef(s string) (name, p string, ok bool) {
	name, p, ok = strings.Cut(s, ":")
	if !ok || !ValidName(name) || p == "" {
		return "", "", false
	}
	if r, _ := utf8.DecodeRuneInString(p); unicode.IsSpace(r) || r == ':' {
		return "", "", false
	}
	if len(name) == 1 && (p[0] == '/' || p[0] == '\\') {
		return "", "", false
	}
	return name, p, true
}

// outside reports whether p, clean and slash-separated from a vault's root,
// leaves the vault.
func outside(p string) bool { return p == ".." || strings.HasPrefix(p, "../") }

// within reports whether p names a file inside its vault as callers of
// MoveFiles and RemoveFiles must give it: clean, relative and not the root.
func within(p string) bool {
	return p != "" && p != "." && path.Clean(p) == p && !path.IsAbs(p) && !outside(p)
}

// Inside cleans p, a path from the vault's root (where a leading slash is
// that root), refusing one that leaves the vault.
func (v *Vault) Inside(p string) (string, error) {
	c := strings.TrimPrefix(path.Clean(filepath.ToSlash(p)), "/")
	if outside(c) {
		return "", fmt.Errorf("%s:%s is outside the %s vault", v.Name(), p, v.Name())
	}
	return c, nil
}
