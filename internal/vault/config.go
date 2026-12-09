package vault

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"go.yaml.in/yaml/v3"
)

// ConfigFile is the vault's configuration at its root, mdbase's name for it.
const ConfigFile = "mdbase.yaml"

// TypesFolder holds the vault's type definitions, one Markdown file each.
const TypesFolder = "_types"

// Format is the newest vault format this engine reads. Every older one stays
// readable, so one engine serves every vault.
const Format = 1

// A Config is a vault's mdbase.yaml.
type Config struct {
	Format int    `yaml:"format"`
	Name   string `yaml:"name"`

	// How messages name the person to ask and the shared remote.
	Contact    string `yaml:"contact"`
	RemoteName string `yaml:"remote_name"`

	LinksOut LinkRule `yaml:"links_out"`

	Identities     string `yaml:"identities"`
	Templates      string `yaml:"templates"`
	ProblemsReport string `yaml:"problems_report"`
	Hooks          string `yaml:"hooks"`
	// UniqueFilenames makes every record's filename unique across the vault,
	// so a bare name can't be ambiguous.
	UniqueFilenames bool `yaml:"unique_filenames"`

	Sync      SyncPolicy     `yaml:"sync"`
	Workflows WorkflowPaths  `yaml:"workflows"`
	Assets    []AssetRule    `yaml:"assets"`
	Roles     []RoleRule     `yaml:"roles"`
	Default   string         `yaml:"default_role"`
	Refs      []ReferenceRef `yaml:"references"`
}

// A LinkRule says which other vaults a vault's records may link into: any
// when links_out is left out, none, or the vaults it lists.
type LinkRule struct {
	limited bool
	vaults  []string
}

// UnmarshalYAML reads links_out: none, or a list of vault names.
func (r *LinkRule) UnmarshalYAML(n *yaml.Node) error {
	if n.Tag == "!!null" {
		return nil
	}
	r.limited = true
	if n.Kind == yaml.ScalarNode && n.Value == "none" {
		return nil
	}
	if err := n.Decode(&r.vaults); err != nil || slices.ContainsFunc(r.vaults, func(v string) bool { return !vaultName.MatchString(v) }) {
		return errors.New("`links_out` must be none or a list of vault names")
	}
	return nil
}

// Allows reports whether records may link into the vault called name.
func (r LinkRule) Allows(name string) bool {
	return !r.limited || slices.Contains(r.vaults, name)
}

// A SyncPolicy says when writes are committed.
type SyncPolicy struct {
	// Commit is "on_write" (every write through wiz commits its files at
	// once) or "deferred" (writes stay uncommitted until wiz sync, which
	// then commits every changed file that validates).
	Commit string `yaml:"commit"`
}

// WorkflowPaths are the folders holding each kind of workflow: open for
// Starlark workflows anyone may write, admin for command workflows.
type WorkflowPaths struct {
	Open  string `yaml:"open"`
	Admin string `yaml:"admin"`
}

// An AssetRule claims paths that aren't records.
type AssetRule struct {
	Path     string `yaml:"path"`
	Filename string `yaml:"filename"` // "", "kebab"
	Unique   bool   `yaml:"unique"`   // counts towards unique_filenames
}

// A RoleRule says which role may change the paths it matches.
type RoleRule struct {
	Path string `yaml:"path"`
	Role string `yaml:"role"` // anyone, admin or automation
}

// A ReferenceRef checks that a value of one field, when it matches pattern,
// names a record whose target_field holds it.
type ReferenceRef struct {
	Field       string `yaml:"field"`
	Pattern     string `yaml:"pattern"`
	Target      string `yaml:"target"`
	TargetField string `yaml:"target_field"`
	Message     string `yaml:"message"`

	pattern *regexp.Regexp
}

// A Vault is one opened vault: where it is, its configuration and its types.
type Vault struct {
	Root   string
	Config Config
	Types  []*Type
	// Batch holds back the commits of writes. Whoever opens the vault within
	// a workflow's run sets it, since the run's writes are committed together
	// at its end, as one commit named after the workflow.
	Batch bool

	schemaDefs map[string]any
}

// Name is the vault's name from its config.
func (v *Vault) Name() string { return v.Config.Name }

// Open reads the vault at root.
func Open(root string) (*Vault, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, ConfigFile))
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if err := cfg.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(root, ConfigFile), err)
	}
	v := &Vault{Root: root, Config: cfg}
	if err := v.loadTypes(); err != nil {
		return nil, err
	}
	return v, nil
}

func (c *Config) check() error {
	switch {
	case c.Format < 1:
		return errors.New("needs `format: 1`")
	case c.Format > Format:
		return fmt.Errorf("is format %d, but this wiz reads up to format %d; update wiz", c.Format, Format)
	case !vaultName.MatchString(c.Name):
		return fmt.Errorf("`name` %q must be lowercase words joined by hyphens", c.Name)
	}
	if c.Contact == "" {
		c.Contact = "an admin"
	}
	if c.RemoteName == "" {
		c.RemoteName = "the remote"
	}
	if c.Default == "" {
		c.Default = "admin"
	}
	switch c.Sync.Commit {
	case "":
		c.Sync.Commit = "on_write"
	case "on_write", "deferred":
	default:
		return fmt.Errorf("`sync.commit` must be on_write or deferred, not %q", c.Sync.Commit)
	}
	for _, r := range c.Roles {
		if !slices.Contains([]string{"anyone", "admin", "automation"}, r.Role) {
			return fmt.Errorf("role %q for %s must be anyone, admin or automation", r.Role, r.Path)
		}
	}
	for i := range c.Refs {
		p, err := regexp.Compile(c.Refs[i].Pattern)
		if err != nil {
			return fmt.Errorf("reference pattern: %w", err)
		}
		c.Refs[i].pattern = p
	}
	globs := []string{}
	for _, a := range c.Assets {
		globs = append(globs, a.Path)
	}
	for _, r := range c.Roles {
		globs = append(globs, r.Path)
	}
	for _, r := range c.Refs {
		globs = append(globs, r.Target)
	}
	for _, g := range globs {
		if !doublestar.ValidatePattern(g) {
			return fmt.Errorf("%q isn't a valid path pattern", g)
		}
	}
	return nil
}

// Find returns the root of the vault containing dir: the nearest ancestor
// holding mdbase.yaml.
func Find(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ConfigFile)); err == nil {
			return dir, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("not inside a wiz vault (no %s above this folder)", ConfigFile)
		}
		dir = parent
	}
}

// match reports whether slash-separated p matches pattern.
func match(pattern, p string) bool {
	ok, _ := doublestar.Match(pattern, p)
	return ok
}

// asset returns the asset rule claiming p, if any.
func (v *Vault) asset(p string) (AssetRule, bool) {
	for _, a := range v.Config.Assets {
		if match(a.Path, p) {
			return a, true
		}
	}
	return AssetRule{}, false
}

// adminOnly lists what only an admin may change in every vault, whatever its
// roles say: what validates (types and config) and what runs (command
// workflows and Claude's session config).
func (v *Vault) adminOnly(p string) bool {
	if p == ConfigFile || p == ".claude/settings.json" || strings.HasPrefix(p, TypesFolder+"/") {
		return true
	}
	dir := strings.Trim(v.Config.Workflows.Admin, "/")
	return dir != "" && strings.HasPrefix(p, dir+"/")
}
