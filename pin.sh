#!/bin/sh
# Roll a published wiz release out to one or more vaults.
set -eu

[ "$#" -ge 2 ] || { echo "usage: mise run pin vX.Y.Z <vault>..." >&2; exit 1; }
version=$1
shift
printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || exit 1
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gh release download "$version" -R benswift/wiz-engine -D "$tmp" -p SHA256SUMS -p "wiz-$version-*"

# Calculate the sums of the files we expect, including the local test binary.
(
  cd "$tmp"
  set -- "wiz-$version-darwin-arm64" "wiz-$version-linux-amd64" "wiz-$version-windows-amd64.exe"
  if command -v sha256sum >/dev/null; then
    sha256sum "$@"
  else
    shasum -a 256 "$@"
  fi >actual
  cmp actual SHA256SUMS
)
host=$tmp/wiz-$version-$(go env GOOS)-$(go env GOARCH)$(go env GOEXE)
chmod +x "$host"
pin=admin/tools/wiz-release.sha256
for name do
  vault=$(wiz path "$name")
  git -C "$vault" fetch -q origin
  if [ "$(git -C "$vault" branch --show-current)" != main ] ||
     [ "$(git -C "$vault" rev-parse HEAD)" != "$(git -C "$vault" rev-parse origin/main)" ] ||
     [ -n "$(git -C "$vault" status --porcelain)" ]; then
    echo "sync $name on main before pinning" >&2
    exit 1
  fi
  WIZ=$host sh "$vault/admin/tools/hooks/test.sh"
done

for name do
  vault=$(wiz path "$name")
  cp "$tmp/SHA256SUMS" "$vault/$pin"
  git -C "$vault" add -- "$pin"
  if ! git -C "$vault" diff --cached --quiet -- "$pin"; then
    git -C "$vault" commit -qm "wiz: pin $version" -- "$pin"
    git -C "$vault" push -q origin HEAD:main
  fi
  echo "pinned $version in $name"
done
