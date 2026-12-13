package vault

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSplitFrontmatter(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, text, title, body, err string
	}{
		{"fields and body", "---\ntitle: A\n---\nbody\n", "A", "body\n", ""},
		{"Windows line endings", "---\r\ntitle: A\r\n---\r\nbody\r\n", "A", "body\n", ""},
		{"closed at the end", "---\ntitle: A\n---", "A", "", ""},
		{"empty", "---\n---\nbody\n", "", "body\n", ""},
		{"none", "# Heading\n", "Heading", "# Heading\n", ""},
		{"unclosed", "---\ntitle: A\n", "", "", "no closing ---"},
		{"bad YAML", "---\ntitle: [A\n---\n", "", "", "isn't valid YAML"},
	} {
		fm, body, err := splitFrontmatter([]byte(c.text))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: want an error mentioning %q, got %v", c.name, c.err, err)
			}
			continue
		}
		if err != nil || title(fm, body) != c.title || string(body) != c.body {
			t.Errorf("%s: got title %q, body %q, %v", c.name, title(fm, body), body, err)
		}
	}
}

// Dates come back as people wrote them, and times keep their time and zone.
func TestDatesKeepTheirForm(t *testing.T) {
	t.Parallel()
	fm, _, err := splitFrontmatter([]byte("---\nday: 2026-10-28\nutc: 2026-10-28T09:30:00Z\n" +
		"canberra: 2026-10-28T11:00:00+11:00\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"day":      "2026-10-28",
		"utc":      "2026-10-28T09:30:00Z",
		"canberra": "2026-10-28T11:00:00+11:00",
	} {
		if got := fmString(fm, key); got != want {
			t.Errorf("%s: got %q, want %q", key, got, want)
		}
	}
}

func TestSetListsSplitAtCommasOutsideQuotes(t *testing.T) {
	t.Parallel()
	for value, want := range map[string][]string{
		`[a, b]`:                                 {"a", "b"},
		`["Ben Swift, 2026-11-23"]`:              {"Ben Swift, 2026-11-23"},
		`["Ed forum, via lucy", "https://x/y"]`:  {"Ed forum, via lucy", "https://x/y"},
		`['it''s, quoted', b]`:                   {"it's, quoted", "b"},
		`["a \"b, c\" d", e]`:                    {`a "b, c" d`, "e"},
		`[Ben's, x]`:                             {"Ben's", "x"},
		`[[[people/ann-lee]], [[people/bo|Bo]]]`: {"[[people/ann-lee]]", "[[people/bo|Bo]]"},
	} {
		f, err := ParseSet("source=" + value)
		if err != nil {
			t.Errorf("%s: %v", value, err)
			continue
		}
		var got []string
		for _, n := range f.Value.Content {
			got = append(got, n.Value)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: got %q, want %q", value, got, want)
		}
	}
}

func FuzzFrontmatter(f *testing.F) {
	f.Add("2026-10-29T00:00:00+11:00", "A\r\nB")
	f.Add("a: b", "---\n")
	f.Fuzz(func(t *testing.T, title, body string) {
		quoted, err := json.Marshal(title)
		if err != nil {
			t.Fatal(err)
		}
		data := append([]byte("---\ntitle: "), quoted...)
		data = append(data, "\n---\n"+body...)
		fm, got, err := splitFrontmatter(data)
		if err != nil {
			return
		} // YAML rejects some Unicode control characters.
		if !bytes.Equal(got, bytes.ReplaceAll([]byte(body), []byte("\r\n"), []byte("\n"))) {
			t.Fatal("body changed")
		}
		if _, ok := fm["title"].(string); !ok {
			t.Fatal("quoted title lost its type")
		}
	})
}
