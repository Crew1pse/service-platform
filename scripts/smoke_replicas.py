"""Cross-replica integration on a fresh, disposable shared demo database.

Both API origins must use the same loopback host and distinct ports.
Checks persisted session, competing writes, live invalidations, and auto-match.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from copy import copy
from datetime import datetime, timedelta, timezone
from http.cookiejar import CookieJar
import json
import os
from time import monotonic, sleep
import urllib.error
import urllib.request
from urllib.parse import urlsplit
from uuid import uuid4

from verify_release import local_origin, read_state
from smoke_media_live import event

PASSWORD = os.getenv("DEMO_PASSWORD", "LocalDemo123!")
ORIGINS = [os.getenv("PLATFORM_URL", "http://127.0.0.1:8080"),
           os.getenv("SECOND_API_URL", "http://127.0.0.1:18081")]


class Session:
    def __init__(self):
        self.jar = CookieJar()
        self.http = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(self.jar))

    def clone(self):
        other = Session()
        for item in self.jar:
            other.jar.set_cookie(copy(item))
        return other

    def request(self, replica, path, method="GET", body=None, expected=200):
        req = urllib.request.Request(ORIGINS[replica] + "/api/v1" + path, method=method,
             data=None if body is None else json.dumps(body).encode(),
             headers={"Content-Type": "application/json", "X-Platform-Request": "1"})
        try:
            response = self.http.open(req, timeout=30)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            payload = response.read()
            wanted = (expected,) if isinstance(expected, int) else expected
            if response.code not in wanted:
                raise RuntimeError(f"replica {replica} {method} {path}: {response.code}, expected {wanted}")
            return response.code, json.loads(payload) if payload else None

    def call(self, *args, **kwargs):
        return self.request(*args, **kwargs)[1]

    def login(self, replica, email):
        return self.call(replica, "/login", "POST", {"email": email, "password": PASSWORD})


def validate_origins():
    origins = [local_origin(value) for value in ORIGINS]
    if origins[0] == origins[1] or urlsplit(origins[0]).hostname != urlsplit(origins[1]).hostname:
        raise RuntimeError("Two different API ports on the same loopback host are required")
    ORIGINS[:] = origins
    for origin in ORIGINS:
        if read_state(origin, "config").get("demo_mode") is not True:
            raise RuntimeError("Expected disposable demo API")


def main():
    owner, worker, admin, other = (Session() for _ in range(4))
    user = owner.login(0, "client@demo.local")
    master = worker.login(1, "executor@demo.local")
    admin.login(0, "admin@demo.local")
    other.login(1, "executor2@demo.local")
    assert owner.call(1, "/me")["id"] == user["id"]
    assert owner.call(0, "/orders/summary")["total"] == 0
    reports = [admin.call(i, "/admin/operations") for i in range(2)]
    assert reports[0]["instance"] != reports[1]["instance"], "Expected independent instances"
    expected_pool = int(os.getenv("DB_POOL_MAX_CONNS", "16"))
    assert all(r["pool"]["max"] == expected_pool for r in reports)
    other.call(0, "/availability", "PUT", {"online": False})
    worker.call(0, "/availability", "PUT", {"online": True})
    worker.call(1, "/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
    admin.call(1, f"/workers/{master['id']}", "PUT", {"skill": "general", "rating": 90})
    admin.call(1, f"/workers/{master['id']}/competencies", "PUT", {"codes": []})
    now = datetime.now(timezone.utc)
    if not any(datetime.fromisoformat(s["starts_at"]) <= now and
               datetime.fromisoformat(s["ends_at"]) >= now + timedelta(hours=3)
               for s in worker.call(0, "/shifts")):
        worker.call(1, "/shifts", "POST", {"starts_at": (now-timedelta(minutes=5)).isoformat(),
                                         "ends_at": (now+timedelta(hours=8)).isoformat()}, 201)
    service = next(s for s in owner.call(0, "/catalog") if s["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 30}
    quote = owner.call(1, "/catalog/quote", "POST", quote_body)
    base = {**quote_body, "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"],
            "address": "Synthetic replica test", "latitude": 50.11, "longitude": 8.68,
            "window_start": (now+timedelta(minutes=30)).isoformat(),
            "window_end": (now+timedelta(minutes=70)).isoformat(), "auto_match": False}
    body = {**base, "request_key": uuid4().hex}
    copies = [owner.clone(), owner.clone()]
    with ThreadPoolExecutor(max_workers=2) as pool:
        a, b = list(pool.map(lambda i: copies[i].call(i, "/orders", "POST", body, 201), range(2)))
    assert a["id"] == b["id"]
    assert owner.call(1, "/orders/summary")["total"] == 1
    second = owner.call(1, "/orders", "POST", {**base, "request_key": uuid4().hex}, 201)
    jobs = [a, second]

    # Race two overlapping jobs for one physical worker across replicas.
    admins = [admin.clone(), admin.clone()]
    def compete(i):
        return admins[i].request(i, f"/orders/{jobs[i]['id']}", "PATCH",
            {"status": "offered", "executor": "executor@demo.local"}, (200, 409))
    with ThreadPoolExecutor(max_workers=2) as pool:
        responses = list(pool.map(compete, range(2)))
    codes = [response[0] for response in responses]
    assert sorted(codes) == [200, 409], responses
    winner = jobs[codes.index(200)]
    loser = jobs[codes.index(409)]
    assert owner.call(1, f"/orders/{winner['id']}")["status"] == "offered"
    assert owner.call(0, f"/orders/{loser['id']}")["status"] == "created"
    # Subscribe on A only after dispatch is complete. Trigger a mutation
    # exclusively through B. Committed PG NOTIFY must reach A.
    with owner.clone().http.open(ORIGINS[0]+"/api/v1/events", timeout=10) as stream:
        assert stream.headers["Content-Type"].startswith("text/event-stream")
        event(stream)
        worker.call(1, f"/orders/{winner['id']}", "PATCH", {"status": "accepted"})
        event(stream)
        assert owner.call(0, f"/orders/{winner['id']}")["status"] == "accepted"
    admin.call(0, f"/orders/{winner['id']}", "PATCH", {"status": "cancelled"})
    owner.call(1, f"/orders/{loser['id']}", "PATCH", {"status": "cancelled"})
    # Let both replica dispatch loops contend for one automatic job.
    auto = owner.call(0, "/orders", "POST", {**base, "request_key": uuid4().hex,
                        "auto_match": True}, 201)
    deadline = monotonic() + 30
    while monotonic() < deadline:
        job = owner.call(1, f"/orders/{auto['id']}")
        if job["status"] == "offered":
            break
        sleep(.5)
    else:
        raise RuntimeError("Automatic dispatch did not offer within 30 seconds")
    assert job["offer_attempts"] == 1
    owner.call(1, f"/orders/{auto['id']}", "PATCH", {"status": "cancelled"})
    worker.call(1, "/logout", "POST")
    worker.call(0, "/me", expected=401)
    print("PASS: two distinct API instances, pool budgets, shared sessions, concurrent idempotency, exclusive overlapping offers, cross-replica SSE, single automatic offer, logout")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.parse_args()
    validate_origins()
    main()
