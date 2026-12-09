package vault

import (
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
)

// RemoveFiles deletes files, refusing before it deletes any while a file in
// vaults, which must be every vault that could link to them, still links to
// one: by its path, by its name alone, or from another vault. Each vault gets
// one commit, where it commits on write.
func RemoveFiles(removals []Ref, message string, vaults []*Vault) ([]*Write, error) {
	var named []**Vault
	for i := range removals {
		named = append(named, &removals[i].Vault)
	}
	vaults, byName, err := oneOfEach("removed", vaults, named...)
	if err != nil {
		return nil, err
	}
	seen := map[Ref]bool{}
	removals = slices.DeleteFunc(slices.Clone(removals), func(r Ref) bool {
		dup := seen[r]
		seen[r] = true
		return dup
	})
	unlock, err := lockAll(vaults)
	if err != nil {
		return nil, err
	}
	defer unlock()

	gone := map[linkRef]bool{} // vault and link name of each file to remove
	for _, r := range removals {
		if !within(r.Path) {
			return nil, fmt.Errorf("nothing was removed, because %s is outside the %s vault", r, r.Vault.Name())
		}
		info, err := os.Stat(r.Vault.Abs(r.Path))
		if err != nil {
			return nil, fmt.Errorf("nothing was removed, because %s doesn't exist", r)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("nothing was removed, because %s is a folder; name the files in it", r)
		}
		gone[linkRef{r.Vault.Name(), linkName(r.Path)}] = true
	}
	linkers, err := linksTo(gone, vaults, byName)
	if err != nil {
		return nil, err
	}
	if len(linkers) > 0 {
		return nil, fmt.Errorf("nothing was removed, because these still link to it:\n- %s\nTake the links out, or remove the linking files too",
			strings.Join(linkers, "\n- "))
	}

	removing := map[*Vault][]string{}
	for _, r := range removals {
		removing[r.Vault] = append(removing[r.Vault], r.Path)
	}
	for _, v := range vaults {
		if err := v.mayCommit(removing[v]); err != nil {
			return nil, err
		}
	}
	touched, err := deleteAll(removals)
	if err != nil {
		return nil, err
	}
	var writes []*Write
	for _, v := range vaults {
		paths := touched[v]
		if len(paths) == 0 {
			continue
		}
		msg := message
		if msg == "" {
			msg = defaultRemoveMessage(paths)
		}
		w, err := v.commitWrite(paths, msg)
		if err != nil {
			return nil, err
		}
		writes = append(writes, w)
	}
	return writes, nil
}

// linksTo lists, as "vault:path links to [[target]]", every link in vaults to
// a file in gone from a file not in gone. A bare name links to a file of that
// name in its own vault, as validation reads it.
func linksTo(gone map[linkRef]bool, vaults []*Vault, byName map[string]*Vault) ([]string, error) {
	goneBase := map[linkRef]bool{}
	for g := range gone {
		goneBase[linkRef{g.vault, path.Base(g.name)}] = true
	}
	var out []string
	for _, v := range vaults {
		paths, err := files(v.Root)
		if err != nil {
			return nil, err
		}
		paths = slices.DeleteFunc(paths, func(p string) bool {
			return path.Ext(p) != ".md" || gone[linkRef{v.Name(), linkName(p)}]
		})
		found, err := parallel(paths, func(p string) ([]string, error) {
			data, err := os.ReadFile(v.Abs(p))
			if err != nil {
				return nil, err
			}
			targets, _ := links(string(data))
			var hits []string
			for _, target := range targets {
				ref := linkRef{v.Name(), target}
				if name, p, ok := ParseRef(target); ok && byName[name] != nil {
					ref = linkRef{name, p}
				}
				ref.name = linkName(ref.name)
				if gone[ref] || !strings.Contains(ref.name, "/") && goneBase[ref] {
					hits = append(hits, fmt.Sprintf("%s:%s links to [[%s]]", v.Name(), p, target))
				}
			}
			return hits, nil
		})
		if err != nil {
			return nil, err
		}
		for _, hits := range found {
			out = append(out, hits...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// deleteAll deletes the files, returning the paths it deleted in each vault.
// If one fails it puts back those before it, so the vaults are left as they
// were.
func deleteAll(removals []Ref) (map[*Vault][]string, error) {
	type kept struct {
		abs  string
		data []byte
	}
	var done []kept
	touched := map[*Vault][]string{}
	for _, r := range removals {
		abs := r.Vault.Abs(r.Path)
		data, err := os.ReadFile(abs)
		if err == nil {
			err = os.Remove(abs)
		}
		if err != nil {
			var failed []error
			for _, k := range slices.Backward(done) {
				if werr := writeFile(k.abs, k.data); werr != nil {
					failed = append(failed, werr)
				}
			}
			if len(failed) > 0 {
				return nil, fmt.Errorf("the removal failed partway, and putting the files back failed too, so check each vault with git status: %w", errors.Join(append([]error{err}, failed...)...))
			}
			return nil, fmt.Errorf("nothing was removed: %w", err)
		}
		done = append(done, kept{abs, data})
		touched[r.Vault] = append(touched[r.Vault], r.Path)
	}
	return touched, nil
}

func defaultRemoveMessage(paths []string) string {
	if len(paths) == 1 {
		return fmt.Sprintf("%s: remove %s", path.Dir(paths[0]), path.Base(paths[0]))
	}
	return fmt.Sprintf("remove %d files", len(paths))
}
