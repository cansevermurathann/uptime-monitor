"""Verify a downloaded container archive before handing it to Docker."""
import argparse
import hashlib
import pathlib
import re

ARCHIVE_NAME = "uptime-monitor_linux_amd64_docker.tar.gz"
MANIFEST_NAME = "SHA256SUMS"


def verify_archive(directory):
    directory = pathlib.Path(directory)
    if {entry.name for entry in directory.iterdir()} != {ARCHIVE_NAME, MANIFEST_NAME}:
        raise ValueError("artifact must contain exactly the image archive and SHA256SUMS")
    archive, manifest = directory / ARCHIVE_NAME, directory / MANIFEST_NAME
    if any(path.is_symlink() or not path.is_file() for path in (archive, manifest)):
        raise ValueError("artifact entries must be regular files, not symlinks")
    with manifest.open("rb") as stream:
        contents = stream.read(257)
    match = re.fullmatch(
        rb"([0-9a-f]{64})  " + re.escape(ARCHIVE_NAME.encode("ascii")) + rb"\n", contents
    )
    if not match:
        raise ValueError("SHA256SUMS must name exactly the expected image archive")
    digest = hashlib.sha256()
    with archive.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    if digest.hexdigest().encode("ascii") != match[1]:
        raise ValueError("SHA256 mismatch: container archive was changed or corrupted")
    return archive


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=pathlib.Path)
    args = parser.parse_args()
    try:
        archive = verify_archive(args.directory)
    except (OSError, ValueError) as error:
        parser.exit(2, f"artifact verification failed: {error}\n")
    print(f"SHA256 verified: {archive.name}")


if __name__ == "__main__":
    main()
