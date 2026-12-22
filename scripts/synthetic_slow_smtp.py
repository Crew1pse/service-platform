"""Loopback-only non-relaying test mailbox, not an SMTP service for deployment.

Optional test dependency: aiosmtpd. Only example.test addresses are accepted.
"""
import argparse
import asyncio
from pathlib import Path
import time

from aiosmtpd.controller import Controller


class Capture:
    def __init__(self, directory):
        self.directory = directory

    async def handle_RCPT(self, server, session, envelope, address, rcpt_options):
        if not address.lower().endswith("@example.test"):
            return "550 Synthetic recipients only"
        envelope.rcpt_tos.append(address)
        return "250 OK"

    async def handle_DATA(self, server, session, envelope):
        if any(address.startswith("pressure-") for address in envelope.rcpt_tos):
            await asyncio.sleep(2.5)
        path = self.directory / f"message-{time.time_ns()}.eml"
        with path.open("xb") as file:
            file.write(envelope.original_content)
        path.chmod(0o600)
        return "250 OK"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", required=True, action="store_true")
    parser.add_argument("--port", type=int, default=38143)
    parser.add_argument("--directory", type=Path, required=True)
    args = parser.parse_args()
    if not 1024 <= args.port <= 65535:
        parser.error("Use an unprivileged local port")
    args.directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    if args.directory.is_symlink() or not args.directory.is_dir() or args.directory.stat().st_mode & 0o077:
        parser.error("Use a private test mailbox directory (mode 0700)")
    controller = Controller(Capture(args.directory), hostname="127.0.0.1", port=args.port)
    controller.start()
    try:
        print("Local synthetic SMTP capture ready", flush=True)
        while True:
            time.sleep(1)
    except KeyboardInterrupt:
        pass
    finally:
        controller.stop()


if __name__ == "__main__":
    main()
