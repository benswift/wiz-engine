// Package lsp serves editor requests for wiz vaults over stdio.
package lsp

import (
	"bufio"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/benswift/wiz-engine/internal/registry"
	"github.com/benswift/wiz-engine/internal/vault"
)

// Serve handles one editor session.
func Serve(stdin io.Reader, stdout io.Writer, version string, now func() time.Time) error {
	s := &lspServer{version: version, now: now, in: bufio.NewReader(stdin), out: stdout, docs: map[string]string{}, vaults: map[string]*editedVault{}}
	return s.serve()
}

// lspMaxLinks caps the records a link completion offers; the editor asks
// again as more of the name is typed.
const lspMaxLinks = 200

var (
	lspLink     = regexp.MustCompile(`\[\[([^\[\]]+)\]\]`)
	lspOpenLink = regexp.MustCompile(`\[\[(?:([a-z0-9-]+):)?([^\]|#]*)$`)
	lspKey      = regexp.MustCompile(`^([A-Za-z_][\w-]*):\s*(.*)$`)
	lspListItem = regexp.MustCompile(`^\s+-\s*(.*)$`)
	lspBareKey  = regexp.MustCompile(`^[\w-]*$`)
	lspYAMLLine = regexp.MustCompile(`yaml: line (\d+)`)
	lspWords    = regexp.MustCompile(`[^\pL\pN]+`)
)

// errNoMethod answers a request the server doesn't handle.
var errNoMethod = errors.New("wiz lsp doesn't handle this request")

type lspServer struct {
	version string
	now     func() time.Time
	in      *bufio.Reader
	out     io.Writer
	utf8    bool              // positions count bytes, not UTF-16 units
	docs    map[string]string // open documents' text, by URI
	vaults  map[string]*editedVault
}

// An editedVault is a vault open in the editor, with what checking and
// completing need read once.
type editedVault struct {
	v       *vault.Vault
	paths   []string
	records map[string]vault.Record // by path, read when first needed
}

type lspMessage struct {
	ID     jsontext.Value `json:"id,omitempty"`
	Method string         `json:"method,omitempty"`
	Params jsontext.Value `json:"params,omitempty"`
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lspDocID struct {
	URI string `json:"uri"`
}

type lspPositionParams struct {
	TextDocument lspDocID    `json:"textDocument"`
	Position     lspPosition `json:"position"`
}

type lspTextEdit struct {
	Range   lspRange `json:"range"`
	NewText string   `json:"newText"`
}

type lspCompletion struct {
	Label         string       `json:"label"`
	Kind          int          `json:"kind,omitzero"`
	Detail        string       `json:"detail,omitempty"`
	Documentation string       `json:"documentation,omitempty"`
	SortText      string       `json:"sortText,omitempty"`
	FilterText    string       `json:"filterText,omitempty"`
	InsertText    string       `json:"insertText,omitempty"`
	TextEdit      *lspTextEdit `json:"textEdit,omitempty"`
}

// The kinds of completion item, as the protocol numbers them.
const (
	lspField      = 5
	lspReference  = 18
	lspEnumMember = 20
)

func (s *lspServer) serve() error {
	for {
		m, err := s.read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.Method == "exit" {
			return nil
		}
		if m.Method == "" {
			continue // a reply to a request this server never makes
		}
		result, err := s.handle(m)
		if len(m.ID) == 0 {
			if err != nil {
				err = s.send(map[string]any{"jsonrpc": "2.0", "method": "window/showMessage",
					"params": map[string]any{"type": 1, "message": "wiz: " + err.Error()}})
			}
			if err != nil {
				return err
			}
			continue
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result}
		if err != nil {
			code := -32603
			if errors.Is(err, errNoMethod) {
				code = -32601
			}
			delete(reply, "result")
			reply["error"] = map[string]any{"code": code, "message": err.Error()}
		}
		if err := s.send(reply); err != nil {
			return err
		}
	}
}

// read reads one message: headers, a blank line, then Content-Length bytes.
func (s *lspServer) read() (*lspMessage, error) {
	length := -1
	for {
		line, err := s.in.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && line == "" && length < 0 {
				return nil, io.EOF
			}
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, _ := strings.Cut(line, ":")
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			if length, err = strconv.Atoi(strings.TrimSpace(value)); err != nil {
				return nil, fmt.Errorf("lsp: bad Content-Length %q", value)
			}
		}
	}
	if length < 0 {
		return nil, errors.New("lsp: a message had no Content-Length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(s.in, body); err != nil {
		return nil, err
	}
	var m lspMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("lsp: %w", err)
	}
	return &m, nil
}

func (s *lspServer) send(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return err
}

func (s *lspServer) handle(m *lspMessage) (any, error) {
	switch m.Method {
	case "initialize":
		var p struct {
			Capabilities struct {
				General struct {
					PositionEncodings []string `json:"positionEncodings"`
				} `json:"general"`
			} `json:"capabilities"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		s.utf8 = slices.Contains(p.Capabilities.General.PositionEncodings, "utf-8")
		encoding := "utf-16"
		if s.utf8 {
			encoding = "utf-8"
		}
		return map[string]any{
			"capabilities": map[string]any{
				"positionEncoding":   encoding,
				"textDocumentSync":   map[string]any{"openClose": true, "change": 1, "save": true},
				"completionProvider": map[string]any{"triggerCharacters": []string{"[", ":", " ", "-"}},
				"hoverProvider":      true,
				"definitionProvider": true,
				"referencesProvider": true,
			},
			"serverInfo": map[string]any{"name": "wiz", "version": s.version},
		}, nil
	case "shutdown":
		return nil, nil
	case "textDocument/didOpen":
		var p struct {
			TextDocument struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"textDocument"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		s.docs[p.TextDocument.URI] = p.TextDocument.Text
		return nil, s.publish(p.TextDocument.URI)
	case "textDocument/didChange":
		var p struct {
			TextDocument   lspDocID `json:"textDocument"`
			ContentChanges []struct {
				Text string `json:"text"`
			} `json:"contentChanges"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if n := len(p.ContentChanges); n > 0 {
			s.docs[p.TextDocument.URI] = p.ContentChanges[n-1].Text
		}
		return nil, s.publish(p.TextDocument.URI)
	case "workspace/didChangeWatchedFiles":
		// A sync or another editor may have changed types or link targets.
		clear(s.vaults)
		for _, uri := range slices.Sorted(maps.Keys(s.docs)) {
			if err := s.publish(uri); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case "textDocument/didSave":
		var p struct {
			TextDocument lspDocID `json:"textDocument"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		return nil, s.saved(p.TextDocument.URI)
	case "textDocument/didClose":
		var p struct {
			TextDocument lspDocID `json:"textDocument"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		delete(s.docs, p.TextDocument.URI)
		return nil, s.diagnose(p.TextDocument.URI, []map[string]any{})
	case "textDocument/completion", "textDocument/hover", "textDocument/definition", "textDocument/references":
		var p lspPositionParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		ev, rel, err := s.vaultOf(p.TextDocument.URI)
		if err != nil || ev == nil {
			return nil, err
		}
		at := s.at(p.TextDocument.URI, p.Position)
		switch m.Method {
		case "textDocument/completion":
			return s.complete(ev, rel, at)
		case "textDocument/hover":
			return s.hover(ev, rel, at)
		case "textDocument/references":
			return s.references(ev, rel, at)
		default:
			return s.definition(ev, at)
		}
	}
	if len(m.ID) > 0 {
		return nil, fmt.Errorf("%w: %s", errNoMethod, m.Method)
	}
	return nil, nil
}

// docPath is the file an editor's URI names, or "" for anything but a file.
func docPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':' {
		p = p[1:] // /C:/Users/... is C:/Users/...
	}
	return filepath.FromSlash(p)
}

// DocumentURI is the URI of the file at the absolute path p.
func DocumentURI(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// vaultOf returns the vault holding the document at uri and the document's
// path in it, or nil when it is in none.
func (s *lspServer) vaultOf(uri string) (*editedVault, string, error) {
	p := docPath(uri)
	if p == "" {
		return nil, "", nil
	}
	root, err := vault.Find(filepath.Dir(p))
	if err != nil {
		return nil, "", nil //nolint:nilerr // a file outside every vault gets nothing
	}
	ev, err := s.vaultAt(root)
	if err != nil {
		return nil, "", err
	}
	rel, err := ev.v.Rel(p)
	return ev, rel, err
}

// vaultAt opens the vault at root, once.
func (s *lspServer) vaultAt(root string) (*editedVault, error) {
	if ev, ok := s.vaults[root]; ok {
		return ev, nil
	}
	v, err := vault.Open(root)
	if err != nil {
		return nil, err
	}
	paths, err := v.Paths()
	if err != nil {
		return nil, err
	}
	ev := &editedVault{v: v, paths: paths}
	s.vaults[root] = ev
	return ev, nil
}

// named opens the registered vault called name, or returns nil.
func (s *lspServer) named(name string) (*editedVault, error) {
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	if dir, ok := reg[name]; ok {
		return s.vaultAt(dir)
	}
	return nil, nil
}

// recordsOf reads the vault's records, once.
func (ev *editedVault) recordsOf() (map[string]vault.Record, error) {
	if ev.records == nil {
		rs, err := ev.v.Records(false)
		if err != nil {
			return nil, err
		}
		ev.records = map[string]vault.Record{}
		for _, r := range rs {
			ev.records[r.Path] = r
		}
	}
	return ev.records, nil
}

// saved reopens the vault holding uri, whose types, files or records the
// save may have changed, and checks every open document in it again.
func (s *lspServer) saved(uri string) error {
	p := docPath(uri)
	if p == "" {
		return nil
	}
	root, err := vault.Find(filepath.Dir(p))
	if err != nil {
		return nil //nolint:nilerr // a file outside every vault gets nothing
	}
	delete(s.vaults, root)
	for _, other := range slices.Sorted(maps.Keys(s.docs)) {
		if q := docPath(other); q != "" && strings.HasPrefix(q, root+string(filepath.Separator)) {
			if err := s.publish(other); err != nil {
				return err
			}
		}
	}
	return nil
}

// publish checks the open document at uri and sends its problems.
func (s *lspServer) publish(uri string) error {
	ev, rel, err := s.vaultOf(uri)
	if err != nil || ev == nil {
		return err
	}
	text := s.docs[uri]
	problems, err := ev.v.CheckText(ev.paths, rel, []byte(text), s.now())
	if err != nil {
		return err
	}
	lines := strings.Split(text, "\n")
	keys := frontmatterKeys(lines)
	diagnostics := []map[string]any{}
	for _, p := range problems {
		if p.Path != rel {
			continue
		}
		line, start, end := locate(lines, keys, p)
		diagnostics = append(diagnostics, map[string]any{
			"range":    s.span(lines, line, start, end),
			"severity": 1,
			"source":   "wiz",
			"message":  p.Message,
		})
	}
	return s.diagnose(uri, diagnostics)
}

func (s *lspServer) diagnose(uri string, diagnostics []map[string]any) error {
	return s.send(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics",
		"params": map[string]any{"uri": uri, "diagnostics": diagnostics}})
}

// frontmatterEnd is the line of the closing ---, or 0 with no frontmatter.
func frontmatterEnd(lines []string) int {
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r") != "---" {
		return 0
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], "\r") == "---" {
			return i
		}
	}
	return 0
}

// frontmatterKeys maps each top-level frontmatter field to its line.
func frontmatterKeys(lines []string) map[string]int {
	keys := map[string]int{}
	for i := 1; i < frontmatterEnd(lines); i++ {
		if m := lspKey.FindStringSubmatch(lines[i]); m != nil {
			keys[m[1]] = i
		}
	}
	return keys
}

// locate puts a problem on the field or link it is about, the line a YAML
// error names, or else the first line: its line and byte columns.
func locate(lines []string, keys map[string]int, p vault.Problem) (line, start, end int) {
	whole := func(i int) (int, int, int) { return i, 0, len(strings.TrimRight(lines[i], "\r")) }
	if p.Field != "" {
		if i, ok := keys[p.Field]; ok {
			return i, 0, len(p.Field)
		}
		return whole(0)
	}
	if p.Link != "" {
		for i, l := range lines {
			for _, m := range lspLink.FindAllStringSubmatchIndex(l, -1) {
				if linkTarget(l[m[2]:m[3]]) == p.Link {
					return i, m[0], m[1]
				}
			}
		}
	}
	if m := lspYAMLLine.FindStringSubmatch(p.Message); m != nil {
		if n, _ := strconv.Atoi(m[1]); n > 0 && n < frontmatterEnd(lines) {
			return whole(n)
		}
	}
	return whole(0)
}

// linkTarget is the target of a link's inner text, as validation reads it.
func linkTarget(inner string) string {
	target, _, _ := strings.Cut(inner, "|")
	target = strings.TrimSuffix(target, `\`)
	target, _, _ = strings.Cut(target, "#")
	return strings.TrimSpace(target)
}

// A cursor is a position in an open document, in bytes.
type cursor struct {
	lines []string
	line  int
	col   int
}

func (c cursor) before() string { return c.lines[c.line][:c.col] }

// at converts an editor's position to a cursor.
func (s *lspServer) at(uri string, pos lspPosition) cursor {
	lines := strings.Split(s.docs[uri], "\n")
	line := min(max(pos.Line, 0), len(lines)-1)
	text := lines[line]
	if s.utf8 {
		return cursor{lines, line, min(max(pos.Character, 0), len(text))}
	}
	units, col := 0, 0
	for col < len(text) && units < pos.Character {
		r, size := utf8.DecodeRuneInString(text[col:])
		units += utf16.RuneLen(r)
		col += size
	}
	return cursor{lines, line, col}
}

// span converts a line and byte columns to the editor's range.
func (s *lspServer) span(lines []string, line, start, end int) lspRange {
	unit := func(col int) int {
		if s.utf8 {
			return col
		}
		return len(utf16.Encode([]rune(lines[line][:col])))
	}
	return lspRange{lspPosition{line, unit(start)}, lspPosition{line, unit(end)}}
}

func (s *lspServer) complete(ev *editedVault, rel string, c cursor) (any, error) {
	before := c.before()
	if m := lspOpenLink.FindStringSubmatch(before); m != nil {
		return s.completeLink(ev, c, m[1], m[2])
	}
	end := frontmatterEnd(c.lines)
	fields := ev.v.Fields(rel)
	if fields == nil || c.line == 0 || c.line >= end {
		return nil, nil
	}
	items := []lspCompletion{}
	if lspBareKey.MatchString(before) {
		keys := frontmatterKeys(c.lines)
		for _, f := range fields {
			if _, ok := keys[f.Name]; ok {
				continue
			}
			order := "1"
			if f.Required {
				order = "0"
			}
			items = append(items, lspCompletion{Label: f.Name, Kind: lspField, Detail: fieldDetail(f),
				Documentation: f.Description, InsertText: f.Name + ": ", SortText: order + f.Name})
		}
		return map[string]any{"isIncomplete": false, "items": items}, nil
	}
	var name, partial string
	if m := lspKey.FindStringSubmatch(before); m != nil {
		name, partial = m[1], m[2]
	} else if m := lspListItem.FindStringSubmatch(before); m != nil {
		name, partial = keyAbove(c.lines, c.line), m[1]
	}
	i := slices.IndexFunc(fields, func(f vault.FieldSummary) bool { return f.Name == name })
	if i < 0 {
		return nil, nil
	}
	r := s.span(c.lines, c.line, c.col-len(partial), c.col)
	for _, o := range s.valueOptions(fields[i].Kind) {
		items = append(items, lspCompletion{Label: o, Kind: lspEnumMember, TextEdit: &lspTextEdit{r, o}})
	}
	return map[string]any{"isIncomplete": false, "items": items}, nil
}

func fieldDetail(f vault.FieldSummary) string {
	kind := f.Kind
	if kind == "" {
		kind = "text"
	}
	if f.Required {
		kind += ", required"
	}
	return kind
}

// keyAbove is the field a list item on line belongs to.
func keyAbove(lines []string, line int) string {
	for i := line; i > 0; i-- {
		if m := lspKey.FindStringSubmatch(lines[i]); m != nil {
			return m[1]
		}
	}
	return ""
}

// valueOptions are the values to offer for a field of the kind.
func (s *lspServer) valueOptions(kind string) []string {
	kind = strings.TrimSuffix(strings.TrimPrefix(kind, "["), "]")
	switch {
	case strings.Contains(kind, "|"):
		return strings.Split(kind, "|")
	case kind == "boolean":
		return []string{"true", "false"}
	case strings.HasPrefix(kind, "date"):
		return []string{s.now().Format(time.DateOnly)}
	}
	return nil
}

// completeLink offers the records whose path or title holds every word of
// partial, in the vault called name or else ev's.
func (s *lspServer) completeLink(ev *editedVault, c cursor, name, partial string) (any, error) {
	if name != "" && name != ev.v.Name() {
		other, err := s.named(name)
		if err != nil || other == nil {
			return nil, err
		}
		ev = other
	}
	records, err := ev.recordsOf()
	if err != nil {
		return nil, err
	}
	words := lspWords.Split(strings.ToLower(partial), -1)
	r := s.span(c.lines, c.line, c.col-len(partial), c.col)
	closing := "]]"
	if strings.HasPrefix(c.lines[c.line][c.col:], "]]") {
		closing = ""
	}
	// Records whose title holds every word come first, as the likeliest
	// meant, then shorter paths.
	type hit struct {
		path    string
		inTitle bool
	}
	var hits []hit
	for p, rec := range records {
		title := strings.ToLower(rec.Title)
		hay := strings.ToLower(p) + " " + title
		if all(words, func(w string) bool { return strings.Contains(hay, w) }) {
			hits = append(hits, hit{p, all(words, func(w string) bool { return strings.Contains(title, w) })})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		if a.inTitle != b.inTitle {
			return cmp.Compare(boolRank(b.inTitle), boolRank(a.inTitle))
		}
		return cmp.Or(cmp.Compare(len(a.path), len(b.path)), cmp.Compare(a.path, b.path))
	})
	items := []lspCompletion{}
	for i, h := range hits[:min(len(hits), lspMaxLinks)] {
		rec := records[h.path]
		target := strings.TrimSuffix(h.path, ".md")
		items = append(items, lspCompletion{Label: target, Kind: lspReference,
			Detail: rec.Title + " (" + rec.Type + ")", FilterText: target + " " + rec.Title,
			SortText: fmt.Sprintf("%04d", i), TextEdit: &lspTextEdit{r, target + closing}})
	}
	return map[string]any{"isIncomplete": true, "items": items}, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func all(words []string, ok func(string) bool) bool {
	for _, w := range words {
		if w != "" && !ok(w) {
			return false
		}
	}
	return true
}

// linkAt resolves the link under the cursor to the vault and path of the
// record it names; ok is false when there is no link there or it names
// nothing.
func (s *lspServer) linkAt(ev *editedVault, c cursor) (*editedVault, string, bool, error) {
	line := c.lines[c.line]
	for _, m := range lspLink.FindAllStringSubmatchIndex(line, -1) {
		if c.col < m[0] || c.col >= m[1] {
			continue
		}
		target := linkTarget(line[m[2]:m[3]])
		if name, p, ok := vault.ParseRef(target); ok && name != ev.v.Name() {
			other, err := s.named(name)
			if err != nil || other == nil {
				return nil, "", false, err
			}
			ev, target = other, p
		} else if ok {
			target = p
		}
		p, err := ev.v.Resolve(target)
		if err != nil {
			return ev, target, false, nil //nolint:nilerr // a broken link goes nowhere
		}
		return ev, p, true, nil
	}
	return nil, "", false, nil
}

func (s *lspServer) definition(ev *editedVault, c cursor) (any, error) {
	target, p, ok, err := s.linkAt(ev, c)
	if !ok {
		return nil, err
	}
	return map[string]any{"uri": DocumentURI(target.v.Abs(p)), "range": lspRange{}}, nil
}

// references lists the records linking to the record the link at the cursor
// names, or to the open record when the cursor is on no link, each at its
// first link there. They are the records wiz show lists as linking to it,
// those in other vaults among them.
func (s *lspServer) references(ev *editedVault, rel string, c cursor) (any, error) {
	target, p, ok, err := s.linkAt(ev, c)
	if err != nil {
		return nil, err
	}
	if target == nil {
		target, p = ev, rel
	} else if !ok {
		return nil, nil
	}
	linkers, err := target.v.Backlinks(p)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, r := range linkers {
		holder := target
		if r.Vault != target.v.Name() {
			if holder, err = s.named(r.Vault); err != nil || holder == nil {
				return nil, err
			}
		}
		file := holder.v.Abs(r.Path)
		text, open := s.docs[DocumentURI(file)]
		if !open {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			text = string(data)
		}
		out = append(out, map[string]any{"uri": DocumentURI(file), "range": s.linkTo(r.Vault, target.v.Name(), strings.TrimSuffix(p, ".md"), text)})
	}
	return out, nil
}

// linkTo is where text, a record in the vault called from, first links to the
// record named name in the vault called in, or the start of the text when it
// has no such link.
func (s *lspServer) linkTo(from, in, name, text string) lspRange {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		for _, m := range lspLink.FindAllStringSubmatchIndex(line, -1) {
			if vault.LinksTo(from, in, name, linkTarget(line[m[2]:m[3]])) {
				return s.span(lines, i, m[0], m[1])
			}
		}
	}
	return lspRange{}
}

// The most a hover shows of one field's value and of the body's opening.
const (
	lspMaxValue   = 100
	lspMaxOpening = 300
)

// describe is a record in brief, for the hover on a link to it: its title
// and type, its fields by name, and how its body opens.
func describe(r vault.Record) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** (%s)\n", r.Title, r.Type)
	for _, name := range slices.Sorted(maps.Keys(r.Fields)) {
		if v := fieldValue(r.Fields[name]); name != "title" && v != "" {
			fmt.Fprintf(&b, "\n- %s: %s", name, cut(v, lspMaxValue))
		}
	}
	for para := range strings.SplitSeq(strings.ReplaceAll(r.Body, "\r\n", "\n"), "\n\n") {
		if para = strings.TrimSpace(para); para != "" && !strings.HasPrefix(para, "#") {
			fmt.Fprintf(&b, "\n\n%s", cut(strings.Join(strings.Fields(para), " "), lspMaxOpening))
			break
		}
	}
	return b.String()
}

// fieldValue is a field's value on one line, a list's items after one
// another.
func fieldValue(v any) string {
	switch v := v.(type) {
	case []any:
		items := make([]string, len(v))
		for i, e := range v {
			items[i] = fieldValue(e)
		}
		return strings.Join(items, ", ")
	case map[string]any:
		items := make([]string, 0, len(v))
		for _, k := range slices.Sorted(maps.Keys(v)) {
			items = append(items, k+": "+fieldValue(v[k]))
		}
		return strings.Join(items, ", ")
	}
	return strings.Join(strings.Fields(fmt.Sprint(v)), " ")
}

// cut shortens s to at most n characters, marking what it dropped.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

func (s *lspServer) hover(ev *editedVault, rel string, c cursor) (any, error) {
	markdown := func(text string) any {
		return map[string]any{"contents": map[string]any{"kind": "markdown", "value": text}}
	}
	target, p, ok, err := s.linkAt(ev, c)
	if err != nil {
		return nil, err
	}
	if target != nil {
		if !ok {
			return markdown("no such record; fix the link or create it"), nil
		}
		records, err := target.recordsOf()
		if err != nil {
			return nil, err
		}
		if r, ok := records[p]; ok {
			if full, err := target.v.Get(p); err == nil {
				r = full
			}
			return markdown(describe(r)), nil
		}
		return markdown("`" + p + "`"), nil
	}
	if c.line == 0 || c.line >= frontmatterEnd(c.lines) {
		return nil, nil
	}
	m := lspKey.FindStringSubmatch(c.lines[c.line])
	if m == nil {
		return nil, nil
	}
	fields := ev.v.Fields(rel)
	i := slices.IndexFunc(fields, func(f vault.FieldSummary) bool { return f.Name == m[1] })
	if i < 0 {
		return nil, nil
	}
	f := fields[i]
	return markdown(strings.TrimSpace(fmt.Sprintf("`%s`: %s\n\n%s", f.Name, fieldDetail(f), f.Description))), nil
}
