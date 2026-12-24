import datetime as dt
import json
import tempfile
import unittest
from pathlib import Path

import backup_ops


class BackupOpsTests(unittest.TestCase):
    def test_checksum_manifest_and_latest_receipt_roundtrip(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            backup_dir = Path(tmp)
            snap_dir = backup_dir / "snap-1"
            snap_dir.mkdir(parents=True)
            dump_path = snap_dir / "db.dump"
            dump_path.write_bytes(b"PGDMP-synthetic-backup-bytes")

            manifest = backup_ops.write_checksum_manifest(dump_path)
            digest = backup_ops.verify_checksum_manifest(dump_path, manifest)
            self.assertEqual(len(digest), 64)

            receipt = backup_ops.build_receipt(
                dump_path=dump_path,
                sha256=digest,
                schema="031.sql",
                revision="abc1234",
                restore_verified=True,
                counts={"users": 2, "sources": 40},
                verified_at=dt.datetime(2026, 12, 24, 4, 0, 0, tzinfo=dt.timezone.utc),
            )
            latest = backup_ops.write_latest_receipt(backup_dir, receipt)
            saved = json.loads(latest.read_text(encoding="utf-8"))
            self.assertEqual(saved["schema"], "031.sql")
            self.assertEqual(saved["sha256"], digest)
            self.assertTrue(saved["restore_verified"])
            self.assertEqual(saved["counts"], {"users": 2, "sources": 40})

            self.assertEqual(backup_ops.cmd_check(backup_dir), 0)

    def test_tampered_dump_fails_checksum_verification(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            backup_dir = Path(tmp)
            dump_path = backup_dir / "db.dump"
            dump_path.write_bytes(b"original-bytes")
            digest = backup_ops.compute_sha256(dump_path)
            backup_ops.write_checksum_manifest(dump_path)
            receipt = backup_ops.build_receipt(
                dump_path=dump_path,
                sha256=digest,
                schema="031.sql",
                revision="abc1234",
                restore_verified=True,
                counts={"users": 1},
            )
            backup_ops.write_latest_receipt(backup_dir, receipt)

            dump_path.write_bytes(b"tampered-bytes")
            with self.assertRaises(ValueError):
                backup_ops.verify_checksum_manifest(dump_path)
            with self.assertRaises(ValueError):
                backup_ops.cmd_check(backup_dir)

    def test_find_latest_dump_picks_newest_file(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            backup_dir = Path(tmp)
            older = backup_dir / "a" / "old.dump"
            newer = backup_dir / "b" / "new.dump"
            older.parent.mkdir()
            newer.parent.mkdir()
            older.write_bytes(b"old")
            newer.write_bytes(b"new")
            import os

            os.utime(older, (1000, 1000))
            os.utime(newer, (2000, 2000))
            self.assertEqual(backup_ops.find_latest_dump(backup_dir), newer)


if __name__ == "__main__":
    unittest.main()
