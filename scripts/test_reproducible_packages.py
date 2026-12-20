"""Negative controls for the independent native-package comparison gate."""

import os
import pathlib
import tempfile
import unittest

from check_reproducible_packages import PACKAGE_NAMES, compare_packages, controlled_environment


class PackageComparisonTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = pathlib.Path(self.temporary.name)
        self.first = self.root / "first"
        self.second = self.root / "second"
        for folder in (self.first, self.second):
            folder.mkdir()
            for name in PACKAGE_NAMES:
                (folder / name).write_bytes(b"synthetic package fixture\n")
                os.utime(folder / name, (946684800, 946684800))

    def test_identical_bytes_are_accepted_despite_different_mtimes(self):
        for path in self.second.iterdir():
            os.utime(path, (1577836800, 1577836800))
        compare_packages(self.first, self.second)

    def test_each_file_is_compared_even_with_same_size_and_mtime(self):
        for name in PACKAGE_NAMES:
            with self.subTest(name=name):
                path = self.second / name
                before = path.read_bytes()
                path.write_bytes(b"X" + before[1:])
                os.utime(path, (946684800, 946684800))
                with self.assertRaisesRegex(ValueError, "package bytes differ"):
                    compare_packages(self.first, self.second)
                path.write_bytes(before)
                os.utime(path, (946684800, 946684800))

    def test_later_chunk_and_trailing_bytes_are_compared(self):
        name = PACKAGE_NAMES[0]
        data = b"a" * (1024 * 1024) + b"tail"
        (self.first / name).write_bytes(data)
        (self.second / name).write_bytes(data[:-1] + b"X")
        with self.assertRaisesRegex(ValueError, "package bytes differ"):
            compare_packages(self.first, self.second)
        (self.second / name).write_bytes(data[:-1])
        with self.assertRaisesRegex(ValueError, "package bytes differ"):
            compare_packages(self.first, self.second)
        (self.second / name).write_bytes(data + b"X")
        with self.assertRaisesRegex(ValueError, "package bytes differ"):
            compare_packages(self.first, self.second)

    def test_missing_and_extra_entries_are_rejected(self):
        path = self.second / PACKAGE_NAMES[0]
        path.unlink()
        with self.assertRaisesRegex(ValueError, "inventory"):
            compare_packages(self.first, self.second)
        path.write_bytes(b"synthetic package fixture\n")
        (self.second / "unexpected.txt").write_bytes(b"not a package")
        with self.assertRaisesRegex(ValueError, "inventory"):
            compare_packages(self.first, self.second)

    def test_directory_cannot_replace_a_package(self):
        path = self.second / PACKAGE_NAMES[0]
        path.unlink()
        path.mkdir()
        with self.assertRaisesRegex(ValueError, "regular files"):
            compare_packages(self.first, self.second)

    def test_symlink_cannot_substitute_identical_bytes(self):
        path = self.second / PACKAGE_NAMES[0]
        path.unlink()
        try:
            path.symlink_to(self.first / PACKAGE_NAMES[0])
        except (OSError, NotImplementedError):
            self.skipTest("host cannot create symlinks")
        with self.assertRaisesRegex(ValueError, "regular files"):
            compare_packages(self.first, self.second)

    def test_host_overrides_cannot_select_another_target_or_cache(self):
        original = {
            "GOOS": "windows", "GoArch": "arm64", "GOAMD64": "v3",
            "CGO_ENABLED": "1", "GOFLAGS": "-tags=synthetic",
            "GOWORK": "/synthetic/work", "GOENV": "/synthetic/env",
            "GOROOT": "/synthetic/sdk", "GOTOOLCHAIN": "auto",
            "GOPROXY": "https://example.invalid", "GOCACHE": "/shared/cache",
            "GOMODCACHE": "/shared/modules", "GOTMPDIR": "/shared/temp",
            "KEEP": "value",
        }
        env = controlled_environment(original)
        for name in ("GOOS", "GOARCH", "GOAMD64", "GOROOT", "GOCACHE", "GOMODCACHE", "GOTMPDIR"):
            self.assertNotIn(name, {key.upper() for key in env})
        self.assertEqual(env["GOTOOLCHAIN"], "local")
        self.assertEqual(env["GOPROXY"], "off")
        self.assertEqual(env["GOENV"], "off")
        self.assertEqual(env["GOFLAGS"], "")
        self.assertEqual(env["GOWORK"], "off")
        self.assertEqual(env["CGO_ENABLED"], "0")
        self.assertEqual(env["KEEP"], "value")
        self.assertEqual(original["GOTOOLCHAIN"], "auto")


if __name__ == "__main__":
    unittest.main()
