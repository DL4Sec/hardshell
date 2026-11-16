#!/usr/bin/env bash
set -euo pipefail
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
codesign --entitlements "${REPO_ROOT}/entitlements.plist" --force -s - "$1" 2>/dev/null
exec "$@"
