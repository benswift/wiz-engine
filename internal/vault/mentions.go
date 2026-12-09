package vault

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Mention is a line of text, in any file of a vault, that still names a moved
// file's old location: a move repairs links, but leaves prose, code and
// scripts for a person to change.
type Mention struct {
	Vault string `json:"vault"`
	Path  string `json:"path"`
	Line  int    `json:"line"`
	Moved string `json:"moved"` // the old location, as vault:path
	Text  string `json:"text"`
}

// mentionLimit is the largest file searched for mentions; anything bigger is
// data, not something a person wrote.
const mentionLimit = 2 << 20

// needle is one way text can name a moved file's old location.
type needle struct {
	text  string
	moved string
	// bare is a path relative to its vault, which also appears inside wiki-links
	// and vault:path refs to other files, so it counts only standing alone.
	bare bool
}

// staleMentions finds the text in vaults that still names where moves took
// files from: a vault:path ref in any vault, an absolute or home-relative path
// in any vault, and a bare relative path in the file's old vault.
func staleMentions(moves []Move, vaults []*Vault) ([]Mention, error) {
	home, _ := os.UserHomeDir()
	everywhere := []needle{}
	inVault := map[*Vault][]needle{}
	for _, m := range moves {
		v, from := m.From.Vault, m.From.Path
		moved := m.From.String()
		forms := []string{from}
		if path.Ext(from) == ".md" {
			forms = append(forms, linkName(from))
		}
		roots := []string{filepath.ToSlash(v.Root)}
		if home != "" {
			if rel, ok := strings.CutPrefix(roots[0], filepath.ToSlash(home)+"/"); ok {
				roots = append(roots, "~/"+rel)
			}
		}
		for _, f := range forms {
			everywhere = append(everywhere, needle{text: Ref{v, f}.String(), moved: moved})
			inVault[v] = append(inVault[v], needle{text: f, moved: moved, bare: true})
		}
		for _, r := range roots {
			everywhere = append(everywhere, needle{text: r + "/" + from, moved: moved})
		}
	}

	var out []Mention
	for _, v := range vaults {
		needles := append(slices.Clone(everywhere), inVault[v]...)
		paths, err := files(v.Root)
		if err != nil {
			return nil, err
		}
		found, err := parallel(paths, func(p string) ([]Mention, error) {
			info, err := os.Lstat(v.Abs(p))
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() || info.Size() > mentionLimit {
				return nil, nil
			}
			data, err := os.ReadFile(v.Abs(p))
			if err != nil {
				return nil, err
			}
			if !isText(data) {
				return nil, nil
			}
			return mentionsIn(v.Name(), p, string(data), needles), nil
		})
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			out = append(out, f...)
		}
	}
	slices.SortStableFunc(out, func(a, b Mention) int {
		return strings.Compare(a.Vault+"\x00"+a.Path, b.Vault+"\x00"+b.Path)
	})
	return out, nil
}

// mentionsIn lists the lines of text that name a needle, once per line and
// old location.
func mentionsIn(vault, p, text string, needles []needle) []Mention {
	var out []Mention
	type key struct {
		moved string
		line  int
	}
	seen := map[key]bool{}
	for _, n := range needles {
		for at := 0; ; {
			i := strings.Index(text[at:], n.text)
			if i < 0 {
				break
			}
			start, end := at+i, at+i+len(n.text)
			at = end
			if !standsAlone(text, start, end, n.bare) {
				continue
			}
			line := strings.Count(text[:start], "\n") + 1
			if seen[key{n.moved, line}] {
				continue
			}
			seen[key{n.moved, line}] = true
			lineStart := strings.LastIndexByte(text[:start], '\n') + 1
			lineEnd := len(text)
			if j := strings.IndexByte(text[start:], '\n'); j >= 0 {
				lineEnd = start + j
			}
			out = append(out, Mention{Vault: vault, Path: p, Line: line, Moved: n.moved, Text: clip(strings.TrimSpace(text[lineStart:lineEnd]), 160)})
		}
	}
	slices.SortFunc(out, func(a, b Mention) int { return a.Line - b.Line })
	return out
}

// standsAlone says whether text[start:end] is a whole path, not part of a
// longer one. A bare path also mustn't follow a vault name or open a link.
func standsAlone(text string, start, end int, bare bool) bool {
	pathChar := func(c byte) bool {
		return c == '_' || c == '-' || c == '/' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	if start > 0 {
		c := text[start-1]
		if pathChar(c) || bare && (c == ':' || c == '[') {
			return false
		}
	}
	// A following "." may start an extension (people/ann.md for people/ann),
	// but not continue the name.
	if end < len(text) {
		c := text[end]
		if c != '.' && pathChar(c) {
			return false
		}
		if c == '.' && end+1 < len(text) && pathChar(text[end+1]) && !strings.HasPrefix(text[end:], ".md") {
			return false
		}
	}
	return true
}

// clip shortens s to n runes.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
