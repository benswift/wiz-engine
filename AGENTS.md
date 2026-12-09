# wiz engine

[README.md](README.md) has the commands; run them as `mise run <task>`, and
anything else as `mise exec -- <command>`. [PRINCIPLES.md](PRINCIPLES.md) is
the constitution: read it before changing what wiz does.

- Before each commit, `mise run lint` and `mise run test` pass with no output
  but `ok` lines.
- Test through the CLI: the tests in the repo's root call `run()` with a
  command's arguments against fixture vaults (`twoVaults`, `newVault`), and
  cover the `internal/` packages that way. Add a package-level test only for
  what the CLI can't reach.
- The table in `main.go` is the one source for dispatch, `wiz help` and
  `wiz brief`. A command's usage line names every flag it takes, and the
  command calls `parse` before it does anything; `TestHelpNamesEveryFlag`
  checks both.
- Messages tell the reader what to do next, in plain words, and name vaults,
  paths and commands as the reader would type them.
- Everything behaves the same on macOS, Linux and Windows: paths inside a
  vault are slash-separated, and `mise run lint` vets all three.
- `VAULT.md` and `PRINCIPLES.md` are embedded as `wiz help vault` and
  `wiz help principles`; when a change alters a vault's config, types or
  workflows, update `VAULT.md` with it.
