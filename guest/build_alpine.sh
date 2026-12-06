#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
OUT_DIR="${SCRIPT_DIR}/out"
BASE_ONLY=false
case "${1:-}" in
  --base-only) BASE_ONLY=true; OUT_DIR="${2:?base output directory required}" ;;
  "") ;;
  *) echo "usage: $0 [--base-only OUT_DIR]" >&2; exit 2 ;;
esac
CACHE_DIR="${HOME}/.cache/hardshell/images"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hardshell-alpine-build.XXXXXX")"

cleanup() {
	rm -rf "${WORK_DIR}"
}
trap cleanup EXIT

ALPINE_BRANCH="v3.25"
ALPINE_MIRROR="https://dl-cdn.alpinelinux.org/alpine/${ALPINE_BRANCH}"

HOST_ARCH="$(uname -m)"
case "${HOST_ARCH}" in
	arm64|aarch64)
		ALPINE_ARCH="aarch64"
		GO_ARCH="arm64"
		;;
	x86_64|amd64)
		ALPINE_ARCH="x86_64"
		GO_ARCH="amd64"
		;;
	*)
		echo "[build_alpine] unsupported host architecture: ${HOST_ARCH}" >&2
		exit 1
		;;
esac

echo "[build_alpine] Targeting Alpine ${ALPINE_BRANCH} (${ALPINE_ARCH}, GOARCH=${GO_ARCH})"
mkdir -p "${OUT_DIR}"
if "${BASE_ONLY}"; then
	rm -f "${OUT_DIR}/alpine-packages.tsv"
fi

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

record_packages() {
	local repo="$1"
	awk -v repo="$repo" '
		BEGIN { RS=""; FS="\n"; OFS="\t" }
		{
			delete field
			for (i=1; i<=NF; i++) field[substr($i, 1, 1)]=substr($i, 3)
			if (field["P"] && field["V"] && field["L"] && field["o"] && field["c"])
				print repo, field["P"], field["V"], field["L"], field["o"], field["c"]
			else
				exit 1
		}
	' >> "${WORK_DIR}/packages.tsv"
}

record_index_package() {
	local repo="$1" index="$2" pkg="$3"
	awk -v pkg="P:$pkg" 'BEGIN {RS=""; FS="\n"}
		{for (i=1; i<=NF; i++) if ($i==pkg) {print; found=1; exit}}
		END {if (!found) exit 1}' "$index" | record_packages "$repo"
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
if "${BASE_ONLY}"; then
	record_packages main < "${ROOTFS_DIR}/lib/apk/db/installed"
	record_index_package main "${APKINDEX_MAIN}" linux-virt
fi

install_apk_into_rootfs() {
	local repo="$1"
	local index_file="$2"
	local pkg="$3"
	local ver
	ver="$(resolve_apk_version "${index_file}" "${pkg}")"
	if [[ -z "${ver}" ]]; then
		if "${BASE_ONLY}"; then
			echo "[build_alpine] Required release package ${pkg} missing from ${repo}" >&2
			return 1
		fi
		echo "[build_alpine] Warning: could not resolve ${pkg} in ${repo}" >&2
		return 0
	fi
	local apk_file="${pkg}-${ver}.apk"
	echo "[build_alpine] Installing Alpine package ${apk_file}..."
	curl -fsSL "${ALPINE_MIRROR}/${repo}/${ALPINE_ARCH}/${apk_file}" -o "${WORK_DIR}/${apk_file}"
	tar -xzf "${WORK_DIR}/${apk_file}" -C "${ROOTFS_DIR}" 2>/dev/null || true
	if "${BASE_ONLY}"; then
		record_index_package "$repo" "$index_file" "$pkg"
	fi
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
if ! "${BASE_ONLY}"; then
	# Keep both local detection and cleanup in sync with the embedded agent registry.
	python3 - "${REPO_ROOT}/internal/agent/registry.json" > "${WORK_DIR}/agents.tsv" <<'PYREG'
import json, sys

with open(sys.argv[1]) as registry:
    for agent in json.load(registry)["agents"]:
        binaries = sorted({entry["binary"] for entry in agent["distribution"]["files"]})
        print(agent["id"], agent["binary"], ",".join(binaries), sep="\t")
PYREG
	mkdir -p "${WORK_DIR}/agents/bin"
	while IFS=$'\t' read -r agent binary files; do
		if command -v "${binary}" >/dev/null 2>&1 || [[ ",${HARDSHELL_FORCE_AGENTS:-}," == *",${agent},"* ]]; then
			package_dir="$(cd "${REPO_ROOT}" && go run ./cmd/hardshell provision-agent "${agent}")"
			cp "${package_dir}/bin/"* "${WORK_DIR}/agents/bin/"
		fi
	done < "${WORK_DIR}/agents.tsv"
	for target in "${OUT_DIR}/toolchain" "${CACHE_DIR}/toolchain"; do
		mkdir -p "${target}/bin"
		while IFS=$'\t' read -r agent binary files; do
			IFS=, read -ra binaries <<< "${files}"
			for binary in "${binaries[@]}"; do
				rm -f "${target}/bin/${binary}"
			done
		done < "${WORK_DIR}/agents.tsv"
		cp -R "${WORK_DIR}/agents/bin/." "${target}/bin/"
	done
fi

# 6. Compile static Go /init binary into rootfs
echo "[build_alpine] Compiling static Linux /init (${GO_ARCH})..."
(
	cd "${REPO_ROOT}"
	CGO_ENABLED=0 GOOS=linux GOARCH="${GO_ARCH}" go build -trimpath -ldflags="-s -w" -o "${ROOTFS_DIR}/init" ./guest/init
)
chmod 0755 "${ROOTFS_DIR}/init"
mkdir -p "${ROOTFS_DIR}/workspace" "${ROOTFS_DIR}/opt/hardshell" "${ROOTFS_DIR}/proc" "${ROOTFS_DIR}/sys" "${ROOTFS_DIR}/dev" "${ROOTFS_DIR}/dev/pts" "${ROOTFS_DIR}/tmp" "${ROOTFS_DIR}/root"

# 7. Package initramfs.cpio.gz with root:root ownership
echo "[build_alpine] Packaging initramfs.cpio.gz..."
(
	cd "${ROOTFS_DIR}"
	find . -print0 | cpio --null -o -H newc -R 0:0 2>/dev/null | gzip -1 > "${OUT_DIR}/initramfs.cpio.gz"
)

if "${BASE_ONLY}"; then
	{
		printf '# Alpine %s %s %s\n' "${ALPINE_BRANCH}" "${ALPINE_ARCH}" "${MINIROOTFS_FILE}"
		printf 'repository\tpackage\tversion\tlicense\torigin\tcommit\n'
		LC_ALL=C sort -u "${WORK_DIR}/packages.tsv"
	} > "${OUT_DIR}/alpine-packages.tsv"
	exit 0
fi

# 8. Populate ~/.cache/hardshell/images
cp "${OUT_DIR}/vmlinuz" "${CACHE_DIR}/vmlinuz"
cp "${OUT_DIR}/initramfs.cpio.gz" "${CACHE_DIR}/initramfs.cpio.gz"

echo "[build_alpine] Success!"
echo "  Kernel:    ${OUT_DIR}/vmlinuz ($(du -h "${OUT_DIR}/vmlinuz" | awk '{print $1}'))"
echo "  Initramfs: ${OUT_DIR}/initramfs.cpio.gz ($(du -h "${OUT_DIR}/initramfs.cpio.gz" | awk '{print $1}'))"
echo "  Toolchain: ${CACHE_DIR}/toolchain/bin ($(ls -1 "${CACHE_DIR}/toolchain/bin" 2>/dev/null | tr '\n' ' '))"
echo "  Cached at: ${CACHE_DIR}/"
