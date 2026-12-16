"""Unit tests for the strict pre-load checksum gate; no Docker required."""
import hashlib
import pathlib
import tempfile
import unittest
from unittest import mock

import test_container

from container_artifact import ARCHIVE_NAME, verify_archive


class ContainerArtifactTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name)
        self.archive = self.root / ARCHIVE_NAME
        self.archive.write_bytes(b"synthetic archive bytes for checksum testing")
        self.manifest = self.root / "SHA256SUMS"
        self.manifest.write_text(
            hashlib.sha256(self.archive.read_bytes()).hexdigest() + "  " + ARCHIVE_NAME + "\n",
            encoding="ascii",
        )

    def test_valid_artifact(self):
        self.assertEqual(verify_archive(self.root), self.archive)

    def test_modified_archive(self):
        with self.archive.open("ab") as stream:
            stream.write(b"tampered")
        with self.assertRaisesRegex(ValueError, "SHA256 mismatch"):
            verify_archive(self.root)

    def test_missing_and_extra_entries(self):
        self.archive.unlink()
        with self.assertRaises(ValueError):
            verify_archive(self.root)
        self.archive.write_bytes(b"restored")
        (self.root / "unexpected").touch()
        with self.assertRaises(ValueError):
            verify_archive(self.root)

    def test_manifest_cannot_select_other_files(self):
        for text in (
            "0" * 64 + "  ../../other-file\n",
            self.manifest.read_text() * 2,
            "0" * 64 + "  " + ARCHIVE_NAME + "\nextra\n",
            "0" * 64 + " *" + ARCHIVE_NAME + "\n",
            "x" * 300,
        ):
            with self.subTest(text_length=len(text)):
                self.manifest.write_text(text, encoding="ascii")
                with self.assertRaisesRegex(ValueError, "must name exactly"):
                    verify_archive(self.root)

    def test_symlink_entries_are_rejected(self):
        for target in (self.archive, self.manifest):
            with self.subTest(entry=target.name):
                saved = target.read_bytes()
                target.unlink()
                outside = self.root.parent / (self.root.name + "-outside")
                try:
                    outside.write_bytes(saved)
                    target.symlink_to(outside)
                    with self.assertRaisesRegex(ValueError, "regular files"):
                        verify_archive(self.root)
                finally:
                    target.unlink(missing_ok=True)
                    outside.unlink(missing_ok=True)
                    target.write_bytes(saved)

    def test_corruption_is_rejected_before_any_docker_command(self):
        self.archive.write_bytes(b"tampered")
        arguments = ["test_container.py", "--revision", "0" * 40,
                     "--artifact-directory", str(self.root)]
        with mock.patch("sys.argv", arguments), mock.patch.object(test_container, "run") as docker:
            with self.assertRaisesRegex(ValueError, "SHA256 mismatch"):
                test_container.main()
            docker.assert_not_called()

    def test_directory_entry_is_rejected(self):
        self.archive.unlink()
        self.archive.mkdir()
        with self.assertRaisesRegex(ValueError, "regular files"):
            verify_archive(self.root)


if __name__ == "__main__":
    unittest.main()
