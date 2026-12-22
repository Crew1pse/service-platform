"""Read-only probes for a disposable database/broker outage drill.

Infrastructure stop/start is performed by the isolated test runner, not here.
"""
import argparse
import json
import os
from time import monotonic, sleep
from urllib.error import HTTPError
from urllib.request import build_opener, ProxyHandler

from smoke import Session
from verify_release import local_origin, read_state


def public_status(origin, path):
    opener = build_opener(ProxyHandler({}))
    try:
        response = opener.open(origin + "/api/v1/" + path, timeout=6)
    except HTTPError as exc:
        response = exc
    with response:
        return response.status, json.loads(response.read())


def assert_status(origin, path, expected):
    actual, _ = public_status(origin, path)
    if actual != expected:
        raise RuntimeError(f"{path}: HTTP {actual}, expected {expected}")


def integration_states(admin):
    return {entry["name"]: entry["status"] for entry in admin.call("/admin/integrations")}


def main(mode):
    origin = local_origin(os.getenv("PLATFORM_URL", "http://localhost:8080"))
    if mode == "db-down":
        # The config API is itself protected by DB-backed rate limits.
        # This phase must follow a successful demo-mode probe.
        assert_status(origin, "health/live", 200)
        assert_status(origin, "health", 503)
        assert_status(origin, "config", 503)
        print("PASS: live process, database readiness 503, DB-backed routes fail closed")
        return
    if read_state(origin, "config").get("demo_mode") is not True:
        raise RuntimeError("Only a disposable demo API is supported")
    admin, client = Session(), Session()
    admin.login("admin@demo.local")
    client.login("client@demo.local")
    if mode == "redis-down":
        states = integration_states(admin)
        for name in ("Redis", "Celery"):
            if states.get(name) != "unavailable":
                raise RuntimeError(f"Expected {name} unavailable: {states}")
        for name in ("PostgreSQL", "Python / FastAPI"):
            if states.get(name) != "healthy":
                raise RuntimeError(f"Unexpected dependency failure: {states}")
        assert_status(origin, "health", 200)
        client.call("/orders/summary")
        print("PASS: broker and worker reported unavailable, core orders and DB still accessible")
        return
    deadline = monotonic()+60
    required = ("PostgreSQL", "Python / FastAPI", "Redis", "Celery")
    while True:
        states = integration_states(admin)
        if all(states.get(k) == "healthy" for k in required):
            break
        if monotonic() >= deadline:
            raise RuntimeError(f"Dependencies did not recover: {states}")
        sleep(1)
    assert_status(origin, "health", 200)
    client.call("/orders/summary")
    result = admin.call("/optimization/demo", "POST", {"costs": [[1, 50], [50, 2]]})
    if result["total_cost"] != 3:
        raise RuntimeError("Optimizer returned unexpected result")
    print("PASS: PostgreSQL, Redis and Celery recovered; HTTP optimization and order reads available")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.add_argument("mode", choices=("redis-down", "db-down", "ready"))
    args = parser.parse_args()
    main(args.mode)
