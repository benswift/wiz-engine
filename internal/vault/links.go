package vault

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/benswift/wiz-engine/internal/registry"
)

var (
	wikiLink   = regexp.MustCompile(`\[\[([^\[\]]+)\]\]`)
	fencedCode = regexp.MustCompile("(?ms)^```.*?^```")
	inlineCode = regexp.MustCompile("`[^`\n]*`")
)

// links returns the targets of the wiki-links in Markdown text, ignoring
// code, and whether the text also has a `[[` that opens no complete link.
func links(text string) (targets []string, broken bool) {
	// Stripping code only removes text, so without a `[[` there is nothing to
	// find; checking first skips the slow regexps for most text.
	if !strings.Contains(text, "[[") {
		return nil, false
	}
	text = inlineCode.ReplaceAllString(fencedCode.ReplaceAllString(text, ""), "")
	matches := wikiLink.FindAllStringSubmatch(text, -1)
	// Each complete link holds exactly one `[[`, so any more are broken.
	broken = strings.Count(text, "[[") > len(matches)
	for _, m := range matches {
		target, _, _ := strings.Cut(m[1], "|")
		// In a Markdown table the alias's `|` is escaped, `[[path\|text]]`.
		target = strings.TrimSuffix(target, `\`)
		target, _, _ = strings.Cut(target, "#")
		if target = strings.TrimSpace(target); target != "" {
			targets = append(targets, target)
		}
	}
	return targets, broken
}

// inCode reports, for each position in text, whether it is inside code that
// links ignores: a fenced block, or inline code outside one.
func inCode(text string) func(int) bool {
	var spans [][]int
	blanked := []byte(text)
	for _, m := range fencedCode.FindAllStringIndex(text, -1) {
		spans = append(spans, m)
		for i := m[0]; i < m[1]; i++ {
			if blanked[i] != '\n' {
				blanked[i] = ' '
			}
		}
	}
	spans = append(spans, inlineCode.FindAllIndex(blanked, -1)...)
	return func(i int) bool {
		for _, s := range spans {
			if s[0] <= i && i < s[1] {
				return true
			}
		}
		return false
	}
}

// frontmatterStrings returns every string value in frontmatter.
func frontmatterStrings(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case map[string]any:
		var out []string
		for _, e := range v {
			out = append(out, frontmatterStrings(e)...)
		}
		return out
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, frontmatterStrings(e)...)
		}
		return out
	}
	return nil
}

// linkIndex resolves wiki-link targets against the vault's files, and
// cross-vault links against the vaults the registry names.
type linkIndex struct {
	exists map[string]bool     // link names of every file
	byBase map[string][]string // last path element → link names
	dirs   map[string]bool     // every folder holding a file
	root   string              // the vault's folder, for asking Git what it ignores

	vault  *Vault
	mu     sync.Mutex            // guards others and roots, since records are checked in parallel
	others map[string]*linkIndex // by vault name, built on first use
	roots  []vaultRoot           // where the registered vaults are, read on first use
}

// vaultRoot is one way a frontmatter value can name a vault's folder: its
// absolute path, or its path from the home folder as ~/....
type vaultRoot struct {
	prefix string
	vault  string
}

func newLinkIndex(paths []string) *linkIndex {
	idx := &linkIndex{exists: map[string]bool{}, byBase: map[string][]string{}, dirs: map[string]bool{}}
	for _, p := range paths {
		name := linkName(p)
		idx.exists[name] = true
		idx.exists[p] = true
		idx.byBase[path.Base(name)] = append(idx.byBase[path.Base(name)], name)
		for d := path.Dir(p); d != "." && !idx.dirs[d]; d = path.Dir(d) {
			idx.dirs[d] = true
		}
	}
	return idx
}

// checkVaultPath returns a message if s is a path into a vault this machine
// knows, by its absolute path or as ~/..., that names nothing in it. Paths
// anywhere else are left alone: whether they exist depends on the machine,
// which would make validation give different answers on different ones.
func (idx *linkIndex) checkVaultPath(s string) string {
	if idx.vault == nil {
		return ""
	}
	s = filepath.ToSlash(strings.TrimSpace(s))
	drive := len(s) > 2 && s[1] == ':' && s[2] == '/' // C:/Users/...
	if !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "~/") && !drive {
		return ""
	}
	for _, r := range idx.vaultRoots() {
		rest, ok := strings.CutPrefix(s, r.prefix)
		if !ok || rest != "" && rest[0] != '/' {
			continue
		}
		rest = strings.Trim(rest, "/")
		in := idx
		if r.vault != idx.vault.Name() {
			if in = idx.other(r.vault); in == nil {
				return ""
			}
		}
		if rest == "" || in.exists[rest] || in.dirs[rest] {
			return ""
		}
		// A file the vault ignores, such as a rendered PDF, exists only on the
		// machines that made it, so whether it is there is no vault's problem.
		// The trailing-slash spelling lets a pattern like output/ claim a
		// folder that isn't on this disk.
		if _, err := git(in.root, "check-ignore", "--no-index", "--", rest, rest+"/"); err == nil {
			return ""
		}
		return fmt.Sprintf("names `%s`, which isn't in the %s vault; fix the path, or take it out if the file has gone", s, r.vault)
	}
	return ""
}

// vaultRoots lists the folders of this vault and every registered one, the
// longest first so a vault inside another's folder claims its own paths.
func (idx *linkIndex) vaultRoots() []vaultRoot {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.roots != nil {
		return idx.roots
	}
	dirs := map[string]string{idx.vault.Name(): idx.vault.Root}
	if reg, err := registry.Load(); err == nil {
		for name, dir := range reg {
			if name != idx.vault.Name() {
				dirs[name] = dir
			}
		}
	}
	home, _ := os.UserHomeDir()
	home = filepath.ToSlash(home)
	roots := []vaultRoot{}
	for name, dir := range dirs {
		dir = strings.TrimSuffix(filepath.ToSlash(dir), "/")
		roots = append(roots, vaultRoot{dir, name})
		if rel, ok := strings.CutPrefix(dir, home+"/"); ok && home != "" {
			roots = append(roots, vaultRoot{"~/" + rel, name})
		}
	}
	slices.SortFunc(roots, func(a, b vaultRoot) int { return len(b.prefix) - len(a.prefix) })
	idx.roots = roots
	return roots
}

// check returns a message if target doesn't name a file by its path.
func (idx *linkIndex) check(target string) string {
	if name, p, ok := ParseRef(target); ok && idx.vault != nil {
		if name != idx.vault.Name() {
			return idx.checkOther(name, p)
		}
		target = p // a link into this vault by its own name
	}
	// A file at the vault's root has no folder, so its name is its path.
	if idx.exists[target] {
		return ""
	}
	if strings.Contains(target, "/") {
		return fmt.Sprintf("links to `%s`, which doesn't exist; fix the path or create the record", target)
	}
	if matches := idx.byBase[target]; len(matches) == 1 {
		return fmt.Sprintf("links to `%s` by name only; write it with its folder, as `[[%s]]`", target, matches[0])
	}
	return fmt.Sprintf("links to `%s` by name only and no single record matches; write the link with its folder, like `[[people/ann-lee]]`", target)
}

// FieldLinks returns the targets of every wiki-link in a record's fields.
func FieldLinks(fields map[string]any) []string {
	var out []string
	for _, s := range frontmatterStrings(fields) {
		targets, _ := links(s)
		out = append(out, targets...)
	}
	return out
}

// LocalTarget returns the link name in vault that target names, or "" when
// target names another vault.
func LocalTarget(vault, target string) string {
	if name, p, ok := ParseRef(target); ok {
		if name != vault {
			return ""
		}
		target = p
	}
	return linkName(target)
}

// LinksTo reports whether a link to target, written in the vault called from,
// names the record linked as name in the vault called in: a link with no
// vault is to its own.
func LinksTo(from, in, name, target string) bool {
	if from == in {
		return LocalTarget(in, target) == name
	}
	other, p, ok := ParseRef(target)
	return ok && other == in && linkName(p) == name
}

// checkOther checks a link to target in the vault called name.
func (idx *linkIndex) checkOther(name, target string) string {
	if rule := idx.vault.Config.LinksOut; !rule.Allows(name) {
		if len(rule.vaults) == 0 {
			return fmt.Sprintf("links into the %s vault, but the %s vault links to nothing outside it; take the link out", name, idx.vault.Name())
		}
		return fmt.Sprintf("links into the %s vault, but the %s vault links only into %s; take the link out, or ask %s to add %s to `links_out`",
			name, idx.vault.Name(), strings.Join(rule.vaults, " and "), idx.vault.Config.Contact, name)
	}
	other := idx.other(name)
	if other == nil {
		return fmt.Sprintf("links into the %s vault, which this machine doesn't know; register it with wiz vaults -add", name)
	}
	if other.exists[target] {
		return ""
	}
	return fmt.Sprintf("links to `%s:%s`, which doesn't exist in the %s vault", name, target, name)
}

// other returns the index of the registered vault called name, built once,
// or nil if this machine doesn't know it.
func (idx *linkIndex) other(name string) *linkIndex {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	other, ok := idx.others[name]
	if !ok {
		other = idx.openOther(name)
		if idx.others == nil {
			idx.others = map[string]*linkIndex{}
		}
		idx.others[name] = other
	}
	return other
}

// openOther indexes the registered vault called name, or returns nil.
func (idx *linkIndex) openOther(name string) *linkIndex {
	reg, err := registry.Load()
	if err != nil {
		return nil
	}
	dir, ok := reg[name]
	if !ok {
		return nil
	}
	paths, err := files(dir)
	if err != nil {
		return nil
	}
	other := newLinkIndex(paths)
	other.root = dir
	return other
}
