#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
OUT_DIR="${SCRIPT_DIR}/out"
CACHE_DIR="${HOME}/.cache/agentbox/images"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentbox-alpine-build.XXXXXX")"

cleanup() {
	rm -rf "${WORK_DIR}"
}
trap cleanup EXIT

ALPINE_BRANCH="v3.21"
ALPINE_MIRROR="https://dl-cdn.alpinelinux.org/alpine/${ALPINE_BRANCH}"

HOST_ARCH="$(uname -m)"
case "${HOST_ARCH}" in
	arm64|aarch64)
		ALPINE_ARCH="aarch64"
		GO_ARCH="arm64"
		NPM_ARCH="arm64"
		;;
	x86_64|amd64)
		ALPINE_ARCH="x86_64"
		GO_ARCH="amd64"
		NPM_ARCH="x64"
		;;
	*)
		echo "[build_alpine] unsupported host architecture: ${HOST_ARCH}" >&2
		exit 1
		;;
esac

echo "[build_alpine] Targeting Alpine ${ALPINE_BRANCH} (${ALPINE_ARCH}, GOARCH=${GO_ARCH})"
mkdir -p "${OUT_DIR}/toolchain/bin" "${CACHE_DIR}/toolchain/bin"

# 1. Resolve and download alpine-minirootfs with SHA-256 verification
RELEASES_YAML="${WORK_DIR}/latest-releases.yaml"
curl -fsSL "${ALPINE_MIRROR}/releases/${ALPINE_ARCH}/latest-releases.yaml" -o "${RELEASES_YAML}"

MINIROOTFS_FILE="$(awk '/flavor: alpine-minirootfs/{flag=1; next} flag && /file:/{print $2; exit}' "${RELEASES_YAML}")"
MINIROOTFS_SHA256="$(awk '/flavor: alpine-minirootfs/{flag=1; next} flag && /sha256:/{print $2; exit}' "${RELEASES_YAML}")"

if [[ -z "${MINIROOTFS_FILE}" || -z "${MINIROOTFS_SHA256}" ]]; then
	echo "[build_alpine] Failed to parse minirootfs metadata from latest-releases.yaml" >&2
	exit 1
fi

echo "[build_alpine] Downloading ${MINIROOTFS_FILE}..."
curl -fsSL "${ALPINE_MIRROR}/releases/${ALPINE_ARCH}/${MINIROOTFS_FILE}" -o "${WORK_DIR}/${MINIROOTFS_FILE}"
echo "${MINIROOTFS_SHA256}  ${WORK_DIR}/${MINIROOTFS_FILE}" | shasum -a 256 -c -

# 2. Download APKINDEX for main and community repositories
echo "[build_alpine] Fetching Alpine APK indices..."
APKINDEX_MAIN="${WORK_DIR}/APKINDEX.main"
APKINDEX_COMMUNITY="${WORK_DIR}/APKINDEX.community"
curl -fsSL "${ALPINE_MIRROR}/main/${ALPINE_ARCH}/APKINDEX.tar.gz" | tar -xzO APKINDEX > "${APKINDEX_MAIN}"
curl -fsSL "${ALPINE_MIRROR}/community/${ALPINE_ARCH}/APKINDEX.tar.gz" | tar -xzO APKINDEX > "${APKINDEX_COMMUNITY}"

resolve_apk_version() {
	local index_file="$1"
	local pkg_name="$2"
	awk -v pkg="P:${pkg_name}" '$0 == pkg {flag=1; next} flag && /^V:/ {sub(/^V:/, ""); print; exit} /^$/ {flag=0}' "${index_file}"
}

LINUX_VIRT_VER="$(resolve_apk_version "${APKINDEX_MAIN}" "linux-virt")"
if [[ -z "${LINUX_VIRT_VER}" ]]; then
	echo "[build_alpine] Failed to resolve linux-virt version from APKINDEX" >&2
	exit 1
fi

LINUX_VIRT_APK="linux-virt-${LINUX_VIRT_VER}.apk"
echo "[build_alpine] Downloading ${LINUX_VIRT_APK}..."
curl -fsSL "${ALPINE_MIRROR}/main/${ALPINE_ARCH}/${LINUX_VIRT_APK}" -o "${WORK_DIR}/${LINUX_VIRT_APK}"

# 3. Extract kernel and required Virtio/VirtioFS modules
KERNEL_EXTRACT_DIR="${WORK_DIR}/kernel"
mkdir -p "${KERNEL_EXTRACT_DIR}"
tar -xzf "${WORK_DIR}/${LINUX_VIRT_APK}" -C "${KERNEL_EXTRACT_DIR}" boot/vmlinuz-virt lib/modules 2>/dev/null || true

RAW_VMLINUZ="${KERNEL_EXTRACT_DIR}/boot/vmlinuz-virt"
if [[ "${ALPINE_ARCH}" == "aarch64" ]]; then
	echo "[build_alpine] Extracting uncompressed ARM64 Image from EFI zboot vmlinuz-virt..."
	python3 - "${RAW_VMLINUZ}" "${OUT_DIR}/vmlinuz" <<'PYEOF'
import sys, zlib

src_path, dst_path = sys.argv[1], sys.argv[2]
data = open(src_path, "rb").read()
if data[0x38:0x3c] == b"ARMd":
    open(dst_path, "wb").write(data)
    sys.exit(0)

idx = data.find(b"\x1f\x8b\x08")
if idx < 0:
    raise RuntimeError("Could not find embedded gzip stream in vmlinuz-virt")

decomp = zlib.decompressobj(16 + zlib.MAX_WBITS).decompress(data[idx:])
if decomp[0x38:0x3c] != b"ARMd":
    raise RuntimeError("Decompressed payload does not have ARM64 Linux Image magic (ARMd)")

open(dst_path, "wb").write(decomp)
PYEOF
else
	cp "${RAW_VMLINUZ}" "${OUT_DIR}/vmlinuz"
fi

# 4. Assemble rootfs directory & install lightweight runtime libraries + CLI utilities
ROOTFS_DIR="${WORK_DIR}/rootfs"
mkdir -p "${ROOTFS_DIR}"
tar -xzf "${WORK_DIR}/${MINIROOTFS_FILE}" -C "${ROOTFS_DIR}"

install_apk_into_rootfs() {
	local repo="$1"
	local index_file="$2"
	local pkg="$3"
	local ver
	ver="$(resolve_apk_version "${index_file}" "${pkg}")"
	if [[ -z "${ver}" ]]; then
		echo "[build_alpine] Warning: could not resolve ${pkg} in ${repo}" >&2
		return 0
	fi
	local apk_file="${pkg}-${ver}.apk"
	echo "[build_alpine] Installing Alpine package ${apk_file}..."
	curl -fsSL "${ALPINE_MIRROR}/${repo}/${ALPINE_ARCH}/${apk_file}" -o "${WORK_DIR}/${apk_file}"
	tar -xzf "${WORK_DIR}/${apk_file}" -C "${ROOTFS_DIR}" 2>/dev/null || true
	rm -f "${ROOTFS_DIR}/.PKGINFO" "${ROOTFS_DIR}/.SIGN."* "${ROOTFS_DIR}/.post-install" "${ROOTFS_DIR}/.pre-install" "${ROOTFS_DIR}/.trigger"
}

for main_pkg in \
	ca-certificates-bundle \
	libgcc \
	libstdc++ \
	ncurses-terminfo-base \
	libncursesw \
	readline \
	bash \
	brotli-libs \
	c-ares \
	libunistring \
	libidn2 \
	nghttp2-libs \
	libpsl \
	zstd-libs \
	libcurl \
	curl \
	libexpat \
	pcre2 \
	git; do
	install_apk_into_rootfs "main" "${APKINDEX_MAIN}" "${main_pkg}"
done
install_apk_into_rootfs "community" "${APKINDEX_COMMUNITY}" "ripgrep"

# Copy essential kernel modules (fuse, virtiofs, virtio-rng, virtio_net)
KVER_DIR="$(find "${KERNEL_EXTRACT_DIR}/lib/modules" -mindepth 1 -maxdepth 1 -type d | head -n 1)"
if [[ -n "${KVER_DIR}" ]]; then
	KVER="$(basename "${KVER_DIR}")"
	DEST_MOD_DIR="${ROOTFS_DIR}/lib/modules/${KVER}"
	mkdir -p "${DEST_MOD_DIR}"
	cp -a "${KVER_DIR}"/modules.* "${DEST_MOD_DIR}/" 2>/dev/null || true

	for rel_dir in \
		"kernel/fs/fuse" \
		"kernel/drivers/virtio" \
		"kernel/drivers/block" \
		"kernel/drivers/char/hw_random" \
		"kernel/drivers/net" \
		"kernel/net/core" \
		"kernel/net/packet"; do
		if [[ -d "${KVER_DIR}/${rel_dir}" ]]; then
			mkdir -p "${DEST_MOD_DIR}/$(dirname "${rel_dir}")"
			cp -a "${KVER_DIR}/${rel_dir}" "${DEST_MOD_DIR}/${rel_dir}"
		fi
	done
fi

# 5. Provision host-detected coding agents into read-only toolchain mount
should_install_agent() {
	local agent_bin="$1"
	if [[ ",${AGENTBOX_FORCE_AGENTS:-}," == *",${agent_bin},"* ]]; then
		return 0
	fi
	command -v "${agent_bin}" >/dev/null 2>&1
}

# Resolve "<name>@<version>|<tarball-url>" for the first matching npm package.
# HTTP goes through curl (system trust store) rather than Python urllib, which
# fails with CERTIFICATE_VERIFY_FAILED on python.org/venv builds lacking a CA bundle.
resolve_npm_tarball() {
	local desired_ver="$1"
	shift
	local pkg tag meta info
	for pkg in "$@"; do
		for tag in ${desired_ver:+"${desired_ver}"} latest; do
			meta="$(curl -fsSL --max-time 15 "https://registry.npmjs.org/${pkg}/${tag}" 2>/dev/null)" || continue
			info="$(printf '%s' "${meta}" | python3 -c '
import json, sys
d = json.load(sys.stdin)
t = d.get("dist", {}).get("tarball", "")
if not t:
    sys.exit(1)
print("%s@%s|%s" % (d.get("name", ""), d.get("version", ""), t))
')" || continue
			if [[ -n "${desired_ver}" && "${tag}" == "latest" ]]; then
				echo "[build_alpine] WARN: ${pkg}@${desired_ver} not found; falling back to latest" >&2
			fi
			echo "${info}"
			return 0
		done
	done
	echo "[build_alpine] ERROR: could not resolve npm tarball for: $* (version: ${desired_ver:-latest})" >&2
	return 1
}

if should_install_agent "claude"; then
	HOST_CLAUDE_VER="$(claude --version 2>/dev/null | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
	echo "[build_alpine] Detected 'claude' on host (version: ${HOST_CLAUDE_VER:-unknown}); provisioning Linux musl binary..."
	CLAUDE_NPM_PKG="@anthropic-ai/claude-code-linux-${NPM_ARCH}-musl"
	CLAUDE_INFO="$(resolve_npm_tarball "${HOST_CLAUDE_VER}" "${CLAUDE_NPM_PKG}")"
	CLAUDE_RESOLVED="${CLAUDE_INFO%%|*}"
	CLAUDE_TARBALL="${CLAUDE_INFO#*|}"
	echo "[build_alpine] Downloading ${CLAUDE_RESOLVED}..."
	mkdir -p "${WORK_DIR}/claude-pkg"
	curl -fsSL "${CLAUDE_TARBALL}" | tar -xz -C "${WORK_DIR}/claude-pkg"
	cp "${WORK_DIR}/claude-pkg/package/claude" "${OUT_DIR}/toolchain/bin/claude"
	chmod 0755 "${OUT_DIR}/toolchain/bin/claude"
	cp "${OUT_DIR}/toolchain/bin/claude" "${CACHE_DIR}/toolchain/bin/claude"
else
	echo "[build_alpine] Skipping 'claude' provisioning (not installed on host)"
fi

if should_install_agent "opencode"; then
	HOST_OPENCODE_VER="$(opencode --version 2>/dev/null | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
	echo "[build_alpine] Detected 'opencode' on host (version: ${HOST_OPENCODE_VER:-unknown}); provisioning Linux musl binary..."
	OPENCODE_INFO="$(resolve_npm_tarball "${HOST_OPENCODE_VER}" \
		"@opencode/cli-linux-${NPM_ARCH}-musl" \
		"@opencode-ai/cli-linux-${NPM_ARCH}-musl" \
		"opencode-linux-${NPM_ARCH}-musl")"
	OPENCODE_RESOLVED="${OPENCODE_INFO%%|*}"
	OPENCODE_TARBALL="${OPENCODE_INFO#*|}"
	echo "[build_alpine] Downloading ${OPENCODE_RESOLVED}..."
	mkdir -p "${WORK_DIR}/opencode-pkg"
	curl -fsSL "${OPENCODE_TARBALL}" | tar -xz -C "${WORK_DIR}/opencode-pkg"
	cp "${WORK_DIR}/opencode-pkg/package/bin/opencode" "${OUT_DIR}/toolchain/bin/opencode"
	chmod 0755 "${OUT_DIR}/toolchain/bin/opencode"
	cp "${OUT_DIR}/toolchain/bin/opencode" "${CACHE_DIR}/toolchain/bin/opencode"
else
	echo "[build_alpine] Skipping 'opencode' provisioning (not installed on host)"
fi

if should_install_agent "codex"; then
	HOST_CODEX_VER="$(codex --version 2>/dev/null | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
	echo "[build_alpine] Detected 'codex' on host (version: ${HOST_CODEX_VER:-unknown}); provisioning Linux musl binary..."
	if [[ -z "${HOST_CODEX_VER}" ]]; then
		HOST_CODEX_VER="$(curl -fsSL --max-time 15 "https://registry.npmjs.org/@openai/codex/latest" 2>/dev/null | python3 -c 'import json, sys; print(json.load(sys.stdin).get("version", ""))' || true)"
	fi
	CODEX_INFO="$(resolve_npm_tarball "${HOST_CODEX_VER:+"${HOST_CODEX_VER}-linux-${NPM_ARCH}"}" \
		"@openai/codex-linux-${NPM_ARCH}" \
		"@openai/codex")"
	CODEX_RESOLVED="${CODEX_INFO%%|*}"
	CODEX_TARBALL="${CODEX_INFO#*|}"
	echo "[build_alpine] Downloading ${CODEX_RESOLVED}..."
	mkdir -p "${WORK_DIR}/codex-pkg"
	curl -fsSL "${CODEX_TARBALL}" | tar -xz -C "${WORK_DIR}/codex-pkg"
	CODEX_VENDOR_BIN="${WORK_DIR}/codex-pkg/package/vendor/${ALPINE_ARCH}-unknown-linux-musl/bin"
	for codex_bin in codex codex-code-mode-host; do
		if [[ -f "${CODEX_VENDOR_BIN}/${codex_bin}" ]]; then
			cp "${CODEX_VENDOR_BIN}/${codex_bin}" "${OUT_DIR}/toolchain/bin/${codex_bin}"
			chmod 0755 "${OUT_DIR}/toolchain/bin/${codex_bin}"
			cp "${OUT_DIR}/toolchain/bin/${codex_bin}" "${CACHE_DIR}/toolchain/bin/${codex_bin}"
		fi
	done
else
	echo "[build_alpine] Skipping 'codex' provisioning (not installed on host)"
fi

# 6. Compile static Go /init binary into rootfs
echo "[build_alpine] Compiling static Linux /init (${GO_ARCH})..."
(
	cd "${REPO_ROOT}"
	CGO_ENABLED=0 GOOS=linux GOARCH="${GO_ARCH}" go build -trimpath -ldflags="-s -w" -o "${ROOTFS_DIR}/init" ./guest/init
)
chmod 0755 "${ROOTFS_DIR}/init"
mkdir -p "${ROOTFS_DIR}/workspace" "${ROOTFS_DIR}/opt/agentbox" "${ROOTFS_DIR}/proc" "${ROOTFS_DIR}/sys" "${ROOTFS_DIR}/dev" "${ROOTFS_DIR}/dev/pts" "${ROOTFS_DIR}/tmp" "${ROOTFS_DIR}/root"

# 7. Package initramfs.cpio.gz with root:root ownership
echo "[build_alpine] Packaging initramfs.cpio.gz..."
(
	cd "${ROOTFS_DIR}"
	find . -print0 | cpio --null -o -H newc -R 0:0 2>/dev/null | gzip -1 > "${OUT_DIR}/initramfs.cpio.gz"
)

# 8. Populate ~/.cache/agentbox/images
cp "${OUT_DIR}/vmlinuz" "${CACHE_DIR}/vmlinuz"
cp "${OUT_DIR}/initramfs.cpio.gz" "${CACHE_DIR}/initramfs.cpio.gz"

echo "[build_alpine] Success!"
echo "  Kernel:    ${OUT_DIR}/vmlinuz ($(du -h "${OUT_DIR}/vmlinuz" | awk '{print $1}'))"
echo "  Initramfs: ${OUT_DIR}/initramfs.cpio.gz ($(du -h "${OUT_DIR}/initramfs.cpio.gz" | awk '{print $1}'))"
echo "  Toolchain: ${CACHE_DIR}/toolchain/bin ($(ls -1 "${CACHE_DIR}/toolchain/bin" 2>/dev/null | tr '\n' ' '))"
echo "  Cached at: ${CACHE_DIR}/"
