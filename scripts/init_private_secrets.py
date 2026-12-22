"""Generate new private DB and initial administrator passwords without printing them."""
import argparse
from pathlib import Path
import os
import secrets
import stat


def initialize(directory):
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    if directory.is_symlink() or not directory.is_dir() or (os.name == "posix" and stat.S_IMODE(directory.stat().st_mode) & 0o077):
        raise ValueError("Use a real private directory with mode 0700")
    names = ("db_admin_password", "db_app_password", "bootstrap_admin_password")
    if any((directory / name).exists() or (directory / name).is_symlink() for name in names):
        raise ValueError("One or more generated secrets already exist; nothing overwritten")
    for name in names:
        path = directory / name
        # The parent directory blocks host-user enumeration/access. Compose
        # mounts selected individual files, so the non-root container can read.
        with path.open("x", encoding="ascii") as file:
            file.write(secrets.token_urlsafe(36) + "\n")
        path.chmod(0o444)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, default=Path("private-secrets"))
    args = parser.parse_args()
    try:
        initialize(args.directory)
    except (ValueError, OSError) as exc:
        parser.exit(2, f"Secret initialization failed: {type(exc).__name__}. Check existing files; none are overwritten.\n")
    print("Generated database and initial administrator passwords. Add SMTP password and TLS certificate/key separately.")


if __name__ == "__main__":
    main()
