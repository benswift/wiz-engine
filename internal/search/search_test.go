package search

import (
	"slices"
	"testing"
)

func TestTerms(t *testing.T) {
	got := Terms("Ben's Cafés: STUDIES, bus & COMP4020 [[people/zoë-ng]] a aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	want := []string{"ben", "cafe", "study", "bus", "comp4020", "people", "zoe", "ng"}
	if !slices.Equal(got, want) {
		t.Errorf("Terms:\n got %q\nwant %q", got, want)
	}
}

func TestRankingIsTheSameEveryTime(t *testing.T) {
	texts := []string{"alpha beta", "beta gamma", "alpha alpha", "gamma delta", "beta beta alpha"}
	first := New(len(texts), func(i int) string { return texts[i] }).Search("alpha beta")
	for range 20 {
		if again := New(len(texts), func(i int) string { return texts[i] }).Search("alpha beta"); !slices.Equal(again, first) {
			t.Fatalf("rankings differ:\n%v\n%v", first, again)
		}
	}
}
