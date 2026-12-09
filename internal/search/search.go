// Package search ranks texts against a query by BM25, and finds the texts
// most like a given one by querying with its most distinctive terms. It is
// pure Go and deterministic: the same texts give the same ranking on every
// machine.
package search

import (
	"bytes"
	"cmp"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// BM25's usual parameters: how quickly repeats of a term stop adding to a
// score, and how much a long text is discounted.
const (
	k1 = 1.2
	b  = 0.75
)

// keyTerms is how many of a text's terms stand for it when finding texts
// like it, as in Lucene's MoreLikeThis.
const keyTerms = 25

// maxTermLen drops longer runs of letters and digits, which are hashes,
// encoded data and the like rather than words.
const maxTermLen = 32

// An Index holds the term counts of a set of texts. Each term has a number,
// and each text its terms' counts in order of number: a fraction of the
// memory of a map per text.
type Index struct {
	docs   [][]count
	lens   []int
	terms  []string // by number
	nums   map[string]int32
	df     []int // by number: how many texts hold the term
	avgLen float64
}

type count struct{ term, n int32 }

// A Hit is a text's position in the texts given to New, and its score.
type Hit struct {
	Doc   int
	Score float64
}

// New indexes n texts, tokenising them across the machine's cores. text
// gives the ith, so a caller can let each go once it is indexed.
func New(n int, text func(i int) string) *Index {
	ix := &Index{docs: make([][]count, n), lens: make([]int, n), nums: map[string]int32{}}
	var mu sync.Mutex
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), n) {
		wg.Go(func() {
			tf := map[string]*int32{}
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				eachTerm(text(i), func(t []byte) {
					// Looking up a converted key doesn't copy it, and
					// counting through a pointer hashes the term once, so
					// only a term's first appearance allocates.
					if c := tf[string(t)]; c != nil {
						*c++
					} else {
						c := int32(1)
						tf[string(t)] = &c
					}
					ix.lens[i]++
				})
				doc := make([]count, 0, len(tf))
				mu.Lock()
				for t, c := range tf {
					num, ok := ix.nums[t]
					if !ok {
						num = int32(len(ix.terms))
						ix.nums[t] = num
						ix.terms = append(ix.terms, t)
						ix.df = append(ix.df, 0)
					}
					ix.df[num]++
					doc = append(doc, count{num, *c})
				}
				mu.Unlock()
				slices.SortFunc(doc, func(x, y count) int { return cmp.Compare(x.term, y.term) })
				ix.docs[i] = doc
				clear(tf)
			}
		})
	}
	wg.Wait()
	total := 0
	for _, l := range ix.lens {
		total += l
	}
	if n > 0 {
		ix.avgLen = float64(total) / float64(n)
	}
	return ix
}

// Terms splits text into the terms it is indexed and queried by: runs of
// letters and digits, lower-cased, without accents, and with plurals
// reduced to their singular.
func Terms(text string) []string {
	var out []string
	eachTerm(text, func(t []byte) { out = append(out, string(t)) })
	return out
}

// eachTerm calls f on each of text's terms, in a buffer it reuses.
func eachTerm(text string, f func([]byte)) {
	var word, folded []byte
	ascii := true
	flush := func() {
		w := word
		if !ascii {
			// Decompose, then drop the accents and lower-case what's left.
			folded = folded[:0]
			for _, r := range norm.NFKD.String(string(word)) {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					folded = utf8.AppendRune(folded, unicode.ToLower(r))
				}
			}
			w = folded
		}
		if n := utf8.RuneCount(w); n > 1 && n <= maxTermLen {
			f(singular(w))
		}
		word, ascii = word[:0], true
	}
	for _, r := range text {
		switch {
		case r < utf8.RuneSelf && ('a' <= r && r <= 'z' || '0' <= r && r <= '9'):
			word = append(word, byte(r))
		case 'A' <= r && r <= 'Z':
			word = append(word, byte(r+'a'-'A'))
		case r >= utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)):
			word = utf8.AppendRune(word, r)
			ascii = false
		default:
			flush()
		}
	}
	flush()
}

// singular is Harman's S-stemmer: the lightest English stemmer, which only
// conflates plurals with their singulars. It may change w in place.
func singular(w []byte) []byte {
	ends := func(s string) bool { return bytes.HasSuffix(w, []byte(s)) }
	switch {
	case len(w) > 4 && ends("ies") && !ends("eies") && !ends("aies"):
		return append(w[:len(w)-3], 'y')
	case len(w) > 3 && ends("es") && !ends("aes") && !ends("ees") && !ends("oes"):
		return w[:len(w)-1]
	case len(w) > 3 && ends("s") && !ends("us") && !ends("ss"):
		return w[:len(w)-1]
	}
	return w
}

// idf is how much a term found in df of the texts counts, as Lucene weighs
// it: never negative, however common the term.
func (ix *Index) idf(df int) float64 {
	n := float64(len(ix.docs))
	return math.Log(1 + (n-float64(df)+0.5)/(float64(df)+0.5))
}

// Search ranks the texts by BM25 against query, best first, leaving out
// those that share no term with it.
func (ix *Index) Search(query string) []Hit {
	weights := map[string]float64{}
	for _, t := range Terms(query) {
		weights[t]++
	}
	return ix.Rank(weights, -1)
}

// Titled ranks the texts as Search does, adding to each the score of its
// title, at the same position in titles, when the title holds every term of
// the query: a text named by the words then comes before longer ones that
// only repeat them, as a record full of a person's name comes before theirs.
func (ix *Index) Titled(titles *Index, query string) []Hit {
	scores := map[int]float64{}
	for _, h := range ix.Search(query) {
		scores[h.Doc] = h.Score
	}
	terms := Terms(query)
	for _, h := range titles.Search(query) {
		if titles.holdsAll(h.Doc, terms) {
			scores[h.Doc] += h.Score
		}
	}
	hits := make([]Hit, 0, len(scores))
	for d, s := range scores {
		hits = append(hits, Hit{d, s})
	}
	sortHits(hits)
	return hits
}

// holdsAll reports whether text doc holds every one of terms.
func (ix *Index) holdsAll(doc int, terms []string) bool {
	for _, t := range terms {
		num, ok := ix.nums[t]
		if !ok {
			return false
		}
		if _, found := slices.BinarySearchFunc(ix.docs[doc], num, func(c count, t int32) int { return cmp.Compare(c.term, t) }); !found {
			return false
		}
	}
	return true
}

// Like ranks the other texts by how alike they are to text doc: by BM25
// against its most distinctive terms, each weighted by how distinctive it
// is.
func (ix *Index) Like(doc int) []Hit {
	return ix.Rank(ix.Keys(doc), doc)
}

// Keys are the most distinctive terms of text doc, each weighted by how
// distinctive it is among the texts, the most distinctive at 1: a query
// that finds the texts like it, here or, with Rank, in another index.
func (ix *Index) Keys(doc int) map[string]float64 {
	type term struct {
		t string
		w float64
	}
	var terms []term
	for _, c := range ix.docs[doc] {
		// A term in no other text can't make another text like this one,
		// and one in most texts can't tell them apart.
		if df := ix.df[c.term]; df > 1 && 2*df <= len(ix.docs) {
			terms = append(terms, term{ix.terms[c.term], float64(c.n) * ix.idf(df)})
		}
	}
	slices.SortFunc(terms, func(x, y term) int { return cmp.Or(cmp.Compare(y.w, x.w), strings.Compare(x.t, y.t)) })
	terms = terms[:min(keyTerms, len(terms))]
	weights := map[string]float64{}
	for _, k := range terms {
		weights[k.t] = k.w / terms[0].w
	}
	return weights
}

// Self is text doc's own score against its keys, Like's query: the most a
// text like it can score, near which a copy of it scores.
func (ix *Index) Self(doc int) float64 {
	for _, h := range ix.Rank(ix.Keys(doc), -1) {
		if h.Doc == doc {
			return h.Score
		}
	}
	return 0
}

// Rank scores every text but skip (-1 for none) against the weighted query
// terms, best first, leaving out those that share no term with them.
func (ix *Index) Rank(weights map[string]float64, skip int) []Hit {
	type query struct {
		term   int32
		weight float64 // with the term's idf
	}
	var terms []string
	for t := range weights {
		if _, ok := ix.nums[t]; ok {
			terms = append(terms, t)
		}
	}
	// Summing in a fixed order makes the scores the same on every run.
	slices.Sort(terms)
	qs := make([]query, len(terms))
	for i, t := range terms {
		num := ix.nums[t]
		qs[i] = query{num, weights[t] * ix.idf(ix.df[num])}
	}
	var hits []Hit
	for d, doc := range ix.docs {
		if d == skip {
			continue
		}
		score := 0.0
		lenNorm := k1 * (1 - b + b*float64(ix.lens[d])/ix.avgLen)
		for _, q := range qs {
			if j, ok := slices.BinarySearchFunc(doc, q.term, func(c count, t int32) int { return cmp.Compare(c.term, t) }); ok {
				n := float64(doc[j].n)
				score += q.weight * n * (k1 + 1) / (n + lenNorm)
			}
		}
		if score > 0 {
			hits = append(hits, Hit{d, score})
		}
	}
	sortHits(hits)
	return hits
}

// sortHits puts hits best first, and ties in the texts' order.
func sortHits(hits []Hit) {
	slices.SortFunc(hits, func(x, y Hit) int { return cmp.Or(cmp.Compare(y.Score, x.Score), cmp.Compare(x.Doc, y.Doc)) })
}
