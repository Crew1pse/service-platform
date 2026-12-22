"""Create validated PostgreSQL archives and restore them into a NEW database.

Default transport is Docker Compose; --native uses PostgreSQL client binaries
and normal PGHOST/PGPORT/PGUSER/PGPASSWORD or .pgpass configuration.
"""
import argparse
import hashlib
import json
import re
import subprocess
import sys
import tempfile
import uuid
from datetime import datetime, timezone
from pathlib import Path


def run(*args, capture=False, check=True):
    return subprocess.run(list(map(str, args)), check=check, text=capture,
                          stdout=subprocess.PIPE if capture else None)


def sha256(path):
    checksum = hashlib.sha256()
    with path.open("rb") as file:
        for chunk in iter(lambda: file.read(1024 * 1024), b""):
            checksum.update(chunk)
    return checksum.hexdigest()


class Postgres:
    def __init__(self, project, native, user, env_file=None, compose_files=()):
        self.compose = ["docker", "compose", "-p", project]
        if env_file is not None:
            self.compose.extend(["--env-file", str(env_file)])
        for file in compose_files:
            self.compose.extend(["-f", str(file)])
        self.native = native
        self.user = user

    def execute(self, *args, **kwargs):
        command = list(args) if self.native else [*self.compose, "exec", "-T", "db", *args]
        return run(*command, **kwargs)

    def transfer(self, source, destination):
        run(*self.compose, "cp", str(source), str(destination))

    def dump(self, database, target):
        remote = f"/tmp/platform-backup-{uuid.uuid4().hex}.dump"
        path = str(target) if self.native else remote
        try:
            self.execute("pg_dump", "-U", self.user, "-d", database,
                         "--format=custom", "--no-owner", "--no-acl", "-f", path)
            self.execute("pg_restore", "--list", path, capture=True)
            if not self.native:
                self.transfer(f"db:{remote}", target)
        finally:
            if not self.native:
                self.execute("rm", "-f", remote, check=False)

    def restore(self, archive, database):
        remote = f"/tmp/platform-restore-{uuid.uuid4().hex}.dump"
        path = str(archive) if self.native else remote
        try:
            if not self.native:
                self.transfer(archive, f"db:{remote}")
            self.execute("pg_restore", "--list", path, capture=True)
            # No --clean or DROP DATABASE; createdb fails if the name exists.
            self.execute("createdb", "-U", self.user, "-T", "template0", database)
            try:
                self.execute("pg_restore", "-U", self.user, "-d", database,
                             "--exit-on-error", "--single-transaction",
                             "--no-owner", "--no-acl", path)
                self.execute("psql", "-U", self.user, "-d", database, "-v", "ON_ERROR_STOP=1",
                             "-c", "SELECT current_database(), count(*) AS migrations FROM schema_migrations;"
                             " SELECT mode FROM platform_runtime;"
                             " SELECT count(*) AS accounts FROM accounts;"
                             " SELECT count(*) AS orders FROM orders;"
                             " SELECT count(*) AS crew_requests FROM crew_requests;")
            except subprocess.CalledProcessError:
                print(f"Restore/verification failed; inspect the NEW database {database}. "
                      "The script will not delete it or switch the running application.", file=sys.stderr)
                raise
        finally:
            if not self.native:
                self.execute("rm", "-f", remote, check=False)


def backup(pg, database, directory):
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    tag = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ") + "-" + uuid.uuid4().hex[:8]
    archive = directory / f"{database}-{tag}.dump"
    manifest = archive.with_suffix(".dump.json")
    # Keep incomplete archives private, even if the destination folder is shared.
    with tempfile.TemporaryDirectory(prefix=".platform-backup-", dir=directory) as staging:
        partial = Path(staging) / archive.name
        temp_manifest = Path(staging) / manifest.name
        pg.dump(database, partial)
        if partial.stat().st_size <= 0:
            raise ValueError("Empty PostgreSQL archive")
        partial.chmod(0o600)
        metadata = {"version": 1, "archive": archive.name, "database": database,
                    "created_at": datetime.now(timezone.utc).isoformat(),
                    "bytes": partial.stat().st_size, "sha256": sha256(partial)}
        temp_manifest.write_text(json.dumps(metadata, indent=2) + "\n", encoding="utf-8")
        temp_manifest.chmod(0o600)
        if archive.exists() or manifest.exists():
            raise ValueError("Backup filename already exists")
        partial.replace(archive)
        try:
            temp_manifest.replace(manifest)
        except OSError:
            archive.unlink(missing_ok=True)
            raise
    print(f"Backup: {archive}")
    print(f"Manifest: {manifest}")
    return archive


def validated_archive(path):
    manifest = json.loads(path.with_suffix(path.suffix + ".json").read_text(encoding="utf-8"))
    if (not isinstance(manifest, dict) or manifest.get("version") != 1 or manifest.get("archive") != path.name
            or path.stat().st_size != manifest.get("bytes") or sha256(path) != manifest.get("sha256")):
        raise ValueError("Archive name, size or SHA-256 does not match the manifest")
    return path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--project", default="platform-v51")
    parser.add_argument("--native", action="store_true")
    parser.add_argument("--env-file", type=Path, help="Explicit Compose environment file")
    parser.add_argument("--compose-file", type=Path, action="append", default=[],
                        help="Standalone/overlay Compose file; repeat to merge files in order")
    parser.add_argument("--user", default="platform")
    sub = parser.add_subparsers(dest="action", required=True)
    create = sub.add_parser("backup")
    create.add_argument("--database", default="platform")
    create.add_argument("--directory", type=Path, default=Path("backups"))
    restore = sub.add_parser("restore")
    restore.add_argument("--archive", required=True, type=Path)
    restore.add_argument("--name", required=True, help="new database, starting with platform_restore_")
    repair = sub.add_parser("verify")
    repair.add_argument("--archive", required=True, type=Path)
    args = parser.parse_args()
    pg = Postgres(args.project, args.native, args.user, args.env_file, args.compose_file)
    try:
        if args.action == "backup":
            if not re.fullmatch(r"[a-z][a-z0-9_]{0,62}", args.database):
                raise ValueError("Invalid source database name")
            backup(pg, args.database, args.directory.resolve())
        elif args.action == "verify":
            path = validated_archive(args.archive.resolve())
            print(f"SHA-256 and size match: {path}")
        else:
            if not re.fullmatch(r"platform_restore_[a-z0-9_]{1,40}", args.name):
                raise ValueError("Restore requires a NEW name platform_restore_...")
            path = validated_archive(args.archive.resolve())
            pg.restore(path, args.name)
            print(f"Restored to new database: {args.name}; active database was not changed.")
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        print(f"Database operation failed: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
