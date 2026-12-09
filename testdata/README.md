# Test fixtures

- `lx/` is the lx vault's `mdbase.yaml`, `_types/` and Starlark workflows,
  copied from the vault: the golden tests run its dancecard. Copy them again
  when the vault changes them.
- `notes/` is a one-person vault like home, whose writes stay uncommitted.
- `golden/` holds the expected output of the lx workflows; `go test -run
  Golden -update` rewrites it.
