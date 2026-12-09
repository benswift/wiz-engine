// Package registry reads the machine-local list of vaults, which maps each
// vault's name to its clone, so commands can name vaults rather than depend on
// the working directory.
package registry

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Env names the variable that points at a registry other than the default,
// for tests and for running as another user.
const Env = "WIZ_REGISTRY"

// A Registry maps vault names to the absolute paths of their clones.
type Registry map[string]string

type file struct {
	Vaults map[string]string `toml:"vaults"`
}

// Path is where the registry lives: ~/.config/wiz/vaults.toml on every
// platform, so the instructions are the same everywhere.
func Path() (string, error) {
	if p := os.Getenv(Env); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "wiz", "vaults.toml"), nil
}

// Load reads the registry. A machine without one has an empty registry.
func Load() (Registry, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	var f file
	if _, err := toml.DecodeFile(p, &f); errors.Is(err, fs.ErrNotExist) {
		return Registry{}, nil
	} else if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	r := Registry{}
	home, _ := os.UserHomeDir()
	for name, dir := range f.Vaults {
		if rest, ok := strings.CutPrefix(dir, "~/"); ok && home != "" {
			dir = filepath.Join(home, rest)
		}
		r[name] = filepath.Clean(dir)
	}
	return r, nil
}

// Names lists the registered vaults in order.
func (r Registry) Names() []string {
	names := make([]string, 0, len(r))
	for n := range r {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Save writes the registry, creating its folder.
func (r Registry) Save() error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# The vaults on this machine, by name; wiz's commands take these names.\n[vaults]\n")
	for _, n := range r.Names() {
		fmt.Fprintf(&b, "%s = %q\n", n, filepath.ToSlash(r[n]))
	}
	return os.WriteFile(p, []byte(b.String()), 0o644)
}
