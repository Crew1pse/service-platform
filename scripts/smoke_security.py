"""Negative authorization regression on a fresh, disposable demo database.

Uses two independent clients, two workers and an administrator. Registration
requires Mailpit (or the native SMTP fixture supported by smoke_accounts).
All payout operations are simulated ledger entries.
"""
import datetime as dt
import json
from http.cookies import SimpleCookie
import urllib.error
import urllib.request
from uuid import uuid4

from smoke import BASE, PASSWORD, Session
from smoke_accounts import register, token_from_email, login


def raw(session, endpoint, expected, method="GET", body=None, headers=None):
    request = urllib.request.Request(
        BASE + endpoint, method=method,
        headers={"Content-Type": "application/json", **(headers or {})},
        data=None if body is None else json.dumps(body).encode(),
    )
    try:
        response = session.http.open(request, timeout=30)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        payload = response.read()
        assert response.code == expected, (method, endpoint, response.code, expected)
        assert "no-store" in response.headers.get("Cache-Control", "").lower(), endpoint
        return response.headers, payload


def main():
    owner, outsider, worker, stranger, admin, guest = (Session() for _ in range(6))
    credentials = {"email": "client@demo.local", "password": PASSWORD}
    raw(owner, "/login", 403, "POST", credentials)
    headers, _ = raw(owner, "/login", 200, "POST", credentials, {"X-Platform-Request": "1"})
    cookies = SimpleCookie()
    cookies.load(headers["Set-Cookie"])
    old = cookies["session"]
    assert old["httponly"] and old["samesite"].lower() == "strict" and old["path"] == "/"
    # A new login in the same browser revokes the prior session token.
    owner.login("client@demo.local")
    raw(guest, "/me", 401, headers={"Cookie": "session=" + old.value})
    raw(owner, "/me", 200)
    raw(guest, "/me", 401)

    # Browser-origin defense is independent of the existing request marker.
    raw(owner, "/profile/sessions/revoke-others", 403, "POST", headers={
        "Origin": "https://foreign.example", "X-Platform-Request": "1",
    })
    raw(owner, "/profile/sessions/revoke-others", 403, "POST", headers={
        "Sec-Fetch-Site": "cross-site", "X-Platform-Request": "1",
    })
    second_device = Session()
    second_device.login("client@demo.local")
    assert owner.call("/profile/sessions") == {"active": 2, "limit": 10}
    assert owner.call("/profile/sessions/revoke-others", "POST") == {"active": 1, "limit": 10}
    raw(second_device, "/me", 401)
    raw(owner, "/me", 200)
    email = "security-" + uuid4().hex[:12] + "@example.test"
    register(outsider, email, "client")
    outsider.call("/auth/verify", "POST", {"token": token_from_email(email, "verify")})
    login(outsider, email)
    worker_id = worker.login("executor@demo.local")["id"]
    stranger.login("executor2@demo.local")
    admin.login("admin@demo.local")

    # Authorization failures are cache-protected, even before a handler runs.
    raw(owner, "/admin/accounts", 403)
    raw(stranger, "/admin/accounts", 403)
    raw(owner, "/finance", 403)
    raw(owner, "/payouts", 403)
    raw(owner, "/payouts", 403, "POST", {"amount_minor": 1, "request_key": uuid4().hex}, {"X-Platform-Request": "1"})
    raw(guest, "/orders", 401)
    raw(owner, "/not-a-registered-route", 404)
    # A direct Go server may close the connection while the sender is
    # still uploading an oversized body. Behind Nginx expect a 413.
    before = owner.call("/orders/summary")["total"]
    try:
        raw(owner, "/orders", 413, "POST", {"description": "x" * (1024*1024)}, {"X-Platform-Request": "1"})
    except urllib.error.URLError as exc:
        if not isinstance(exc.reason, (ConnectionResetError, BrokenPipeError)):
            raise
    assert owner.call("/orders/summary")["total"] == before

    now = dt.datetime.now(dt.timezone.utc)
    worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
    worker.call("/availability", "PUT", {"online": True})
    admin.call(f"/workers/{worker_id}", "PUT", {"skill": "general", "rating": 90})
    if not any(dt.datetime.fromisoformat(s["starts_at"]) <= now and
               dt.datetime.fromisoformat(s["ends_at"]) >= now + dt.timedelta(hours=3)
               for s in worker.call("/shifts")):
        worker.call("/shifts", "POST", {"starts_at": (now-dt.timedelta(minutes=5)).isoformat(),
                                       "ends_at": (now+dt.timedelta(hours=8)).isoformat()}, 201)
    service = next(s for s in owner.call("/catalog") if s["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 30}
    quote = owner.call("/catalog/quote", "POST", quote_body)
    order = owner.call("/orders", "POST", {
        **quote_body, "request_key": uuid4().hex,
        "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"],
        "address": "V34 security " + uuid4().hex[:8], "description": "Negative control",
        "latitude": 50.12, "longitude": 8.69,
        "window_start": now.isoformat(), "window_end": (now+dt.timedelta(hours=3)).isoformat(),
        "auto_match": False,
    }, 201)
    route = f"/orders/{order['id']}"
    for who in (outsider, stranger):
        for suffix in ("", "/history", "/photos", "/chat"):
            raw(who, route + suffix, 404)
        for target in (route, "/orders/9223372036854775807"):
            raw(who, target, 404, "PATCH", {"status": "cancelled"}, {"X-Platform-Request": "1"})
        assert all(item["id"] != order["id"] for item in who.call("/orders"))
    raw(owner, route, 403, "PATCH", {"status": "cancelled"})
    owner.call(route, "PATCH", {"status": "completed"}, 409)
    assert owner.call(route)["status"] == "created"
    assert [event["status"] for event in owner.call(route + "/history")] == ["created"]
    admin.call(route, "PATCH", {"status": "offered", "executor": "executor@demo.local"})
    stranger.call(route, "PATCH", {"status": "accepted"}, 404)
    worker.call(route, "PATCH", {"status": "completed"}, 409)
    for status in ("accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation"):
        worker.call(route, "PATCH", {"status": status})
    owner.call(route, "PATCH", {"status": "completed"})
    owner.call(route, "PATCH", {"status": "completed"}, 409)
    entries = [e for e in worker.call("/finance")["entries"] if e["order_id"] == order["id"]]
    assert len(entries) == 1
    assert not any(e["order_id"] == order["id"] for e in stranger.call("/finance")["entries"])
    balance = worker.call("/finance")["totals"]["available_minor"]
    assert balance > 0
    key = uuid4().hex
    worker.call("/payouts", "POST", {"amount_minor": balance + 1, "request_key": key}, 409)
    pid = worker.call("/payouts", "POST", {"amount_minor": balance, "request_key": key}, 201)["id"]
    assert worker.call("/payouts", "POST", {"amount_minor": balance, "request_key": key})["id"] == pid
    assert all(p["id"] != pid for p in stranger.call("/payouts"))
    for who in (owner, outsider, worker, stranger):
        who.call(f"/payouts/{pid}", "PATCH", {"status": "paid"}, 403)
    assert worker.call("/finance")["totals"]["available_minor"] == 0
    admin.call(f"/payouts/{pid}", "PATCH", {"status": "rejected"})
    assert worker.call("/finance")["totals"]["available_minor"] == balance
    admin.call(f"/payouts/{pid}", "PATCH", {"status": "paid"}, 409)
    raw(owner, "/logout", 403, "POST")
    raw(owner, "/me", 200)
    owner.call("/logout", "POST")
    raw(owner, "/me", 401)
    print("PASS: privacy headers, cookie rotation, CSRF guard, payload limit, cross-account isolation, order state, finance and logout")


if __name__ == "__main__":
    main()
