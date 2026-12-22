import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock

from database_backup import backup, validated_archive, Postgres


class BackupTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.pg = Mock()
        self.pg.dump.side_effect = lambda database, path: path.write_bytes(b"test archive content")

    def test_private_compose_selection(self):
        pg = Postgres("platform-private", False, "platform_admin", ".env.private",
                      ["compose.private.yml", "compose.private.bootstrap.yml"])
        self.assertEqual(pg.compose, ["docker", "compose", "-p", "platform-private",
                          "--env-file", ".env.private", "-f", "compose.private.yml",
                          "-f", "compose.private.bootstrap.yml"])
        self.assertEqual(pg.user, "platform_admin")

    def test_backup_manifest_and_permissions(self):
        archive = backup(self.pg, "platform", self.directory)
        self.assertEqual(validated_archive(archive), archive)
        if os.name == "posix":
            self.assertEqual(archive.stat().st_mode & 0o777, 0o600)
            self.assertEqual(archive.with_suffix(".dump.json").stat().st_mode & 0o777, 0o600)

    def test_same_size_corruption_detected(self):
        archive = backup(self.pg, "platform", self.directory)
        archive.write_bytes(b"x" * archive.stat().st_size)
        with self.assertRaisesRegex(ValueError, "SHA-256"):
            validated_archive(archive)

    def test_invalid_manifest_is_rejected(self):
        archive = backup(self.pg, "platform", self.directory)
        archive.with_suffix(".dump.json").write_text("[]")
        with self.assertRaises(ValueError):
            validated_archive(archive)

    def test_failed_dump_leaves_no_public_archive(self):
        def fail(database, path):
            path.write_bytes(b"incomplete")
            raise OSError("dump interrupted")
        self.pg.dump.side_effect = fail
        with self.assertRaises(OSError):
            backup(self.pg, "platform", self.directory)
        self.assertEqual(list(self.directory.iterdir()), [])

    def test_empty_dump_not_published(self):
        self.pg.dump.side_effect = lambda database, path: path.touch()
        with self.assertRaisesRegex(ValueError, "Empty"):
            backup(self.pg, "platform", self.directory)
        self.assertEqual(list(self.directory.iterdir()), [])


if __name__ == "__main__":
    unittest.main()
