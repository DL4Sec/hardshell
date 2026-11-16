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
mkdir -p "${OUT_DIR}" "${CACHE_DIR}"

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

# 2. Resolve and download linux-virt APK
echo "[build_alpine] Resolving linux-virt package version..."
APKINDEX_TAR="${WORK_DIR}/APKINDEX.tar.gz"
curl -fsSL "${ALPINE_MIRROR}/main/${ALPINE_ARCH}/APKINDEX.tar.gz" -o "${APKINDEX_TAR}"
LINUX_VIRT_VER="$(tar -xzO -f "${APKINDEX_TAR}" APKINDEX | awk '/^P:linux-virt$/{flag=1; next} flag && /^V:/ && !done {sub(/^V:/, ""); print; done=1} /^$/{flag=0}')"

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

# 4. Assemble rootfs directory
ROOTFS_DIR="${WORK_DIR}/rootfs"
mkdir -p "${ROOTFS_DIR}"
tar -xzf "${WORK_DIR}/${MINIROOTFS_FILE}" -C "${ROOTFS_DIR}"

# Copy essential kernel modules (fuse, virtiofs, virtio-rng, virtio_net, vsock)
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
		"kernel/net/vmw_vsock"; do
		if [[ -d "${KVER_DIR}/${rel_dir}" ]]; then
			mkdir -p "${DEST_MOD_DIR}/$(dirname "${rel_dir}")"
			cp -a "${KVER_DIR}/${rel_dir}" "${DEST_MOD_DIR}/${rel_dir}"
		fi
	done
fi

# 5. Compile static Go /init binary into rootfs
echo "[build_alpine] Compiling static Linux /init (${GO_ARCH})..."
(
	cd "${REPO_ROOT}"
	CGO_ENABLED=0 GOOS=linux GOARCH="${GO_ARCH}" go build -trimpath -ldflags="-s -w" -o "${ROOTFS_DIR}/init" ./guest/init
)
chmod 0755 "${ROOTFS_DIR}/init"
mkdir -p "${ROOTFS_DIR}/workspace" "${ROOTFS_DIR}/proc" "${ROOTFS_DIR}/sys" "${ROOTFS_DIR}/dev" "${ROOTFS_DIR}/tmp"

# 6. Package initramfs.cpio.gz with root:root ownership
echo "[build_alpine] Packaging initramfs.cpio.gz..."
(
	cd "${ROOTFS_DIR}"
	find . -print0 | cpio --null -o -H newc -R 0:0 2>/dev/null | gzip -1 > "${OUT_DIR}/initramfs.cpio.gz"
)

# 7. Populate ~/.cache/agentbox/images
cp "${OUT_DIR}/vmlinuz" "${CACHE_DIR}/vmlinuz"
cp "${OUT_DIR}/initramfs.cpio.gz" "${CACHE_DIR}/initramfs.cpio.gz"

echo "[build_alpine] Success!"
echo "  Kernel:    ${OUT_DIR}/vmlinuz ($(du -h "${OUT_DIR}/vmlinuz" | awk '{print $1}'))"
echo "  Initramfs: ${OUT_DIR}/initramfs.cpio.gz ($(du -h "${OUT_DIR}/initramfs.cpio.gz" | awk '{print $1}'))"
echo "  Cached at: ${CACHE_DIR}/"
