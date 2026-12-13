# wiz

The engine behind wiz vaults: Git repos of typed Markdown records. It validates
a vault against its own types (`_types/`) and config (`mdbase.yaml`), reads,
writes and queries records, guards commits and pushes, shares changes, and runs
a vault's workflows. It knows nothing about any particular vault's types.

- `wiz help` lists the commands; the CLI with `-json` is the contract
- `wiz help principles` ([PRINCIPLES.md](PRINCIPLES.md)) is the constitution
  every vault and engine change must fit
- `wiz help vault` covers config and types and shows [how to write and share
  a skill or report](VAULT.md#sharing-a-skill-or-a-report)

```sh
mise run test    # go test ./...
mise run lint    # golangci-lint, and go vet for each platform
mise run vuln    # govulncheck
mise run build   # ./bin/wiz
mise run release v1.0.0   # publish binaries and checksums to GitHub
mise run pin v1.0.0 lx queritas   # test, commit and push the pins
```

Each [release](https://github.com/benswift/wiz-engine/releases) has binaries
for macOS (Apple silicon), Linux and Windows (x86-64), with their SHA256SUMS. The
pin task needs `gh` and a local clone of each named vault. It checks the
downloaded binaries against the published checksums and runs each vault's
hook tests before changing any pins. Collaborators install the pinned build
with the vault's `admin/tools/wiz-install`.

MIT licensed: see [LICENSE](LICENSE).
