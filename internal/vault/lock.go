package vault

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Writes to a clone take turns: each command that changes a clone's files or
// Git state holds an exclusive lock on wiz.lock in its .git folder while it
// does, so wiz due, scheduled scripts and someone's own commands on one
// machine never rebase or commit under each other. The lock is reentrant
// within a process, since a write syncs and a Starlark workflow writes, and is
// never held across a whole wiz due run, so a command workflow's own wiz
// commands can take it.

// lockWait is how long a write waits for another to finish.
var lockWait = 2 * time.Minute

// errLocked is what tryLock reports while another process holds the lock.
var errLocked = errors.New("locked")

var locks = struct {
	sync.Mutex
	held map[string]*heldLock
}{held: map[string]*heldLock{}}

type heldLock struct {
	f     *os.File
	depth int
}

// lock waits for this clone's write lock and returns its release. A folder
// that isn't a Git clone has nothing to share it with, so isn't locked.
func (v *Vault) lock() (func(), error) {
	gitDir, err := git(v.Root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return func() {}, nil //nolint:nilerr // not a clone: nothing to lock
	}
	path := filepath.Join(strings.TrimSpace(gitDir), "wiz.lock")
	release := func() {
		locks.Lock()
		defer locks.Unlock()
		h := locks.held[path]
		if h.depth--; h.depth == 0 {
			_ = h.f.Close() // closing the file releases its lock
			delete(locks.held, path)
		}
	}
	locks.Lock()
	if h, ok := locks.held[path]; ok {
		h.depth++
		locks.Unlock()
		return release, nil
	}
	locks.Unlock()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(lockWait)
	for {
		err := tryLock(f)
		if err == nil {
			break
		}
		if !errors.Is(err, errLocked) {
			_ = f.Close()
			return nil, fmt.Errorf("locking %s: %w", path, err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("another wiz has been writing to the %s vault for over %s; try again once it finishes", v.Name(), lockWait)
		}
		time.Sleep(100 * time.Millisecond)
	}
	locks.Lock()
	locks.held[path] = &heldLock{f, 1}
	locks.Unlock()
	return release, nil
}

// lockAll locks each vault in turn, in a fixed order so two writers spanning
// the same vaults can't each hold one the other waits for.
func lockAll(vs []*Vault) (func(), error) {
	vs = append([]*Vault(nil), vs...)
	sortVaults(vs)
	var releases []func()
	releaseAll := func() {
		for _, r := range slices.Backward(releases) {
			r()
		}
	}
	for _, v := range vs {
		r, err := v.lock()
		if err != nil {
			releaseAll()
			return nil, err
		}
		releases = append(releases, r)
	}
	return releaseAll, nil
}

func sortVaults(vs []*Vault) {
	slices.SortFunc(vs, func(a, b *Vault) int { return strings.Compare(a.Root, b.Root) })
}

// LockDue keeps overlapping scheduler polls from running a slot twice.
// Commands launched by a workflow can still take the clone's write lock.
func (v *Vault) LockDue() (func(), error) {
	dir, err := git(v.Root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(strings.TrimSpace(dir), "wiz-due.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := tryLock(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errLocked) {
			return nil, fmt.Errorf("wiz due is already running in %s", v.Name())
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
