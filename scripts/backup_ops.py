#!/usr/bin/env python3
"""Backup, checksum verification, and disposable PostgreSQL restore drill for Continuum."""

from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import json
import os
import re
import subprocess
import sys
from pathlib import Path
from typing import Any


ROOT = Path(__file__).resolve().parent.parent
DEFAULT_BACKUP_DIR = ROOT / ".continuum" / "backups"
TABLES_TO_COUNT = (
    "users",
    "connections",
    "sources",
    "memories",
    "tasks",
    "runs",
    "assistant_threads",
    "home_turns",
    "agent_memory_grants",
    "proactive_monitor",
)
IDENTIFIER_RE = re.compile(r"^[A-Za-z0-9_]+$")


def compute_sha256(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as fh:
        while True:
            chunk = fh.read(1 << 20)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def write_checksum_manifest(dump_path: Path) -> Path:
    digest = compute_sha256(dump_path)
    manifest_path = dump_path.parent / "SHA256SUMS"
    manifest_path.write_text(f"{digest}  {dump_path.name}\n", encoding="utf-8")
    os.chmod(manifest_path, 0o644)
    return manifest_path


def verify_checksum_manifest(dump_path: Path, manifest_path: Path | None = None) -> str:
    manifest = manifest_path or (dump_path.parent / "SHA256SUMS")
    if not manifest.is_file():
        raise FileNotFoundError(f"Checksum manifest missing: {manifest}")
    expected = ""
    for line in manifest.read_text(encoding="utf-8").splitlines():
        parts = line.strip().split()
        if len(parts) >= 2 and parts[1].lstrip("*") == dump_path.name:
            expected = parts[0].lower()
            break
    if not expected or len(expected) != 64:
        raise ValueError(f"Checksum entry for {dump_path.name} not found in {manifest}")
    actual = compute_sha256(dump_path)
    if actual != expected:
        raise ValueError(f"Checksum mismatch for {dump_path.name}: expected {expected}, got {actual}")
    return actual


def build_receipt(
    *,
    dump_path: Path,
    sha256: str,
    schema: str,
    revision: str,
    restore_verified: bool,
    counts: dict[str, int],
    backup_dir: Path | None = None,
    verified_at: dt.datetime | None = None,
    error: str = "",
) -> dict[str, Any]:
    ts = (verified_at or dt.datetime.now(dt.timezone.utc)).astimezone(dt.timezone.utc)
    file_ref = dump_path.name
    if backup_dir is not None:
        try:
            file_ref = str(dump_path.resolve().relative_to(backup_dir.resolve()))
        except ValueError:
            file_ref = dump_path.name
    return {
        "verified_at": ts.strftime("%Y-%m-%dT%H:%M:%SZ"),
        "schema": schema,
        "revision": revision,
        "sha256": sha256,
        "size_bytes": dump_path.stat().st_size if dump_path.exists() else 0,
        "restore_verified": restore_verified,
        "file": file_ref,
        "counts": counts,
        "error": error,
    }


def write_latest_receipt(backup_dir: Path, receipt: dict[str, Any]) -> Path:
    backup_dir.mkdir(parents=True, exist_ok=True)
    os.chmod(backup_dir, 0o755)
    latest_path = backup_dir / "latest.json"
    tmp_path = backup_dir / f".latest.{os.getpid()}.json"
    tmp_path.write_text(json.dumps(receipt, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    os.chmod(tmp_path, 0o644)
    tmp_path.replace(latest_path)
    return latest_path


def find_latest_dump(backup_dir: Path) -> Path:
    dumps = sorted(
        (p for p in backup_dir.rglob("*.dump") if p.is_file()),
        key=lambda p: p.stat().st_mtime,
        reverse=True,
    )
    if not dumps:
        raise FileNotFoundError(f"No .dump files found under {backup_dir}")
    return dumps[0]


def run_compose(args: list[str], *, input_bytes: bytes | None = None, capture: bool = True) -> subprocess.CompletedProcess[bytes]:
    cmd = ["docker", "compose", *args]
    res = subprocess.run(cmd, cwd=ROOT, input=input_bytes, capture_output=capture)
    if res.returncode != 0:
        stderr = (res.stderr or b"").decode("utf-8", errors="replace").strip()
        raise RuntimeError(f"Command {' '.join(cmd)} failed ({res.returncode}): {stderr}")
    return res


def current_git_revision() -> str:
    res = subprocess.run(["git", "rev-parse", "--short", "HEAD"], cwd=ROOT, capture_output=True, text=True)
    if res.returncode == 0 and res.stdout.strip():
        return res.stdout.strip()
    return "dev"


def query_db_metrics(db_name: str) -> tuple[str, dict[str, int]]:
    if not IDENTIFIER_RE.match(db_name):
        raise ValueError(f"Unsafe database name: {db_name}")
    select_parts = ["coalesce((SELECT max(version) FROM schema_migrations),'')"]
    for table in TABLES_TO_COUNT:
        select_parts.append(f"(SELECT count(*) FROM {table})")
    sql = "SELECT " + ",".join(select_parts) + ";"
    res = run_compose(["exec", "-T", "db", "psql", "-U", "continuum", "-d", db_name, "-t", "-A", "-F", "|", "-c", sql])
    line = res.stdout.decode("utf-8", errors="replace").strip().splitlines()[-1]
    fields = line.split("|")
    if len(fields) != 1 + len(TABLES_TO_COUNT):
        raise RuntimeError(f"Unexpected DB metrics output: {line!r}")
    schema = fields[0]
    counts = {table: int(fields[i + 1]) for i, table in enumerate(TABLES_TO_COUNT)}
    return schema, counts


def verify_dump_via_disposable_restore(dump_path: Path, expected_counts: dict[str, int] | None = None) -> tuple[str, dict[str, int]]:
    drill_db = f"continuum_restore_drill_{os.getpid()}"
    if not IDENTIFIER_RE.match(drill_db):
        raise ValueError(f"Invalid drill database name: {drill_db}")
    run_compose(["exec", "-T", "db", "psql", "-U", "continuum", "-d", "postgres", "-c", f"DROP DATABASE IF EXISTS {drill_db};"])
    run_compose(["exec", "-T", "db", "psql", "-U", "continuum", "-d", "postgres", "-c", f"CREATE DATABASE {drill_db} OWNER continuum;"])
    try:
        dump_bytes = dump_path.read_bytes()
        run_compose(["exec", "-T", "db", "pg_restore", "-U", "continuum", "-d", drill_db, "--no-owner", "--role=continuum"], input_bytes=dump_bytes)
        schema, restored_counts = query_db_metrics(drill_db)
        if not schema:
            raise RuntimeError("Restored database has no applied schema_migrations")
        if expected_counts is not None:
            for key, want in expected_counts.items():
                got = restored_counts.get(key)
                if got != want:
                    raise RuntimeError(f"Restore count mismatch for {key}: live={want}, restored={got}")
        return schema, restored_counts
    finally:
        subprocess.run(
            ["docker", "compose", "exec", "-T", "db", "psql", "-U", "continuum", "-d", "postgres", "-c", f"DROP DATABASE IF EXISTS {drill_db};"],
            cwd=ROOT,
            capture_output=True,
        )


def cmd_backup(backup_dir: Path, quiesce: bool, skip_drill: bool) -> int:
    stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    rev = current_git_revision()
    target_dir = backup_dir / f"{stamp}-{rev}"
    target_dir.mkdir(parents=True, exist_ok=True)
    os.chmod(target_dir, 0o755)
    dump_path = target_dir / "db.dump"

    stopped = False
    if quiesce:
        run_compose(["stop", "api", "worker"])
        stopped = True
    try:
        live_schema, live_counts = query_db_metrics("continuum")
        res = run_compose(["exec", "-T", "db", "pg_dump", "-Fc", "-U", "continuum", "-d", "continuum"])
        dump_path.write_bytes(res.stdout)
        os.chmod(dump_path, 0o600)
    finally:
        if stopped:
            run_compose(["start", "api", "worker"])

    sha256 = compute_sha256(dump_path)
    write_checksum_manifest(dump_path)

    restore_verified = False
    schema, counts = live_schema, live_counts
    err_msg = ""
    if not skip_drill:
        try:
            schema, counts = verify_dump_via_disposable_restore(dump_path, expected_counts=live_counts)
            restore_verified = True
        except Exception as exc:
            err_msg = str(exc)
            receipt = build_receipt(
                dump_path=dump_path,
                sha256=sha256,
                schema=schema,
                revision=rev,
                restore_verified=False,
                counts=counts,
                backup_dir=backup_dir,
                error=err_msg,
            )
            write_latest_receipt(backup_dir, receipt)
            raise

    receipt = build_receipt(
        dump_path=dump_path,
        sha256=sha256,
        schema=schema,
        revision=rev,
        restore_verified=restore_verified,
        counts=counts,
        backup_dir=backup_dir,
        error=err_msg,
    )
    latest = write_latest_receipt(backup_dir, receipt)
    print(json.dumps({"dump": str(dump_path), "latest": str(latest), "receipt": receipt}, indent=2))
    return 0


def cmd_drill(backup_dir: Path, dump_file: Path | None) -> int:
    target = dump_file.resolve() if dump_file else find_latest_dump(backup_dir)
    rev = current_git_revision()
    sha256 = ""
    try:
        sha256 = verify_checksum_manifest(target)
        schema, counts = verify_dump_via_disposable_restore(target)
        receipt = build_receipt(
            dump_path=target,
            sha256=sha256,
            schema=schema,
            revision=rev,
            restore_verified=True,
            counts=counts,
            backup_dir=backup_dir,
        )
        latest = write_latest_receipt(backup_dir, receipt)
        print(json.dumps({"dump": str(target), "latest": str(latest), "receipt": receipt}, indent=2))
        return 0
    except Exception as exc:
        receipt = build_receipt(
            dump_path=target,
            sha256=sha256,
            schema="",
            revision=rev,
            restore_verified=False,
            counts={},
            backup_dir=backup_dir,
            error=str(exc),
        )
        write_latest_receipt(backup_dir, receipt)
        raise


def cmd_check(backup_dir: Path) -> int:
    latest_path = backup_dir / "latest.json"
    if not latest_path.is_file():
        raise FileNotFoundError(f"Missing {latest_path}")
    receipt = json.loads(latest_path.read_text(encoding="utf-8"))
    if not receipt.get("restore_verified"):
        raise ValueError("Latest backup receipt does not confirm restore_verified=true")
    dump_name = receipt.get("file", "")
    target_dump: Path | None = None
    if dump_name:
        candidate = (backup_dir / dump_name).resolve()
        if candidate.is_file() and candidate.is_relative_to(backup_dir.resolve()):
            target_dump = candidate
        else:
            matches = sorted(
                (p for p in backup_dir.rglob(Path(dump_name).name) if p.is_file()),
                key=lambda p: p.stat().st_mtime,
                reverse=True,
            )
            if matches:
                target_dump = matches[0]
    if target_dump is None:
        raise FileNotFoundError(f"Referenced dump file {dump_name!r} not found under {backup_dir}")
    actual = verify_checksum_manifest(target_dump)
    if actual != receipt.get("sha256"):
        raise ValueError("Receipt sha256 does not match verified dump checksum")
    print(json.dumps({"ok": True, "file": str(target_dump), "receipt": receipt}, indent=2))
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Continuum PostgreSQL backup and restore drill utility")
    parser.add_argument("--backup-dir", type=Path, default=DEFAULT_BACKUP_DIR)
    sub = parser.add_subparsers(dest="command", required=True)

    p_backup = sub.add_parser("backup", help="Take a checksummed pg_dump and verify disposable restore")
    p_backup.add_argument("--quiesce", action="store_true", help="Stop api and worker during pg_dump for a quiesced snapshot")
    p_backup.add_argument("--skip-drill", action="store_true", help="Skip disposable restore verification")

    p_drill = sub.add_parser("drill", help="Verify checksum and run disposable pg_restore drill on a dump")
    p_drill.add_argument("--file", type=Path, default=None, help="Explicit .dump file to verify (defaults to newest under backup-dir)")

    sub.add_parser("check", help="Verify latest.json receipt matches dump checksum on disk")

    args = parser.parse_args(argv)
    if args.command == "backup":
        return cmd_backup(args.backup_dir, quiesce=args.quiesce, skip_drill=args.skip_drill)
    if args.command == "drill":
        return cmd_drill(args.backup_dir, dump_file=args.file)
    if args.command == "check":
        return cmd_check(args.backup_dir)
    return 2


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        raise SystemExit(1)
