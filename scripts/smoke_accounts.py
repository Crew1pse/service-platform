"""Local account integration smoke test. Requires API and Mailpit.

Set MAILBOX_CAPTURE_DIR for the test SMTP fixture used by the development
harness instead of Mailpit. Creates new demo accounts; never use on production.
"""
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import re
import time
import urllib.request
from uuid import uuid4

from smoke import Session

MAILBOX = os.getenv("MAILPIT_URL", "http://localhost:8025").rstrip("/")
CAPTURE = os.getenv("MAILBOX_CAPTURE_DIR")
PASSWORD = "SmokeAccount123!"
RESET_PASSWORD = "SmokeAccount456!"
CHANGED_PASSWORD = "SmokeAccount789!"


def get_json(path):
    with urllib.request.urlopen(MAILBOX + path, timeout=5) as response:
        return json.load(response)


def token_from_email(email, purpose, previous=""):
    pattern = re.compile(r"#" + purpose + r"\?token=([0-9a-f]{64})")
    for _ in range(20):
        if CAPTURE:
            bodies = [
                p.read_text(encoding="utf-8")
                for p in sorted(Path(CAPTURE).glob("*.eml"), reverse=True)
            ]
            bodies = [b for b in bodies if f"To: {email}" in b]
        else:
            messages = get_json("/api/v1/messages").get("messages") or []
            bodies = [
                get_json("/api/v1/message/" + m["ID"]).get("Text", "")
                for m in messages if any(a.get("Address") == email for a in m.get("To", []))
            ]
        for body in bodies:
            match = pattern.search(body)
            if match and match[1] != previous:
                return match[1]
        time.sleep(0.25)
    raise RuntimeError(f"No {purpose} message received")


def login(session, email, password=PASSWORD, expected=200):
    return session.call("/login", "POST", {"email": email, "password": password}, expected)


def register(session, email, role):
    return session.call(
        "/auth/register", "POST",
        {"name": "Smoke Test", "email": email, "password": PASSWORD, "role": role}, 202,
    )


def main():
    client, executor, admin, outsider = (Session() for _ in range(4))
    suffix = uuid4().hex[:12]
    email = f"client-{suffix}@example.test"
    worker_email = f"executor-{suffix}@example.test"
    outsider.call("/auth/register", "POST", {
        "name": "Forbidden Admin", "email": f"admin-{suffix}@example.test",
        "password": PASSWORD, "role": "admin",
    }, 400)
    register(client, email, "client")
    first = token_from_email(email, "verify")
    register(client, email, "client")
    login(client, email, expected=403)
    client.call("/auth/resend", "POST", {"email": email}, 202)
    second = token_from_email(email, "verify", first)
    client.call("/auth/resend", "POST", {"email": " " + email.upper() + " "}, 202)
    # The repeat must not issue another token or invalidate the current one.
    assert token_from_email(email, "verify") == second
    client.call("/auth/verify", "POST", {"token": first}, 400)
    # Two independent concurrent requests race for the same token.
    def verify(expected):
        return Session().call("/auth/verify", "POST", {"token": second}, expected)
    # The winner is nondeterministic; each thread reports its status.
    def attempt(_):
        try:
            verify(200)
            return True
        except RuntimeError as err:
            if "400, expected 200" not in str(err):
                raise
            return False
    with ThreadPoolExecutor(max_workers=2) as pool:
        assert sum(pool.map(attempt, range(2))) == 1
    account = login(client, email)
    assert account["role"] == "client" and account["email"] == email
    client.call("/admin/accounts", expected=403)
    updated = client.call("/profile", "PUT", {"name": "Updated Test", "phone": "+12345678901"})
    assert updated["phone"] == "+12345678901"
    assert client.call("/me")["name"] == "Updated Test"

    admin.login("admin@demo.local")
    register(executor, worker_email, "executor")
    candidate = next(a for a in admin.call("/admin/accounts") if a["email"] == worker_email)
    assert not candidate["email_verified"] and not candidate["approved"]
    endpoint = f"/admin/accounts/{candidate['id']}/approve"
    admin.call(endpoint, "POST", expected=409)
    executor.call("/auth/verify", "POST", {"token": token_from_email(worker_email, "verify")})
    login(executor, worker_email, expected=403)
    client.call(endpoint, "POST", expected=403)
    admin.call(endpoint, "POST")
    admin.call(endpoint, "POST", expected=409)
    assert login(executor, worker_email)["role"] == "executor"

    outsider.call("/auth/forgot", "POST", {"email": f"unknown-{suffix}@example.test"}, 202)
    outsider.call("/auth/forgot", "POST", {"email": email}, 202)
    reset = token_from_email(email, "reset")
    outsider.call("/auth/forgot", "POST", {"email": email.upper()}, 202)
    assert token_from_email(email, "reset") == reset
    outsider.call("/auth/reset", "POST", {"token": reset, "password": RESET_PASSWORD})
    outsider.call("/auth/reset", "POST", {"token": reset, "password": RESET_PASSWORD}, 400)
    client.call("/me", expected=401)
    login(client, email, expected=401)
    login(client, email, RESET_PASSWORD)
    other_session = Session()
    login(other_session, email, RESET_PASSWORD)
    client.call("/profile/password", "POST", {"old_password": "wrong", "new_password": CHANGED_PASSWORD}, 400)
    client.call("/profile/password", "POST", {"old_password": RESET_PASSWORD, "new_password": CHANGED_PASSWORD})
    client.call("/me", expected=401)
    other_session.call("/me", expected=401)
    login(client, email, CHANGED_PASSWORD)
    print("PASS: registration, verification race, resend, admin approval, profile, reset, session revocation")


if __name__ == "__main__":
    main()
