package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/benswift/wiz-engine/internal/search"
	"github.com/benswift/wiz-engine/internal/vault"
)

// A found record, as search -json prints it.
type found struct {
	Vault string  `json:"vault"`
	Path  string  `json:"path"`
	Type  string  `json:"type"`
	Title string  `json:"title"`
	Score float64 `json:"score"`
}

func searchCmd(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	all := fs.Bool("all", false, "every registered vault")
	like := fs.String("like", "", "rank records by how alike they are to this one, given as [vault:]path")
	where := fs.String("where", "", "only the records matching this CEL expression, as wiz query takes")
	limit := fs.Int("n", 20, "at most this many records from each vault; 0 for every match")
	asJSON := fs.Bool("json", false, "print the records, with their scores, as JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	var vs []*vault.Vault
	var likeVault *vault.Vault
	var likePath string
	if *like != "" {
		if likeVault, likePath, err = existingRef(*like); err != nil {
			return err
		}
	}
	if likeVault != nil && !*all && (len(rest) == 0 || !isVaultName(rest[0])) {
		vs = []*vault.Vault{likeVault}
	} else if vs, rest, err = selectVaults(rest, *all); err != nil {
		return err
	}
	words := strings.Join(rest, " ")
	switch {
	case likeVault == nil && len(search.Terms(words)) == 0:
		return errors.New("search: give some words, or -like a record")
	case likeVault != nil && len(rest) > 0:
		return errors.New("search: give words or -like, not both")
	}

	// Each vault is ranked on its own: pooled, a large vault would take
	// every place, and a term common in one would count as rare in another.
	// Each file is read again as it's indexed, so the vaults' text isn't all
	// in memory at once, unless -where asks about bodies.
	withBody := strings.Contains(*where, "body")
	type group struct {
		v       *vault.Vault
		records []vault.Record
		ix      *search.Index
		titles  *search.Index
		hits    []found
	}
	groups := make([]*group, len(vs))
	var pooled []vault.Record
	for i, v := range vs {
		rs, err := v.Records(withBody)
		if err != nil {
			return err
		}
		groups[i] = &group{v: v, records: rs}
		pooled = append(pooled, rs...)
	}
	keep := func(vault.Record) bool { return true }
	if *where != "" {
		matched, err := vault.Match(pooled, *where, now())
		if err != nil {
			return err
		}
		in := map[string]bool{}
		for _, r := range matched {
			in[r.Vault+":"+r.Path] = true
		}
		keep = func(r vault.Record) bool { return in[r.Vault+":"+r.Path] }
	}

	// -like takes the record's distinctive terms within its own vault, read
	// for them when it isn't searched.
	from, source := (*group)(nil), -1
	if likeVault != nil {
		for _, g := range groups {
			if g.v.Name() == likeVault.Name() {
				from = g
			}
		}
		if from == nil {
			rs, err := likeVault.Records(false)
			if err != nil {
				return err
			}
			from = &group{v: likeVault, records: rs}
		}
		source = slices.IndexFunc(from.records, func(r vault.Record) bool { return r.Path == likePath })
		if source < 0 {
			// A record that isn't one of its vault's (unreadable, say)
			// still gives its terms.
			r, err := likeVault.Get(likePath)
			if err != nil {
				return err
			}
			r.Body = ""
			from.records = append(from.records, r)
			source = len(from.records) - 1
		}
	}
	index := func(g *group) error {
		errs := make([]error, len(g.records))
		g.ix = search.New(len(g.records), func(i int) string {
			r := g.records[i]
			g.records[i].Body = ""
			// The title counts twice, as the file holds it too, and the
			// frontmatter is indexed whole: its keys, in most records,
			// weigh next to nothing.
			data, err := os.ReadFile(g.v.Abs(r.Path))
			errs[i] = err
			return r.Title + "\n" + string(data)
		})
		g.titles = search.New(len(g.records), func(i int) string { return g.records[i].Title })
		return errors.Join(errs...)
	}
	// -like scores each record as a share of the record's own score, so a
	// copy is near 1 whichever record it copies.
	var keys map[string]float64
	scale := 1.0
	if from != nil {
		if err := index(from); err != nil {
			return err
		}
		keys = from.ix.Keys(source)
		if self := from.ix.Self(source); self > 0 {
			scale = 1 / self
		}
	}
	for _, g := range groups {
		if g.ix == nil {
			if err := index(g); err != nil {
				return err
			}
		}
		var hits []search.Hit
		switch {
		case g == from:
			hits = g.ix.Rank(keys, source)
		case from != nil:
			hits = g.ix.Rank(keys, -1)
		default:
			hits = g.ix.Titled(g.titles, words)
		}
		for _, h := range hits {
			if r := g.records[h.Doc]; keep(r) {
				g.hits = append(g.hits, found{r.Vault, r.Path, r.Type, r.Title, math.Round(h.Score*scale*1000) / 1000})
			}
		}
	}

	// Each vault is ranked on its own, and scores in one say nothing of
	// another's, so each gives its own best: a large vault can't crowd out a
	// small one, and none is left out for coming later.
	out := []found{}
	var none []string
	for _, g := range groups {
		shown := len(g.hits)
		if *limit > 0 {
			shown = min(shown, *limit)
		}
		out = append(out, g.hits[:shown]...)
		if len(g.hits) == 0 {
			none = append(none, g.v.Name())
		}
	}
	if *asJSON {
		return writeJSON(stdout, out)
	}
	var b strings.Builder
	for _, f := range out {
		name := f.Path
		if len(vs) > 1 {
			name = f.Vault + ":" + f.Path
		}
		fmt.Fprintf(&b, "%s\t%s\n", name, f.Title)
	}
	if len(vs) > 1 && len(none) > 0 {
		fmt.Fprintf(&b, "nothing matched in %s\n", strings.Join(none, ", "))
	}
	_, err = io.WriteString(stdout, b.String())
	return err
}
