#!/bin/sh
# These two values are filled from the signed release in scripts/release.sh.
set -eu
install_hardshell() {
    tag='@RELEASE_TAG@'
    digest='@CLI_SHA256@'
    asset=hardshell-darwin-arm64
    if [ "$(uname -s)" != Darwin ] || [ "$(/usr/sbin/sysctl -n hw.optional.arm64 2>/dev/null)" != 1 ]; then
        echo 'Prebuilt HardShell requires Apple Silicon. See the README for source builds.' >&2
        return 1
    fi
    root="$HOME/.local/share/hardshell/releases/$tag"
    bin="$HOME/.local/bin"
    if [ -e "$bin/hardshell" ] || [ -L "$bin/hardshell" ]; then
        echo "Existing installation at $bin/hardshell. Use hardshell update for a managed installation." >&2
        return 1
    fi
    mkdir -p "$bin" "$root"
    tmp=$(mktemp -d "$root/.install.XXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    if [ "$#" -eq 0 ]; then
        curl --fail --silent --show-error --location --proto '=https' \
            "https://github.com/DL4Sec/hardshell/releases/download/$tag/$asset" -o "$tmp/$asset"
    elif [ "$#" -eq 2 ] && [ "$1" = --from-dir ]; then
        cp "$2/$asset" "$tmp/$asset"
    else
        echo 'usage: install.sh [--from-dir RELEASE_DIRECTORY]' >&2
        return 2
    fi
    (cd "$tmp" && printf '%s  %s\n' "$digest" "$asset" | /usr/bin/shasum -a 256 -c -)
    chmod 755 "$tmp/$asset"
    case "$(/usr/bin/file -b "$tmp/$asset")" in
        "Mach-O 64-bit executable arm64"*) ;;
        *) echo "Unexpected CLI architecture" >&2; return 1 ;;
    esac
    /usr/bin/codesign --verify --strict --arch arm64 "$tmp/$asset"
    /usr/bin/codesign -d --xml --entitlements - "$tmp/$asset" > "$tmp/entitlements.plist"
    test "$(/usr/bin/plutil -extract 'com\.apple\.security\.virtualization' raw -o - "$tmp/entitlements.plist")" = true
    test "$("$tmp/$asset" version)" = "hardshell $tag"
    echo "Preparing supported coding agents found on this Mac..."
    "$tmp/$asset" init
    mv "$tmp/$asset" "$root/$asset"
    ln -s "$root/$asset" "$bin/hardshell"
    printf 'Installed HardShell %s at %s/hardshell\n' "$tag" "$bin"
    case ":$PATH:" in *":$bin:"*) ;; *) echo 'Add ~/.local/bin to your PATH to run hardshell.' ;; esac
}
install_hardshell "$@"
