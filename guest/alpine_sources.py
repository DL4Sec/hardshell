"""Collect the exact Alpine recipes and checked source files for a release guest."""

import csv
import hashlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path


def fetch(url, destination):
    return subprocess.run(
        ["curl", "-fsSL", "--proto", "=https", "--retry", "2",
         "-o", str(destination), url],
        check=False,
    ).returncode == 0


def sha512(path):
    with path.open("rb") as stream:
        digest = hashlib.sha512()
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def collect_recipe(branch, repository, origin, commit, root):
    folder = root / repository / origin / commit
    folder.mkdir(parents=True)
    recipe = folder / "aports.tar.gz"
    url = ("https://gitlab.alpinelinux.org/api/v4/projects/alpine%2Faports/"
           f"repository/archive.tar.gz?sha={commit}&path={repository}%2F{origin}")
    if not fetch(url, recipe):
        raise ValueError(f"could not fetch recipe for {origin} at {commit}")

    with tarfile.open(recipe) as archive:
        prefix = next(
            name.removesuffix("/APKBUILD") for name in archive.getnames()
            if name.endswith(f"/{repository}/{origin}/APKBUILD")
        )
        apkbuild = archive.extractfile(f"{prefix}/APKBUILD").read().decode()
        checksums = re.search(r'^sha512sums="([^"]*)"', apkbuild, re.MULTILINE)
        if not checksums and re.search(r'^source=', apkbuild, re.MULTILINE):
            raise ValueError(f"missing source checksums in {origin}")
        if not checksums:
            return

        for line in checksums[1].strip().splitlines():
            digest, name = line.split()
            if not re.fullmatch(r"[a-f0-9]{128}", digest) or not re.fullmatch(r"[\w.+@~-]+", name):
                raise ValueError(f"invalid source checksum entry in {origin}")
            try:
                local = archive.getmember(f"{prefix}/{name}")
            except KeyError:
                local = None
            if local and local.isfile():
                if hashlib.sha512(archive.extractfile(local).read()).hexdigest() != digest:
                    raise ValueError(f"recipe checksum mismatch for {origin}/{name}")
                continue
            destination = folder / "distfiles" / name
            destination.parent.mkdir(exist_ok=True)
            mirror = "https://distfiles.alpinelinux.org/distfiles"
            for directory in (branch, "edge"):
                if fetch(f"{mirror}/{directory}/{name}", destination) and sha512(destination) == digest:
                    break
            else:
                raise ValueError(f"no matching Alpine distfile for {origin}/{name}")


def main(manifest, output):
    with manifest.open() as stream:
        branch = stream.readline().split()[2]
        packages = list(csv.DictReader(stream, delimiter="\t"))
    if not re.fullmatch(r"v\d+\.\d+", branch) or not packages:
        raise ValueError("invalid Alpine package inventory")
    recipes = sorted({(row["repository"], row["origin"], row["commit"]) for row in packages})
    with tempfile.TemporaryDirectory(dir=output.parent) as temp:
        root = Path(temp)
        sources = root / "sources"
        sources.mkdir()
        shutil.copyfile(manifest, sources / manifest.name)
        for repository, origin, commit in recipes:
            if (repository not in ("main", "community")
                    or not re.fullmatch(r"[\w.+-]+", origin)
                    or not re.fullmatch(r"[a-f0-9]{40}", commit)):
                raise ValueError(f"invalid Alpine recipe reference for {origin}")
            print(f"Collecting Alpine sources for {origin}", flush=True)
            collect_recipe(branch, repository, origin, commit, sources)
        archive = root / output.name
        with tarfile.open(archive, "w:gz", compresslevel=1) as bundle:
            bundle.add(sources, arcname="alpine-sources")
        archive.replace(output)


if __name__ == "__main__":
    try:
        main(Path(sys.argv[1]), Path(sys.argv[2]))
    except (OSError, ValueError, StopIteration, KeyError, tarfile.TarError) as error:
        sys.exit(f"alpine sources: {error}")
