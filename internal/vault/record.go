package vault

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// splitFrontmatter separates YAML frontmatter from the body. A file with no
// frontmatter has a nil map.
func splitFrontmatter(data []byte) (fm map[string]any, body []byte, err error) {
	if bytes.Contains(data, []byte("\r\n")) {
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	}
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		return nil, data, nil
	}
	end := bytes.Index(rest, []byte("\n---\n"))
	switch {
	case bytes.HasPrefix(rest, []byte("---\n")):
		return map[string]any{}, rest[4:], nil
	case end >= 0:
		body = rest[end+5:]
	case bytes.HasSuffix(rest, []byte("\n---")):
		end = len(rest) - 4
	default:
		return nil, nil, errors.New("the frontmatter has no closing --- line")
	}
	fm = map[string]any{}
	var doc yaml.Node
	if err := yaml.Unmarshal(rest[:end], &doc); err != nil {
		return nil, nil, fmt.Errorf("the frontmatter isn't valid YAML: %w", err)
	}
	// Decoding directly into a map turns dates and midnight timestamps into
	// indistinguishable time.Time values.
	keepDates(&doc)
	if err := doc.Decode(&fm); err != nil {
		return nil, nil, fmt.Errorf("the frontmatter isn't valid YAML: %w", err)
	}
	return fm, body, nil
}

func keepDates(n *yaml.Node) {
	if n.Tag == "!!timestamp" {
		n.Tag = "!!str"
	}
	for _, child := range n.Content {
		keepDates(child)
	}
}

// present drops empty fields, since a blank field means unknown, and converts
// YAML values to their JSON equivalents for schema validation.
func present(fm map[string]any) (any, error) {
	data, err := json.Marshal(jsonValue(fm))
	if err != nil {
		return nil, err
	}
	var v any
	return v, json.Unmarshal(data, &v)
}

// jsonValue drops blank fields at every depth.
func jsonValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		// A blank field means unknown, at any depth.
		out := make(map[string]any, len(v))
		for k, e := range v {
			if e != nil {
				out[k] = jsonValue(e)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = jsonValue(e)
		}
		return out
	default:
		return v
	}
}

// title returns the record's title: the frontmatter title, else a leading
// "# " heading.
func title(fm map[string]any, body []byte) string {
	if t, ok := fm["title"].(string); ok && t != "" {
		return t
	}
	for line := range bytes.Lines(body) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if heading, ok := bytes.CutPrefix(line, []byte("# ")); ok {
			return string(heading)
		}
		break
	}
	return ""
}

// fmString returns a frontmatter field as text, dates as YYYY-MM-DD.
func fmString(fm map[string]any, key string) string {
	switch v := jsonValue(fm[key]).(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	default:
		return fmt.Sprint(v)
	}
}

// fmStrings returns a frontmatter field that may be one value or a list.
func fmStrings(v any) []string {
	var out []string
	for _, s := range frontmatterStrings(jsonValue(v)) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
