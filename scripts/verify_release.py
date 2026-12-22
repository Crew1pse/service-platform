"""Run a selected integration suite against a disposable local demo deployment.

Each suite expects its own fresh database. This runner never deletes data,
starts containers or connects to a non-loopback server.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import urllib.request
from urllib.parse import urlsplit

SUITES = {
    "security": "smoke_security.py",
    "accounts": "smoke_accounts.py",
    "lifecycle": "smoke_lifecycle_browser.py",
    "recovery-browser": "smoke_recovery_browser.py",
    "session-binding": "smoke_session_binding.py",
    "organizations-browser": "smoke_organizations_browser.py",
    "providers-browser": "smoke_provider_browser.py",
    "dependencies": "smoke_dependencies.py",
    "pages": "smoke_browser.py",
    "interaction": "smoke_interaction_browser.py",
    "core-api": "smoke.py",
    "chat-api": "smoke_interaction.py",
    "providers": "smoke_provider_dispatch.py",
    "mixed-schedule": "smoke_mixed_schedule.py",
    "crew": "smoke_crew_v23.py",
    "order-freshness": "smoke_order_freshness.py",
    "crew-creation": "smoke_crew_creation.py",
    "crew-finance": "smoke_crew_finance.py",
    "crew-browser": "smoke_crew_v24_browser.py",
    "organizations": "smoke_organizations.py",
    "forecast": "smoke_forecast.py",
    "media": "smoke_media_live.py",
    "media-browser": "smoke_media_browser.py",
    "schedule-health": "smoke_schedule_health.py",
    "routes": "smoke_routes.py",
    "gaps": "smoke_gap_schedule.py",
}


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def local_origin(value):
    parsed = urlsplit(value)
    if (parsed.scheme != "http" or parsed.hostname not in ("localhost", "127.0.0.1", "::1")
            or parsed.username is not None or parsed.password is not None
            or parsed.path not in ("", "/") or parsed.query or parsed.fragment):
        raise argparse.ArgumentTypeError("Use a local HTTP origin, for example http://localhost:8080")
    try:
        parsed.port
    except ValueError as exc:
        raise argparse.ArgumentTypeError("Invalid port") from exc
    return value.rstrip("/")


def read_state(origin, endpoint):
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
    with opener.open(origin + "/api/v1/" + endpoint, timeout=5) as response:
        return json.load(response)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("suite", choices=SUITES)
    parser.add_argument("--base-url", type=local_origin, default="http://localhost:8080")
    parser.add_argument("--confirm-disposable", action="store_true",
                        help="Confirm that this is a fresh, disposable demo database")
    args = parser.parse_args()
    if not args.confirm_disposable:
        parser.error("Integration suites modify data. Use a disposable demo database and confirm explicitly.")
    try:
        config = read_state(args.base_url, "config")
        health = read_state(args.base_url, "health")
    except (OSError, ValueError) as exc:
        parser.exit(2, f"Local API unavailable: {exc}\n")
    if config.get("demo_mode") is not True or health.get("status") != "ok":
        parser.exit(2, "Refusing to run: API must be healthy and in demo mode.\n")
    environment = {**os.environ, "PLATFORM_URL": args.base_url}
    # Assertions are the acceptance conditions of the smoke scripts.
    environment.pop("PYTHONOPTIMIZE", None)
    # Keep localhost traffic local even in a shell configured with a proxy.
    bypass = ",".join(filter(None, [environment.get("NO_PROXY", ""), "localhost", "127.0.0.1", "::1"]))
    environment.update(NO_PROXY=bypass, no_proxy=bypass)
    script = Path(__file__).with_name(SUITES[args.suite])
    print(f"Running {args.suite}: {script.name} against {args.base_url}", flush=True)
    return subprocess.run([sys.executable, str(script)], env=environment, check=False).returncode


if __name__ == "__main__":
    sys.exit(main())
