package vault

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// A Move takes the file at From to To, in the same vault or another.
type Move struct {
	From, To Ref
}

func (m Move) String() string { return m.From.String() + " to " + m.To.String() }

// linkRef is a link's target: a vault and a link name in it.
type linkRef struct{ vault, name string }

// render writes ref as a link target from a file in the vault called from.
func (r linkRef) render(from string) string {
	if r.vault == from {
		return r.name
	}
	return r.vault + ":" + r.name
}

// linkTarget matches a wiki-link's target, up to its alias (`|`, or `\|`
// in a Markdown table), heading or end.
var linkTarget = regexp.MustCompile(`\[\[([^\[\]|#\\]+)`)

// MoveFiles makes moves and repairs every link to the moved files, and every
// link a moved file makes, across vaults, which must be every vault the
// moves could touch. A file that ends up linking into a vault its own vault's
// links_out doesn't allow refuses the whole move, so nothing is moved
// until the links are dealt with. Each vault gets one commit, where it commits
// on write. It also returns the text in any vault that still names a moved
// file's old location, which a person has to change: a move rewrites links
// and nothing else.
func MoveFiles(moves []Move, message string, vaults []*Vault) ([]*Write, []Mention, error) {
	var named []**Vault
	for i := range moves {
		named = append(named, &moves[i].From.Vault, &moves[i].To.Vault)
	}
	vaults, byName, err := oneOfEach("moved", vaults, named...)
	if err != nil {
		return nil, nil, err
	}
	unlock, err := lockAll(vaults)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()

	plan, err := planMoves(moves, byName)
	if err != nil {
		return nil, nil, err
	}
	// Rewrite links in memory first, so a refusal leaves every vault as it was.
	edits, err := plan.relinkAll(vaults)
	if err != nil {
		return nil, nil, err
	}
	// What the move will write, so a vault that couldn't commit it refuses
	// before any vault is touched.
	writing := map[*Vault][]string{}
	for _, m := range plan.moves {
		writing[m.From.Vault] = append(writing[m.From.Vault], m.From.Path)
		writing[m.To.Vault] = append(writing[m.To.Vault], m.To.Path)
	}
	for _, e := range edits {
		writing[e.v] = append(writing[e.v], e.p)
	}
	for _, v := range vaults {
		if err := v.mayCommit(writing[v]); err != nil {
			return nil, nil, err
		}
	}
	touched, err := plan.apply(edits)
	if err != nil {
		return nil, nil, err
	}

	if message == "" {
		message = defaultMoveMessage(moves)
	}
	var writes []*Write
	for _, v := range vaults {
		if len(touched[v]) == 0 {
			continue
		}
		w, err := v.commitWrite(slices.Compact(touched[v]), message)
		if err != nil {
			return nil, nil, err
		}
		writes = append(writes, w)
	}
	mentions, err := staleMentions(moves, vaults)
	if err != nil {
		return nil, nil, err
	}
	return writes, mentions, nil
}

// oneOfEach gives vaults each once, and points each of named at the one it
// names, adding any vaults lacks. One vault opened twice, even by two paths to
// its folder, is one vault. Two folders holding vaults of one name are two
// clones of it, and wiz can't tell which one's links to follow; done says what
// that refuses, such as "moved".
func oneOfEach(done string, vaults []*Vault, named ...**Vault) ([]*Vault, map[string]*Vault, error) {
	byName := map[string]*Vault{}
	var all []*Vault
	same := func(v *Vault) (*Vault, error) {
		o, ok := byName[v.Name()]
		if !ok {
			byName[v.Name()] = v
			all = append(all, v)
			return v, nil
		}
		if o.Root == v.Root || sameDir(o.Root, v.Root) {
			return o, nil
		}
		return nil, fmt.Errorf("nothing was %s, because both %s and %s hold the %s vault, and wiz follows links into it from every vault; run it in the clone that wiz vaults lists", done, o.Root, v.Root, v.Name())
	}
	for _, v := range vaults {
		if _, err := same(v); err != nil {
			return nil, nil, err
		}
	}
	for _, n := range named {
		var err error
		if *n, err = same(*n); err != nil {
			return nil, nil, err
		}
	}
	return all, byName, nil
}

// A movePlan is a set of moves found to be possible, and what repairing the
// links to them needs.
type movePlan struct {
	moves  []Move
	byName map[string]*Vault
	// moved is where each moved file's link name goes; movedFrom is the move
	// of each moved file, by its path.
	moved     map[linkRef]linkRef
	movedFrom map[linkRef]Move
}

// planMoves checks that each move has a file to take and somewhere free, and
// allowed, to put it.
func planMoves(moves []Move, byName map[string]*Vault) (*movePlan, error) {
	plan := &movePlan{moves: moves, byName: byName, moved: map[linkRef]linkRef{}, movedFrom: map[linkRef]Move{}}
	dest := map[linkRef]bool{}
	for _, m := range moves {
		from, to := linkRef{m.From.Vault.Name(), m.From.Path}, linkRef{m.To.Vault.Name(), m.To.Path}
		for _, end := range []linkRef{from, to} {
			if !within(end.name) {
				return nil, fmt.Errorf("%s:%s is outside the %s vault; a move stays within vaults", end.vault, end.name, end.vault)
			}
		}
		if _, err := os.Stat(m.From.Vault.Abs(m.From.Path)); err != nil {
			return nil, fmt.Errorf("%s:%s: %w", from.vault, from.name, err)
		}
		if _, dup := plan.moved[linkRef{from.vault, linkName(m.From.Path)}]; dup {
			return nil, fmt.Errorf("%s:%s is moved twice", from.vault, from.name)
		}
		if dest[to] {
			return nil, fmt.Errorf("two files would move to %s:%s", to.vault, to.name)
		}
		if _, err := os.Stat(m.To.Vault.Abs(m.To.Path)); err == nil {
			return nil, fmt.Errorf("%s:%s already exists", to.vault, to.name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if _, isAsset := m.To.Vault.asset(m.To.Path); m.From.Vault != m.To.Vault && path.Ext(m.To.Path) == ".md" && m.To.Vault.typeFor(m.To.Path) == nil && !isAsset {
			return nil, fmt.Errorf("no type in the %s vault claims %s; move it into one of its record folders", to.vault, m.To.Path)
		}
		plan.moved[linkRef{from.vault, linkName(m.From.Path)}] = linkRef{to.vault, linkName(m.To.Path)}
		plan.movedFrom[from] = m
		dest[to] = true
	}
	return plan, nil
}

// An edit is a file whose links a move rewrites: what it held, and what it
// holds afterwards. A moved file's edit names where it was.
type edit struct {
	v         *Vault
	p         string
	was, data []byte
}

// relinkAll rewrites, in memory, the links in every Markdown file of vaults,
// refusing if any would then break its vault's links_out.
func (plan *movePlan) relinkAll(vaults []*Vault) ([]edit, error) {
	type relinked struct {
		e      *edit
		breaks []string
	}
	var edits []edit
	var broken []string
	for _, v := range vaults {
		paths, err := files(v.Root)
		if err != nil {
			return nil, err
		}
		paths = slices.DeleteFunc(paths, func(p string) bool { return path.Ext(p) != ".md" })
		results, err := parallel(paths, func(p string) (relinked, error) {
			e, breaks, err := plan.relink(v, p)
			return relinked{e, breaks}, err
		})
		if err != nil {
			return nil, err
		}
		for _, r := range results {
			if r.e != nil {
				edits = append(edits, *r.e)
			}
			broken = append(broken, r.breaks...)
		}
	}
	if len(broken) > 0 {
		slices.Sort(broken)
		return nil, fmt.Errorf("nothing was moved, because these links would break their vault's `links_out`:\n- %s\nMove the linking records too, take the links out, or move the file somewhere they may link to",
			strings.Join(slices.Compact(broken), "\n- "))
	}
	return edits, nil
}

// relink rewrites the links in the file at p in v, returning its edit, if
// any, and the links it would break.
func (plan *movePlan) relink(v *Vault, p string) (*edit, []string, error) {
	m, isMoved := plan.movedFrom[linkRef{v.Name(), p}]
	data, err := os.ReadFile(v.Abs(p))
	if err != nil {
		return nil, nil, err
	}
	if !isMoved && !bytes.Contains(data, []byte("[[")) {
		return nil, nil, nil
	}
	home, where := v, p // where the file ends up
	if isMoved {
		home, where = m.To.Vault, m.To.Path
	}
	text := string(data)
	// Whether a link is in code matters only for one the move changes, so
	// most files never need to know.
	var code func(int) bool
	var breaks []string
	var b strings.Builder
	last := 0
	for _, loc := range linkTarget.FindAllStringIndex(text, -1) {
		b.WriteString(text[last:loc[0]])
		link := text[loc[0]:loc[1]]
		out, breaking := plan.relinkOne(link, v, home, where)
		if out != link || breaking != "" {
			if code == nil {
				code = inCode(text)
			}
			if code(loc[0]) {
				out, breaking = link, ""
			}
		}
		b.WriteString(out)
		if breaking != "" {
			breaks = append(breaks, breaking)
		}
		last = loc[1]
	}
	b.WriteString(text[last:])
	if out := b.String(); isMoved || out != text {
		return &edit{v, p, data, []byte(out)}, breaks, nil
	}
	return nil, breaks, nil
}

// relinkOne gives a link ("[[" and its target) in a file of v as it reads
// after the moves, when the file is at where in home, and why that would
// break home's links_out, if it would.
func (plan *movePlan) relinkOne(link string, v, home *Vault, where string) (string, string) {
	// A file changing vaults makes all its links anew; one renamed in its
	// vault only follows the files that move.
	crossing := home != v
	target := strings.TrimSpace(link[2:])
	ref := linkRef{v.Name(), target}
	if name, p, ok := ParseRef(target); ok && plan.byName[name] != nil {
		ref = linkRef{name, p}
	}
	was := ref
	ref.name = linkName(ref.name)
	if to, ok := plan.moved[ref]; ok {
		ref = to
	} else if !crossing {
		return link, ""
	} else {
		ref = was
	}
	if ref.vault != home.Name() && !home.Config.LinksOut.Allows(ref.vault) {
		// A link that already broke its vault's rule is left for validation
		// to report; the move only refuses to make one.
		if !crossing && was.vault != v.Name() && !v.Config.LinksOut.Allows(was.vault) {
			return link, ""
		}
		return "[[" + ref.render(home.Name()), fmt.Sprintf("%s:%s would link to %s:%s, but %s", home.Name(), where, ref.vault, ref.name, linksOutRule(home))
	}
	return "[[" + ref.render(home.Name()), ""
}

// apply moves the files and writes the edits, returning the paths it changed
// in each vault. If a step fails it undoes those before it, so the vaults are
// left as they were.
func (plan *movePlan) apply(edits []edit) (touched map[*Vault][]string, err error) {
	var undo []func() error
	defer func() {
		if err == nil {
			return
		}
		var failed []error
		for _, u := range slices.Backward(undo) {
			if uerr := u(); uerr != nil {
				failed = append(failed, uerr)
			}
		}
		if len(failed) == 0 {
			err = fmt.Errorf("nothing was moved: %w", err)
			return
		}
		err = fmt.Errorf("the move failed partway, and undoing it failed too, so check each vault with git status: %w", errors.Join(append([]error{err}, failed...)...))
	}()

	touched = map[*Vault][]string{}
	for _, m := range plan.moves {
		touched[m.From.Vault] = append(touched[m.From.Vault], m.From.Path)
		touched[m.To.Vault] = append(touched[m.To.Vault], m.To.Path)
		undoDirs, err := makeDirs(filepath.Dir(m.To.Vault.Abs(m.To.Path)))
		undo = append(undo, undoDirs)
		if err != nil {
			return nil, err
		}
		undoMove, err := moveFile(m)
		if err != nil {
			return nil, err
		}
		undo = append(undo, undoMove)
	}
	for _, e := range edits {
		v, p := e.v, e.p
		if m, ok := plan.movedFrom[linkRef{v.Name(), p}]; ok {
			v, p = m.To.Vault, m.To.Path
		} else {
			touched[v] = append(touched[v], p)
		}
		if err := writeFile(v.Abs(p), e.data); err != nil {
			return nil, err
		}
		undo = append(undo, func() error { return writeFile(v.Abs(p), e.was) })
	}
	return touched, nil
}

// moveFile makes one move, returning how to undo it. A move within a vault
// keeps its Git history; one between vaults is a copy.
func moveFile(m Move) (undo func() error, err error) {
	from, to := m.From.Vault.Abs(m.From.Path), m.To.Vault.Abs(m.To.Path)
	if m.To.Vault != m.From.Vault {
		data, err := os.ReadFile(from)
		if err != nil {
			return nil, err
		}
		if err := writeFile(to, data); err != nil {
			return nil, err
		}
		if err := os.Remove(from); err != nil {
			return nil, errors.Join(err, os.Remove(to))
		}
		return func() error { return errors.Join(writeFile(from, data), os.Remove(to)) }, nil
	}
	root := m.From.Vault.Root
	if _, err := git(root, "ls-files", "--error-unmatch", "--", m.From.Path); err == nil {
		if _, err := git(root, "mv", "--", m.From.Path, m.To.Path); err != nil {
			return nil, err
		}
		return func() error {
			_, err := git(root, "mv", "--", m.To.Path, m.From.Path)
			return err
		}, nil
	}
	if err := os.Rename(from, to); err != nil {
		return nil, err
	}
	return func() error { return os.Rename(to, from) }, nil
}

// makeDirs makes the folder dir and any above it that are missing, returning
// how to remove those it made, where they are still empty.
func makeDirs(dir string) (undo func() error, err error) {
	var made []string // deepest first
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil || filepath.Dir(d) == d {
			break
		}
		made = append(made, d)
	}
	undo = func() error {
		for _, d := range made {
			_ = os.Remove(d) // one that now holds something stays
		}
		return nil
	}
	return undo, os.MkdirAll(dir, 0o755)
}

// linksOutRule says, for a message, which vaults v may link into.
func linksOutRule(v *Vault) string {
	if len(v.Config.LinksOut.vaults) == 0 {
		return fmt.Sprintf("the %s vault links to nothing outside it", v.Name())
	}
	return fmt.Sprintf("the %s vault links only into %s", v.Name(), strings.Join(v.Config.LinksOut.vaults, " and "))
}

func defaultMoveMessage(moves []Move) string {
	if len(moves) == 1 {
		m := moves[0]
		if m.From.Vault == m.To.Vault {
			return fmt.Sprintf("%s: rename %s to %s", path.Dir(m.To.Path), path.Base(m.From.Path), path.Base(m.To.Path))
		}
		return "move " + m.String()
	}
	pairs := map[string]int{}
	for _, m := range moves {
		pairs[m.From.Vault.Name()+" to "+m.To.Vault.Name()]++
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(pairs)) {
		parts = append(parts, fmt.Sprintf("%d from %s", pairs[k], k))
	}
	return "move " + strings.Join(parts, ", ")
}

// sameDir reports whether a and b are one folder, however each is reached.
func sameDir(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}
