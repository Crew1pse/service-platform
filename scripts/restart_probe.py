"""Prepare and verify idempotent ordinary and crew demo orders across a restart.

The orchestration layer restarts only its disposable container. This script
does not start, stop, or modify any infrastructure. Its temporary file contains
a synthetic session cookie; keep it private and remove after verification.
"""
import argparse
from datetime import datetime, timedelta, timezone
import http.cookiejar
import json
import os
from pathlib import Path
from time import monotonic, sleep
from uuid import uuid4
from urllib.parse import urlsplit

from load_mixed_schedule import cookies
from smoke import Session
from verify_release import local_origin, read_state


def wait_ready(origin):
    deadline = monotonic() + 60
    while monotonic() < deadline:
        try:
            if read_state(origin, "health").get("status") == "ok" and read_state(origin, "config").get("demo_mode") is True:
                return
        except (OSError, ValueError):
            pass
        sleep(.5)
    raise RuntimeError("Demo API not ready")


def prepare(path, origin):
    if path.exists():
        raise FileExistsError("Use a new private state path")
    wait_ready(origin)
    client = Session()
    user = client.login("client@demo.local")
    service = next(s for s in client.call("/catalog") if s["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 15}
    quote = client.call("/catalog/quote", "POST", quote_body)
    now = datetime.now(timezone.utc)
    body = {**quote_body, "request_key": uuid4().hex,
            "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"],
            "address": "Synthetic restart probe", "latitude": 50.11, "longitude": 8.68,
            "window_start": (now+timedelta(minutes=30)).isoformat(),
            "window_end": (now+timedelta(hours=2)).isoformat(), "auto_match": False}
    order = client.call("/orders", "POST", body, 201)
    # The V48 crew-key ledger must persist independently of ordinary orders.
    catalog = client.call("/catalog")
    services = [next(s for s in catalog if s["skill"] == skill) for skill in ("plumbing", "electrical")]
    crew_input = {"required_skills": ["plumbing", "electrical"],
                  "service_ids": [s["id"] for s in services],
                  "duration_minutes": 30, "provider_kind": "company"}
    crew_quote = client.call("/crew-requests/quote", "POST", crew_input)
    crew_body = {**crew_input, "request_key": uuid4().hex,
                 "skill": "plumbing", "crew_size": 2,
                 "description": "Synthetic restart crew", "address": "Synthetic restart crew",
                 "latitude": 50.11, "longitude": 8.68, "auto_match": False,
                 "window_start": body["window_start"], "window_end": body["window_end"],
                 "quote_revision": crew_quote["revision"], "quote_price_minor": crew_quote["price_minor"]}
    crew = client.call("/crew-requests", "POST", crew_body, 201)
    jar = cookies(client)
    cookie = next(c for c in jar if c.name == "session")
    data = {"origin": origin, "user": user["id"], "order": order["id"], "body": body,
            "crew": crew["id"], "crew_body": crew_body,
            "cookie": {k: getattr(cookie, k) for k in (
                "version", "name", "value", "port", "port_specified", "domain",
                "domain_specified", "domain_initial_dot", "path", "path_specified",
                "secure", "expires", "discard", "comment", "comment_url", "rfc2109")} }
    fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as file:
        json.dump(data, file)
    print("Prepared synthetic ordinary order, crew request and session for restart", flush=True)


def verify(path, origin, allow_replica_origin=False):
    wait_ready(origin)
    data = json.loads(path.read_text(encoding="utf-8"))
    if data["origin"] != origin and not (
        allow_replica_origin and urlsplit(local_origin(data["origin"])).hostname == urlsplit(origin).hostname
    ):
        raise RuntimeError("Origin changed")
    client = Session()
    cookies(client).set_cookie(http.cookiejar.Cookie(**data["cookie"], rest={}))
    if client.call("/me")["id"] != data["user"]:
        raise RuntimeError("Session did not survive restart")
    route = f"/orders/{data['order']}"
    if client.call(route)["status"] != "created":
        raise RuntimeError("Committed order state changed")
    replay = client.call("/orders", "POST", data["body"], 201)
    if replay["id"] != data["order"]:
        raise RuntimeError("Idempotency key did not survive restart")
    crew = client.call("/crew-requests", "POST", data["crew_body"], 201)
    if crew["id"] != data["crew"] or crew["status"] != "requested":
        raise RuntimeError("Crew request or key did not survive restart")
    client.call(f"/crew-requests/{data['crew']}/action", "POST",
                {"action": "cancel", "attempt_id": 0, "expected_status": "requested"})
    client.call(route, "PATCH", {"status": "cancelled", "expected_status": "created",
                                 "expected_offer_attempts": 0})
    path.unlink()
    print("PASS: persisted session, ordinary and crew orders and both idempotency keys after restart", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.add_argument("--state", type=Path, required=True)
    parser.add_argument("action", choices=("prepare", "verify"))
    parser.add_argument("--allow-replica-origin", action="store_true")
    args = parser.parse_args()
    origin = local_origin(os.getenv("PLATFORM_URL", "http://localhost:8080"))
    if args.action == "prepare":
        prepare(args.state, origin)
    else:
        verify(args.state, origin, args.allow_replica_origin)
