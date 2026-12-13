#!/bin/sh
# Publish binaries and SHA256SUMS on GitHub. Pin a published version
# separately with mise run pin <version> <vault>...
#
# A version is released once, from one commit: it refuses, before building, a
# version already tagged at another commit, and a release whose published
# checksums differ from this build's. A run that stopped partway can be run
# again from the same commit.
#
# Versions: wiz is alpha software whose users expect breakage, so a release is
# a patch, even when it changes what wiz does or accepts. Keep minor releases
# for a large change, such as a new kind of record or a reworked vault layout.
set -eu

version=${1:?usage: release.sh vX.Y.Z}
case "$version" in v[0-9]*.[0-9]*.[0-9]*) ;; *) echo "version must look like v1.0.0" >&2; exit 1 ;; esac

here=$(cd "$(dirname "$0")" && pwd)
dist=$here/dist/$version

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

[ -n "$tagged" ] || git -C "$here" tag "$version" "$commit"
git -C "$here" push -q origin "refs/tags/$version"

if published=$(gh release download "$version" -R benswift/wiz-engine -p SHA256SUMS -O - 2>/dev/null); then
  [ "$published" = "$(cat "$dist/SHA256SUMS")" ] || {
    echo "the $version release holds a different build; release the next version" >&2
    exit 1
  }
  echo "$version is already published"
else
  gh release create "$version" -R benswift/wiz-engine --verify-tag --title "$version" --generate-notes "$dist"/*
fi
