package vault

import (
	"fmt"
	"strings"
)

// Report renders problems as the Markdown of a vault's problems report: a
// record's frontmatter and a note on reading it, then the Listing.
func Report(root string, problems []Problem) string {
	return "---\ntitle: Problems\n---\n\n" +
		"Written by `wiz validate`; don't edit by hand. Each item names a file and what to change. A blank field means unknown, and is a problem only where the type requires the field.\n\n" +
		Listing(root, problems)
}

// Listing lists problems one to a line, linking each to its file where it
// exists, or says there are none.
func Listing(root string, problems []Problem) string {
	if len(problems) == 0 {
		return "No problems found.\n"
	}
	var b strings.Builder
	idx := map[string]bool{}
	if paths, err := files(root); err == nil {
		for _, p := range paths {
			idx[p] = true
		}
	}
	for _, p := range problems {
		name := "`" + p.Path + "`"
		if idx[p.Path] {
			name = "[[" + linkName(p.Path) + "]]"
		}
		fmt.Fprintf(&b, "- %s: %s\n", name, p.Message)
	}
	return b.String()
}
