"""Build the Alpine guest for source installs or release packaging."""

import argparse
import gzip
import hashlib
import json
import os
import platform
import re
import shutil
import subprocess
import sys
import tempfile
import zlib
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parent.parent
ALPINE_BRANCH = "v3.25"
ALPINE_MIRROR = f"https://dl-cdn.alpinelinux.org/alpine/{ALPINE_BRANCH}"
ARCHITECTURES = {
    "arm64": ("aarch64", "arm64"),
    "aarch64": ("aarch64", "arm64"),
    "x86_64": ("x86_64", "amd64"),
    "amd64": ("x86_64", "amd64"),
}
PACKAGES = {
    "main": (
        "ca-certificates-bundle", "libgcc", "libstdc++", "ncurses-terminfo-base",
        "libncursesw", "readline", "bash", "brotli-libs", "c-ares", "libunistring",
        "libidn2", "nghttp2-libs", "libpsl", "zstd-libs", "libcurl", "curl",
        "libexpat", "pcre2", "git",
    ),
    "community": ("ripgrep",),
}
KERNEL_MODULE_DIRS = (
    "kernel/fs/fuse", "kernel/drivers/virtio", "kernel/drivers/block",
    "kernel/drivers/char/hw_random", "kernel/drivers/net", "kernel/net/core",
    "kernel/net/packet",
)


def log(message):
    print(f"[build_alpine] {message}", flush=True)


def fetch(path, destination):
    subprocess.run(["curl", "-fsSL", f"{ALPINE_MIRROR}/{path}",
                    "-o", destination], check=True)
    return destination


def fetch_minirootfs(work, arch):
    releases = f"releases/{arch}"
    metadata = fetch(f"{releases}/latest-releases.yaml", work / "latest-releases.yaml")
    for record in re.split(r"(?m)^-(?:[ \t]+|$)", metadata.read_text()):
        fields = dict(line.strip().split(": ", 1) for line in record.splitlines()
                      if ": " in line)
        if fields.get("flavor") == "alpine-minirootfs":
            name, expected = fields["file"], fields["sha256"]
            if Path(name).name != name or not re.fullmatch(r"[a-fA-F0-9]{64}", expected):
                raise ValueError("invalid Alpine minirootfs metadata")
            log(f"Downloading {name}")
            archive = fetch(f"{releases}/{name}", work / name)
            digest = hashlib.sha256()
            with archive.open("rb") as stream:
                for block in iter(lambda: stream.read(1024 * 1024), b""):
                    digest.update(block)
            if digest.hexdigest() != expected.lower():
                raise ValueError(f"SHA-256 mismatch for {name}")
            return archive
    raise ValueError("Alpine minirootfs not found in latest-releases.yaml")


def apk_records(text):
    for record in text.strip().split("\n\n"):
        if record:
            yield dict(line.split(":", 1) for line in record.splitlines() if ":" in line)


def fetch_index(work, repository, arch):
    index = fetch(f"{repository}/{arch}/APKINDEX.tar.gz", work / f"APKINDEX.{repository}.tar.gz")
    text = subprocess.check_output(["tar", "-xzOf", index, "APKINDEX"], text=True)
    packages = {}
    for record in apk_records(text):
        packages.setdefault(record["P"], record)
    return packages


def inventory_row(repository, record):
    keys = ("P", "V", "L", "o", "c")
    if any(not record.get(key) for key in keys):
        raise ValueError(f"incomplete Alpine package metadata for {record.get('P', repository)}")
    return "\t".join((repository, *(record[key] for key in keys)))


def fetch_apk(work, repository, arch, record):
    name = f"{record['P']}-{record['V']}.apk"
    log(f"Downloading {name}")
    return fetch(f"{repository}/{arch}/{name}", work / name)


def extract_apk(archive, directory, *members):
    # Keep the existing tar handling of Alpine's concatenated APK archives.
    subprocess.run(["tar", "-xzf", archive, "-C", directory, *members],
                   stderr=subprocess.DEVNULL)


def assemble_kernel(work, output, rootfs, arch, record):
    archive = fetch_apk(work, "main", arch, record)
    extracted = work / "kernel"
    extracted.mkdir()
    extract_apk(archive, extracted, "boot/vmlinuz-virt", "lib/modules")
    raw = extracted / "boot/vmlinuz-virt"
    if arch == "aarch64":
        image = raw.read_bytes()
        if image[0x38:0x3c] != b"ARMd":
            offset = image.find(b"\x1f\x8b\x08")
            if offset < 0:
                raise ValueError("no embedded gzip stream in vmlinuz-virt")
            image = zlib.decompressobj(16 + zlib.MAX_WBITS).decompress(image[offset:])
            if image[0x38:0x3c] != b"ARMd":
                raise ValueError("decompressed vmlinuz-virt lacks ARM64 Linux Image magic")
        (output / "vmlinuz").write_bytes(image)
    else:
        shutil.copyfile(raw, output / "vmlinuz")

    version = next((path for path in (extracted / "lib/modules").glob("*") if path.is_dir()), None)
    if version is not None:
        modules = rootfs / "lib/modules" / version.name
        modules.mkdir(parents=True, exist_ok=True)
        for metadata in version.glob("modules.*"):
            shutil.copy2(metadata, modules, follow_symlinks=False)
        for relative in KERNEL_MODULE_DIRS:
            if (version / relative).is_dir():
                shutil.copytree(version / relative, modules / relative,
                                symlinks=True, dirs_exist_ok=True)


def install_packages(work, rootfs, arch, indexes, base_only):
    inventory = []
    for repository, names in PACKAGES.items():
        for name in names:
            record = indexes[repository].get(name)
            if not record or not record.get("V"):
                message = f"could not resolve {name} in {repository}"
                if base_only:
                    raise ValueError(message)
                log(f"Warning: {message}")
                continue
            extract_apk(fetch_apk(work, repository, arch, record), rootfs)
            if base_only:
                inventory.append(inventory_row(repository, record))
            for pattern in (".PKGINFO", ".SIGN.*", ".post-install", ".pre-install", ".trigger"):
                for path in rootfs.glob(pattern):
                    path.unlink()
    return inventory


def provision_agents(output):
    registry = json.loads((REPO_ROOT / "internal/agent/registry.json").read_text())
    forced = os.environ.get("HARDSHELL_FORCE_AGENTS", "").split(",")
    binaries = output / "toolchain/bin"
    binaries.mkdir(parents=True)
    for agent in registry["agents"]:
        if shutil.which(agent["binary"]) or agent["id"] in forced:
            package = subprocess.check_output(
                ["go", "run", "./cmd/hardshell", "provision-agent", agent["id"]],
                cwd=REPO_ROOT, text=True,
            ).strip()
            for binary in (Path(package) / "bin").iterdir():
                shutil.copy2(binary, binaries)


def pack_initramfs(rootfs, destination):
    with subprocess.Popen(["find", ".", "-print0"], cwd=rootfs, stdout=subprocess.PIPE) as paths:
        with subprocess.Popen(["cpio", "--null", "-o", "-H", "newc", "-R", "0:0"],
                              cwd=rootfs, stdin=paths.stdout, stdout=subprocess.PIPE) as archive:
            paths.stdout.close()
            with archive.stdout, destination.open("wb") as file:
                with gzip.GzipFile(filename="", fileobj=file, mode="wb", compresslevel=1, mtime=0) as compressed:
                    shutil.copyfileobj(archive.stdout, compressed)
        if archive.returncode or paths.wait():
            raise ValueError("could not pack guest initramfs")


def build(work, output, arch, go_arch, base_only):
    minirootfs = fetch_minirootfs(work, arch)
    indexes = {repository: fetch_index(work, repository, arch) for repository in PACKAGES}
    rootfs = work / "rootfs"
    rootfs.mkdir()
    subprocess.run(["tar", "-xzf", minirootfs, "-C", rootfs], check=True)
    kernel = indexes["main"]["linux-virt"]
    inventory = []
    if base_only:
        records = apk_records((rootfs / "lib/apk/db/installed").read_text())
        inventory = [inventory_row("main", record) for record in records]
        inventory.append(inventory_row("main", kernel))
    added = install_packages(work, rootfs, arch, indexes, base_only)
    assemble_kernel(work, output, rootfs, arch, kernel)
    if not base_only:
        provision_agents(output)

    log(f"Compiling static Linux /init ({go_arch})")
    env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH=go_arch)
    subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w",
                    "-o", rootfs / "init", "./guest/init"], cwd=REPO_ROOT, env=env, check=True)
    (rootfs / "init").chmod(0o755)
    for name in ("workspace", "opt/hardshell", "proc", "sys", "dev/pts", "tmp", "root"):
        (rootfs / name).mkdir(parents=True, exist_ok=True)

    log("Packaging initramfs.cpio.gz")
    pack_initramfs(rootfs, output / "initramfs.cpio.gz")
    if base_only:
        header = f"# Alpine {ALPINE_BRANCH} {arch} {minirootfs.name}\n"
        columns = "repository\tpackage\tversion\tlicense\torigin\tcommit\n"
        rows = "".join(f"{row}\n" for row in sorted(set(inventory + added)))
        (output / "alpine-packages.tsv").write_text(header + columns + rows)


def publish(staging):
    """Validate a source build and atomically replace the selection pointer."""
    builds = staging.parent
    root = builds.parent
    generation = builds / ("build-" + staging.name.removeprefix(".staging-"))
    for path in (staging / "vmlinuz", staging / "initramfs.cpio.gz"):
        if not path.is_file() or path.stat().st_size == 0:
            raise ValueError(f"missing or empty guest image: {path}")
    if not (staging / "toolchain/bin").is_dir():
        raise ValueError("missing guest toolchain directory")
    with gzip.open(staging / "initramfs.cpio.gz", "rb") as image:
        while image.read(1024 * 1024):
            pass

    with tempfile.TemporaryDirectory(prefix=".publish-", dir=root) as temporary:
        pointer = Path(temporary) / "current"
        pointer.symlink_to(generation.relative_to(root))
        staging.rename(generation)
        os.replace(pointer, root / "current")
    return generation


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-only", metavar="OUT_DIR", type=Path)
    args = parser.parse_args()
    machine = platform.machine()
    if machine not in ARCHITECTURES:
        raise ValueError(f"unsupported host architecture: {machine}")
    arch, go_arch = ARCHITECTURES[machine]
    log(f"Targeting Alpine {ALPINE_BRANCH} ({arch}, GOARCH={go_arch})")

    with tempfile.TemporaryDirectory(prefix="hardshell-alpine-build.") as work:
        if args.base_only is not None:
            output = args.base_only
            output.mkdir(parents=True, exist_ok=True)
            (output / "alpine-packages.tsv").unlink(missing_ok=True)
            build(Path(work), output, arch, go_arch, base_only=True)
        else:
            builds = Path.home() / ".cache/hardshell/images/builds"
            builds.mkdir(parents=True, exist_ok=True)
            with tempfile.TemporaryDirectory(prefix=".staging-", dir=builds) as staging:
                build(Path(work), Path(staging), arch, go_arch, base_only=False)
                output = publish(Path(staging))
    log(f"Guest files ready in {output}")


if __name__ == "__main__":
    try:
        main()
    except (OSError, EOFError, ValueError, KeyError, subprocess.SubprocessError, zlib.error) as error:
        sys.exit(f"[build_alpine] {error}")
