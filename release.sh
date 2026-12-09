#!/bin/sh
# Releases wiz <version> (e.g. v1.0.0) and pins it in the vaults whose users
# install from a pin. It builds each platform in use, runs each vault's guard
# tests (admin/tools/hooks/test.sh) with this machine's build, tags this repo,
# and publishes the binaries with their SHA256SUMS as the GitHub release of
# that tag, where each vault's admin/tools/wiz-install downloads them. Then it
# commits and pushes the checksums as each vault's
# admin/tools/wiz-release.sha256, after which every collaborator's next
# session installs it. It refuses unless the linters (.golangci.yml), the
# tests and govulncheck pass.
#
# A version is released once, from one commit: it refuses, before building, a
# version already tagged at another commit, and a release whose published
# checksums differ from this build's. A run that stopped partway can be run
# again from the same commit.
#
# The vaults are those the registry calls lx and queritas (wiz path <name>), or
# the clones $WIZ_PINNED lists, separated by spaces.
#
# Versions: wiz is alpha software whose users expect breakage, so a release is
# a patch, even when it changes what wiz does or accepts. Keep minor releases
# for a large change, such as a new kind of record or a reworked vault layout.
set -eu

version=${1:?usage: release.sh vX.Y.Z}
case "$version" in v[0-9]*.[0-9]*.[0-9]*) ;; *) echo "version must look like v1.0.0" >&2; exit 1 ;; esac

here=$(cd "$(dirname "$0")" && pwd)
vaults=${WIZ_PINNED:-"$(cd "$here" && go run . path lx) $(cd "$here" && go run . path queritas)"}
dist=$here/dist/$version

for vault in $vaults; do
  pin=$vault/admin/tools/wiz-release.sha256
  [ -z "$(git -C "$vault" status --porcelain -- "$pin")" ] || { echo "$pin has local changes" >&2; exit 1; }
done
if [ -n "$(git -C "$here" status --porcelain)" ]; then
  echo "commit or stash local changes first" >&2
  exit 1
fi
git -C "$here" fetch -q
if [ "$(git -C "$here" rev-parse HEAD)" != "$(git -C "$here" rev-parse '@{upstream}')" ]; then
  echo "HEAD must match its upstream; push or pull first" >&2
  exit 1
fi
commit=$(git -C "$here" rev-parse HEAD)
tagged=$(git -C "$here" rev-parse -q --verify "refs/tags/$version^{commit}" || true)
shared=$(git -C "$here" ls-remote origin "refs/tags/$version" | cut -f1)
for at in $tagged $shared; do
  if [ "$at" != "$commit" ]; then
    echo "$version is already tagged at $at, not HEAD ($commit); release the next version" >&2
    exit 1
  fi
done
(cd "$here" && mise run -q lint && mise run -q test && mise run -q vuln) || {
  echo "the linters, tests or govulncheck failed; fix them before releasing" >&2
  exit 1
}

# Earlier releases' builds go too: each can be built again from its tag.
rm -rf "$here/dist"
mkdir -p "$dist"
for target in darwin/arm64 windows/amd64 linux/amd64; do
  goos=${target%/*} goarch=${target#*/}
  name=wiz-$version-$goos-$goarch
  [ "$goos" = windows ] && name=$name.exe
  (cd "$here" && CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch \
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dist/$name" .)
done
if command -v sha256sum >/dev/null; then
  (cd "$dist" && sha256sum wiz-* >SHA256SUMS)
else
  (cd "$dist" && shasum -a 256 wiz-* >SHA256SUMS)
fi

host=$dist/wiz-$version-$(go env GOOS)-$(go env GOARCH)$(go env GOEXE)
for vault in $vaults; do
  out=$(WIZ=$host sh "$vault/admin/tools/hooks/test.sh" 2>&1) || {
    printf '%s\n' "$out" >&2
    echo "the guard tests of $vault failed with $host" >&2
    exit 1
  }
done

[ -n "$tagged" ] || git -C "$here" tag "$version" "$commit"
git -C "$here" push -q origin "refs/tags/$version"

if published=$(gh release download "$version" -R benswift/wiz-engine -p SHA256SUMS -O - 2>/dev/null); then
  [ "$published" = "$(cat "$dist/SHA256SUMS")" ] || {
    echo "the $version release holds a different build; release the next version" >&2
    exit 1
  }
  gh release upload "$version" -R benswift/wiz-engine --clobber "$dist"/*
else
  gh release create "$version" -R benswift/wiz-engine --verify-tag --title "$version" --generate-notes "$dist"/*
fi

for vault in $vaults; do
  pin=$vault/admin/tools/wiz-release.sha256
  cp "$dist/SHA256SUMS" "$pin"
  git -C "$vault" add "$pin"
  git -C "$vault" diff --cached --quiet -- "$pin" || git -C "$vault" commit -qm "wiz: pin $version" -- "$pin" || {
    # Put the pin back as it was, so the release can be run again.
    git -C "$vault" reset -q -- "$pin"
    git -C "$vault" checkout -q -- "$pin" 2>/dev/null || rm -f "$pin"
    echo "couldn't commit the pin in $vault; $version is published but not pinned, so fix that and release it again" >&2
    exit 1
  }
  git -C "$vault" pull -q --rebase
  git -C "$vault" push -q
  echo "released $version and pinned it in $vault"
done
