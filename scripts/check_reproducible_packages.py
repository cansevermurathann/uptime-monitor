"""Rebuild native packages in isolated local Git checkouts and compare every byte."""

import argparse
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

PACKAGE_NAMES = (
    "uptime-monitor_linux_amd64.tar.gz",
    "uptime-monitor_windows_amd64.zip",
    "SHA256SUMS",
)


def compare_packages(first, second):
    """Compare complete files, without trusting size, timestamps or manifests."""
    for folder in (first, second):
        if {item.name for item in folder.iterdir()} != set(PACKAGE_NAMES):
            raise ValueError("unexpected package inventory")
        for name in PACKAGE_NAMES:
            path = folder / name
            if path.is_symlink() or not path.is_file():
                raise ValueError("packages must be regular files")
    for name in PACKAGE_NAMES:
        with (first / name).open("rb") as left, (second / name).open("rb") as right:
            while True:
                left_chunk = left.read(1024 * 1024)
                right_chunk = right.read(1024 * 1024)
                if left_chunk != right_chunk:
                    raise ValueError(f"package bytes differ: {name}")
                if not left_chunk:
                    break


def controlled_environment(environ):
    excluded = {
        "GOOS", "GOARCH", "GOAMD64", "CGO_ENABLED", "GOFLAGS", "GOWORK",
        "GOENV", "GOROOT", "GOTOOLCHAIN", "GOPROXY", "GOCACHE",
        "GOMODCACHE", "GOTMPDIR",
    }
    env = {key: value for key, value in environ.items() if key.upper() not in excluded}
    env.update(
        CGO_ENABLED="0", GOFLAGS="", GOWORK="off", GOENV="off",
        GOTOOLCHAIN="local", GOPROXY="off",
    )
    return env


def command(arguments, cwd, env=None, timeout=30):
    result = subprocess.run(
        arguments, cwd=cwd, env=env, text=True, capture_output=True,
        check=True, timeout=timeout,
    )
    return result.stdout


def verify_rebuilds(root, go, reference=None):
    # Clone committed source only; never copy untracked files or local secrets.
    for arguments in (
        ["git", "diff", "--quiet"],
        ["git", "diff", "--cached", "--quiet"],
    ):
        if subprocess.run(arguments, cwd=root, check=False).returncode != 0:
            raise ValueError("commit tracked source changes before rebuilding")
    revision = command(["git", "rev-parse", "--verify", "HEAD"], root).strip()
    env = controlled_environment(os.environ)
    print(command([go, "version"], root, env=env).strip(), flush=True)
    print(f"Rebuilding committed revision {revision}", flush=True)
    with tempfile.TemporaryDirectory(prefix="uptime-repro-") as temporary:
        work = pathlib.Path(temporary)
        outputs = []
        for index, name in enumerate(("source-one", "source two with spaces"), 1):
            source = work / name
            command(
                ["git", "clone", "--quiet", "--no-hardlinks", "--no-checkout", str(root), str(source)],
                root,
            )
            command(["git", "checkout", "--quiet", "--detach", revision], source)
            if index == 2:
                # Vary tracked file timestamps as well as source/build paths.
                tracked = command(["git", "ls-files", "-z"], source).split("\x00")
                for relative in filter(None, tracked):
                    path = source / relative
                    if path.is_file() and not path.is_symlink():
                        os.utime(path, (946684800, 946684800))
            build_env = env.copy()
            for variable, suffix in (
                ("GOCACHE", "cache"), ("GOMODCACHE", "modules"), ("GOTMPDIR", "temporary"),
            ):
                directory = work / f"{suffix}-{index}"
                directory.mkdir()
                build_env[variable] = str(directory)
            output = work / f"packages-{index}"
            print(f"Cold build {index}: distinct source path, caches and temporary directory", flush=True)
            command(
                [go, "run", "./cmd/dist", "-out", str(output)],
                source, env=build_env, timeout=360,
            )
            outputs.append(output)
        compare_packages(outputs[0], outputs[1])
        print("Both cold builds produced byte-identical Linux TAR.GZ, Windows ZIP and SHA256SUMS", flush=True)
        if reference is not None:
            compare_packages(outputs[0], reference)
            print("Both rebuilds match the actual distribution artifact byte-for-byte", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=shutil.which("go"), help="installed Go executable")
    parser.add_argument("--reference", type=pathlib.Path, help="downloaded native package artifact directory")
    args = parser.parse_args()
    if args.go is None:
        parser.error("install the documented Go toolchain or supply --go")
    root = pathlib.Path(__file__).resolve().parents[1]
    try:
        go = str(pathlib.Path(args.go).resolve(strict=True))
        reference = args.reference.resolve(strict=True) if args.reference is not None else None
        verify_rebuilds(root, go, reference)
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(f"Reproducibility verification failed: {error}", file=sys.stderr)
        if isinstance(error, subprocess.CalledProcessError):
            print(error.stderr, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
