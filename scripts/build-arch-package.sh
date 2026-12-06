#!/usr/bin/env bash
# Build this checkout with the release PKGBUILD, using a private source snapshot.
set -euo pipefail
repo=$(cd -- "$(dirname -- "$0")/.." && pwd)
if [[ ${1-} == --help || ${1-} == -h ]]; then
    echo 'Usage: scripts/build-arch-package.sh [VERSION [MAKEPKG_OPTIONS...]]'
    exit 0
fi
# The release recipe also supplies the default development package version.
source "$repo/PKGBUILD"
version=${1:-$_version}
if (($#)); then shift; fi
[[ $version =~ ^[0-9][0-9A-Za-z.+-]*$ ]] || { echo 'Invalid version' >&2; exit 2; }
release=$pkgrel
if [[ $version != "$_version" ]]; then release=1; fi
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
export PKGDEST=${PKGDEST:-"$repo/dist"}
mkdir -p -- "$PKGDEST"
PKGDEST=$(realpath -- "$PKGDEST")
archive="$pkgname-$version.tar.gz"
# Include working-tree edits; ignore generated packages, caches and ignored files.
git -C "$repo" ls-files -z --cached --others --exclude-standard >"$work/files"
tar -C "$repo" --null -T "$work/files" --transform "s,^,$pkgname-$version/," \
    -czf "$work/$archive"
hash=$(sha256sum "$work/$archive")
cp -- "$repo/PKGBUILD" "$work/PKGBUILD"
printf '\n_version=%q\npkgver=%q\npkgrel=%q\nsource=(%q)\nsha256sums=(%q)\n' \
    "$version" "${version/-rc./rc}" "$release" "$archive" "${hash%% *}" >>"$work/PKGBUILD"
cd -- "$work"
makepkg "$@" --noconfirm >&2
makepkg "$@" --packagelist
