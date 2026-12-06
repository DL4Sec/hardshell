#!/bin/bash
set -euo pipefail

die() { echo "release: $*" >&2; exit 1; }
package_only=false
if [[ ${1:-} == --package-only ]]; then
    package_only=true
    shift
fi
[[ $# == 1 ]] || die "usage: scripts/release.sh [--package-only] vX.Y.Z"
tag=$1
[[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || die "expected a stable tag such as v0.5.0"
[[ "$(uname -sm)" == "Darwin arm64" ]] || die "run on an Apple Silicon Mac"

cd "$(dirname "$0")/.."
digest() { shasum -a 256 "$1" | awk '{print $1}'; }
assets_to_publish=(hardshell-darwin-arm64 vmlinuz initramfs.cpio.gz install.sh
    LICENSE alpine-packages.tsv alpine-sources.tar.gz)

package_release() {
    local base=guest/out/base out=bin/release pkg flags
    mkdir -p "$out"
    cp "$base/vmlinuz" "$base/initramfs.cpio.gz" "$base/alpine-packages.tsv" LICENSE "$out/"
    python3 guest/alpine_sources.py "$out/alpine-packages.tsv" "$out/alpine-sources.tar.gz"
    pkg=github.com/dl4sec/hardshell/internal/release
    flags="-X $pkg.Version=$tag -X $pkg.BaseTag=$tag"
    flags+=" -X $pkg.KernelSHA=$(digest "$out/vmlinuz") -X $pkg.InitrdSHA=$(digest "$out/initramfs.cpio.gz")"
    MACOSX_DEPLOYMENT_TARGET=13.0 go build -trimpath -ldflags "$flags" -o "$out/hardshell-darwin-arm64" ./cmd/hardshell
    codesign --entitlements entitlements.plist --force -s - "$out/hardshell-darwin-arm64"
    sed -e "s/@RELEASE_TAG@/$tag/g" -e "s/@CLI_SHA256@/$(digest "$out/hardshell-darwin-arm64")/g" scripts/install.sh > "$out/install.sh"
    (cd "$out" && shasum -a 256 "${assets_to_publish[@]}" > SHA256SUMS)
}

if "$package_only"; then
    package_release
    exit 0
fi

repo=DL4Sec/hardshell
commit=$(git rev-parse HEAD)
[[ -z "$(git status --porcelain --untracked-files=all)" ]] || die "commit and push your working tree to GitHub main first"
check_main() {
    local remote
    remote=$(gh api "repos/$repo/commits/main" --jq .sha)
    [[ "$commit" == "$remote" ]] || die "HEAD $commit differs from GitHub main $remote"
}
check_main

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# Build the exact checked commit, independently of ignored files and later edits.
mkdir "$work/src" "$work/install" "$work/project" "$work/download"
git archive "$commit" | tar -x -C "$work/src"
cd "$work/src"
make guest-base
HARDSHELL_TEST_RELEASE_BASE="$PWD/guest/out/base" make test
package_release
assets="$PWD/bin/release"
(cd "$assets" && shasum -a 256 -c SHA256SUMS)
env HOME="$work/install" /bin/sh "$assets/install.sh" --from-dir "$assets"
env HOME="$work/install" "$work/install/.local/bin/hardshell" run --dir "$work/project" \
    --profile strict --kernel "$assets/vmlinuz" --initrd "$assets/initramfs.cpio.gz" -- /bin/true

check_main
# Create a lightweight tag at the tested SHA. A conflicting tag is never moved.
ref="refs/tags/$tag"
existing=$(gh api --paginate "repos/$repo/git/matching-refs/tags/$tag" --jq '.[] | [.ref,.object.sha] | @tsv' | awk -v ref="$ref" '$1 == ref {print $2}')
if [[ -z "$existing" ]]; then
    gh api --method POST "repos/$repo/git/refs" -f ref="$ref" -f sha="$commit" --silent
elif [[ "$(gh api "repos/$repo/commits/$tag" --jq .sha)" != "$commit" ]]; then
    die "$tag already points to a different commit"
fi

cd "$assets"
gh release create "$tag" --repo "$repo" --verify-tag --draft --generate-notes \
    --notes "The guest package inventory is in alpine-packages.tsv. Exact Alpine build recipes, source files, and their license texts are in alpine-sources.tar.gz." \
    SHA256SUMS "${assets_to_publish[@]}"
gh release download "$tag" --repo "$repo" --dir "$work/download"
cmp SHA256SUMS "$work/download/SHA256SUMS"
(cd "$work/download" && shasum -a 256 -c SHA256SUMS)
check_main
[[ "$(gh api "repos/$repo/commits/$tag" --jq .sha)" == "$commit" ]] || die "release tag changed"
gh release edit "$tag" --repo "$repo" --draft=false --latest
