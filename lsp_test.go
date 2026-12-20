package main

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/benswift/wiz-engine/internal/lsp"
)

// An lspClient drives wiz lsp through run, as an editor would.
type lspClient struct {
	t       *testing.T
	in      *io.PipeWriter
	out     *bufio.Reader
	nextID  int
	pending []map[string]any // notifications read while waiting for a reply
	done    chan error
}

// startLSP starts wiz lsp, offering the position encodings given.
func startLSP(t *testing.T, encodings ...string) *lspClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &lspClient{t: t, in: inW, out: bufio.NewReader(outR), done: make(chan error, 1)}
	go func() {
		err := run([]string{"lsp"}, inR, outW)
		_ = outW.CloseWithError(err)
		c.done <- err
	}()
	general := map[string]any{}
	if len(encodings) > 0 {
		general["positionEncodings"] = encodings
	}
	c.request("initialize", map[string]any{"processId": nil, "rootUri": nil, "capabilities": map[string]any{"general": general}})
	c.notify("initialized", map[string]any{})
	t.Cleanup(func() {
		c.request("shutdown", nil)
		c.notify("exit", nil)
		if err := <-c.done; err != nil {
			t.Errorf("wiz lsp: %v", err)
		}
	})
	return c
}

func (c *lspClient) send(msg map[string]any) {
	c.t.Helper()
	msg["jsonrpc"] = "2.0"
	body, err := json.Marshal(msg)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(body), body); err != nil {
		c.t.Fatal(err)
	}
}

func (c *lspClient) read() map[string]any {
	c.t.Helper()
	length := 0
	for {
		line, err := c.out.ReadString('\n')
		if err != nil {
			c.t.Fatalf("reading from wiz lsp: %v", err)
		}
		if line = strings.TrimSpace(line); line == "" {
			break
		}
		if v, ok := strings.CutPrefix(line, "Content-Length: "); ok {
			length, _ = strconv.Atoi(v)
		}
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(c.out, body); err != nil {
		c.t.Fatal(err)
	}
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		c.t.Fatal(err)
	}
	return msg
}

// call sends a request and returns its reply.
func (c *lspClient) call(method string, params any) map[string]any {
	c.t.Helper()
	c.nextID++
	c.send(map[string]any{"id": c.nextID, "method": method, "params": params})
	for {
		msg := c.read()
		if id, ok := msg["id"].(float64); ok && int(id) == c.nextID {
			return msg
		}
		c.pending = append(c.pending, msg)
	}
}

func (c *lspClient) request(method string, params any) any {
	c.t.Helper()
	msg := c.call(method, params)
	if msg["error"] != nil {
		c.t.Fatalf("%s: %v", method, msg["error"])
	}
	return msg["result"]
}

func (c *lspClient) notify(method string, params any) {
	c.t.Helper()
	c.send(map[string]any{"method": method, "params": params})
}

// diagnostics returns the next problems published for uri.
func (c *lspClient) diagnostics(uri string) []any {
	c.t.Helper()
	for {
		for i, msg := range c.pending {
			params, _ := msg["params"].(map[string]any)
			if msg["method"] == "textDocument/publishDiagnostics" && params["uri"] == uri {
				c.pending = slices.Delete(c.pending, i, i+1)
				return params["diagnostics"].([]any)
			}
		}
		c.pending = append(c.pending, c.read())
	}
}

// open opens a document holding text, which needn't be on disk.
func (c *lspClient) open(path, text string) string {
	uri := lsp.DocumentURI(path)
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": uri, "languageId": "markdown", "version": 1, "text": text}})
	return uri
}

func (c *lspClient) change(uri, text string) {
	c.notify("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": uri, "version": 2},
		"contentChanges": []any{map[string]any{"text": text}}})
}

func (c *lspClient) at(method, uri string, line, character int) any {
	c.t.Helper()
	return c.request(method, map[string]any{"textDocument": map[string]any{"uri": uri},
		"position": map[string]any{"line": line, "character": character}})
}

// starts lists each diagnostic's start as line:character.
func starts(diagnostics []any) []string {
	var out []string
	for _, d := range diagnostics {
		start := d.(map[string]any)["range"].(map[string]any)["start"].(map[string]any)
		out = append(out, fmt.Sprintf("%v:%v", start["line"], start["character"]))
	}
	slices.Sort(out)
	return out
}

func labels(result any) []string {
	items, _ := result.(map[string]any)["items"].([]any)
	var out []string
	for _, i := range items {
		out = append(out, i.(map[string]any)["label"].(string))
	}
	slices.Sort(out)
	return out
}

func hoverText(result any) string {
	if result == nil {
		return ""
	}
	return result.(map[string]any)["contents"].(map[string]any)["value"].(string)
}

const lspPlan = "---\ntitle: Plan\nstatus: maybe\nbogus: 1\n---\n\nAsk [[people/kit]] and Café [[people/nobody]].\n"

func TestLSPChecksTheTextAsTyped(t *testing.T) {
	lxRoot, _ := twoVaults(t, map[string]string{"people/kit.md": "---\ntitle: Kit Marlowe\n---\n"}, nil)
	c := startLSP(t)
	// Never saved, so only the editor holds it.
	uri := c.open(filepath.Join(lxRoot, "tasks", "2026-10-29-plan.md"), lspPlan)
	// status, bogus, and the broken link after "Café ", 28 UTF-16 units in.
	want := []string{"2:0", "3:0", "6:28"}
	if got := starts(c.diagnostics(uri)); !slices.Equal(got, want) {
		t.Errorf("problems at %v, want %v", got, want)
	}
	c.change(uri, strings.Replace(lspPlan, "maybe", "open", 1))
	if got := starts(c.diagnostics(uri)); !slices.Equal(got, []string{"3:0", "6:28"}) {
		t.Errorf("after fixing status, problems at %v", got)
	}
}

func TestLSPCountsBytesWhenTheEditorDoes(t *testing.T) {
	lxRoot, _ := twoVaults(t, nil, nil)
	c := startLSP(t, "utf-8", "utf-16")
	uri := c.open(filepath.Join(lxRoot, "tasks", "2026-10-29-plan.md"), lspPlan)
	if got := starts(c.diagnostics(uri)); !slices.Contains(got, "6:29") {
		t.Errorf("problems at %v, want the link at byte 29", got)
	}
}

func TestLSPCompletes(t *testing.T) {
	lxRoot, _ := twoVaults(t, map[string]string{"people/kit.md": "---\ntitle: Kit Marlowe\n---\n"},
		map[string]string{"notes/2026-10-01-idea.md": "---\ntitle: A bright idea\n---\n"})
	c := startLSP(t)
	uri := c.open(filepath.Join(lxRoot, "tasks", "2026-10-29-plan.md"), lspPlan+"See [[mar\nAnd [[notes:bright\n")
	c.diagnostics(uri)

	if got := labels(c.at("textDocument/completion", uri, 2, len("status: ma"))); !slices.Equal(got, []string{"blocked", "cancelled", "done", "open"}) {
		t.Errorf("status values: %v", got)
	}
	fields := labels(c.at("textDocument/completion", uri, 3, 0))
	if !slices.Contains(fields, "due_date") || slices.Contains(fields, "title") {
		t.Errorf("fields offered: %v", fields)
	}
	link := c.at("textDocument/completion", uri, 7, len("See [[mar"))
	items := link.(map[string]any)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["textEdit"].(map[string]any)["newText"] != "people/kit]]" {
		t.Errorf("link by title: %v", items)
	}
	if got := labels(c.at("textDocument/completion", uri, 8, len("And [[notes:bright"))); !slices.Equal(got, []string{"notes/2026-10-01-idea"}) {
		t.Errorf("link into another vault: %v", got)
	}
	writeFile(t, filepath.Join(lxRoot, "people", "mary.md"), "---\ntitle: Mary\n---\n")
	c.notify("workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": lsp.DocumentURI(filepath.Join(lxRoot, "people", "mary.md")), "type": 1}}})
	c.diagnostics(uri)
	if got := labels(c.at("textDocument/completion", uri, 7, len("See [[mar"))); !slices.Contains(got, "people/mary") {
		t.Errorf("after external edit: %v", got)
	}

}

func TestLSPFollowsAndDescribes(t *testing.T) {
	lxRoot, _ := twoVaults(t, map[string]string{
		"people/kit.md": "---\ntitle: Kit Marlowe\ngiven_name: Kit\nemail: kit@example.org\n---\n\n# Kit Marlowe\n\nWrites plays,\nmostly at night.\n\nMore.\n",
	}, nil)
	c := startLSP(t)
	uri := c.open(filepath.Join(lxRoot, "tasks", "2026-10-29-plan.md"), lspPlan)
	c.diagnostics(uri)
	loc, _ := c.at("textDocument/definition", uri, 6, len("Ask [[")).(map[string]any)
	if loc["uri"] != lsp.DocumentURI(filepath.Join(lxRoot, "people", "kit.md")) {
		t.Errorf("definition: %v", loc)
	}
	if got := hoverText(c.at("textDocument/hover", uri, 6, len("Ask [["))); got != "**Kit Marlowe** (person)\n\n- email: kit@example.org\n- given_name: Kit\n\nWrites plays, mostly at night." {
		t.Errorf("hover on a link: %q", got)
	}
	if got := hoverText(c.at("textDocument/hover", uri, 2, 1)); !strings.Contains(got, "open|blocked|done|cancelled, required") {
		t.Errorf("hover on a field: %q", got)
	}
}

func TestLSPListsTheRecordsLinkingToOne(t *testing.T) {
	lxRoot, notesRoot := twoVaults(t, map[string]string{
		"people/kit.md":               "---\ntitle: Kit Marlowe\ngiven_name: Kit\n---\n",
		"tasks/2026-10-01-ask-kit.md": "---\ntitle: Ask Kit\nstatus: open\nagent: '[[people/kit]]'\n---\n",
	}, map[string]string{"notes/2026-10-02-kit.md": "---\ntitle: On Kit\nabout: ['[[lx:people/kit]]']\n---\n"})
	c := startLSP(t)
	kit := c.open(filepath.Join(lxRoot, "people", "kit.md"), "---\ntitle: Kit Marlowe\ngiven_name: Kit\n---\n")
	c.diagnostics(kit)
	plan := c.open(filepath.Join(lxRoot, "tasks", "2026-10-29-plan.md"), lspPlan)
	c.diagnostics(plan)
	// Its own vault's, then another's.
	want := []string{
		lsp.DocumentURI(filepath.Join(lxRoot, "tasks", "2026-10-01-ask-kit.md")) + " 3:8",
		lsp.DocumentURI(filepath.Join(notesRoot, "notes", "2026-10-02-kit.md")) + " 2:9",
	}
	for name, got := range map[string]any{
		"in the record itself": c.at("textDocument/references", kit, 0, 0),
		"on a link to it":      c.at("textDocument/references", plan, 6, len("Ask [[")),
	} {
		var found []string
		for _, l := range got.([]any) {
			loc := l.(map[string]any)
			start := loc["range"].(map[string]any)["start"].(map[string]any)
			found = append(found, fmt.Sprintf("%v %v:%v", loc["uri"], start["line"], start["character"]))
		}
		if !slices.Equal(found, want) {
			t.Errorf("references %s: %v, want %v", name, found, want)
		}
	}
	if got := c.at("textDocument/references", plan, 6, len("Ask [[people/kit]] and Café [[")); got != nil {
		t.Errorf("references of a broken link: %v", got)
	}
}

func TestLSPLeavesOtherFilesAlone(t *testing.T) {
	twoVaults(t, nil, nil)
	c := startLSP(t)
	uri := c.open(filepath.Join(t.TempDir(), "loose.md"), "---\ntitle: x\n---\n")
	if got := c.at("textDocument/completion", uri, 1, 0); got != nil {
		t.Errorf("completion outside a vault: %v", got)
	}
	reply := c.call("textDocument/formatting", map[string]any{"textDocument": map[string]any{"uri": uri}})
	if e, _ := reply["error"].(map[string]any); e["code"] != float64(-32601) {
		t.Errorf("an unhandled request should be refused as unknown: %v", reply)
	}
}
