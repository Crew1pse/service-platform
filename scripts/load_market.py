"""Balanced marketplace load check on the seed_market_load.sql fixture only."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
from threading import Barrier
from time import monotonic, sleep
from uuid import uuid4

from load_soak import clone, summarize
from smoke import Session
from verify_release import local_origin, read_state

KINDS = ("solo", "team", "company")
CLIENTS = 12


def all_pages(client, route):
    seen = set()
    rows = []
    cursor = 0
    separator = "&" if "?" in route else "?"
    while True:
        page = client.call(f"{route}{separator}after_id={cursor}")
        last = cursor
        for item in page["items"]:
            if item["id"] in seen or item["id"] <= last:
                raise RuntimeError("Repeated or out-of-order cursor item")
            last = item["id"]
            seen.add(last)
            rows.append(item)
        next_cursor = page["next_after_id"]
        if not next_cursor:
            return rows
        if next_cursor <= cursor or next_cursor != last:
            raise RuntimeError("Invalid next page cursor")
        cursor = next_cursor


def main(args):
    origin = local_origin(os.getenv("PLATFORM_URL", "http://localhost:8080"))
    if read_state(origin, "config").get("demo_mode") is not True:
        raise RuntimeError("Expected disposable demo API")
    admin = Session()
    admin.login("admin@demo.local")
    workers = all_pages(admin, "/workers?paged=1&limit=100&q=market-worker-")
    organizations = all_pages(admin, "/admin/organizations")
    counts = {kind: sum(o["kind"] == kind for o in organizations)
              for kind in ("company", "independent_team")}
    if len(workers) != 1200 or counts != {"company": 40, "independent_team": 40}:
        raise RuntimeError("Unexpected marketplace fixture")
    clients = [Session() for _ in range(CLIENTS)]
    for i, client in enumerate(clients, 1):
        client.login(f"market-client-{i}@example.invalid")
        if client.call("/orders/summary")["total"] != 0:
            raise RuntimeError("Fixture must start with empty customer histories")
    service = next(item for item in clients[0].call("/catalog") if item["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 30}
    quote = clients[0].call("/catalog/quote", "POST", quote_body)
    start = datetime.now(timezone.utc)
    body = {**quote_body, "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"],
            "address": "Synthetic marketplace", "latitude": 50.11, "longitude": 8.68,
            "window_start": (start+timedelta(minutes=30)).isoformat(),
            "window_end": (start+timedelta(minutes=70)).isoformat(), "auto_match": True}
    barrier = Barrier(CLIENTS)
    samples = []

    def timed(local, name, fn):
        t = monotonic()
        try:
            result = fn()
        except Exception:
            local.append((name, (monotonic()-t)*1000, False))
            raise
        local.append((name, (monotonic()-t)*1000, True))
        return result

    def create(index):
        client = clients[index]
        request = {**body, "request_key": uuid4().hex, "provider_preference": KINDS[index % 3]}
        local = []
        barrier.wait(timeout=10)
        before = timed(local, "create", lambda: client.call("/orders", "POST", request, 201))
        replay = timed(local, "replay", lambda: client.call("/orders", "POST", request, 201))
        if before["id"] != replay["id"]:
            raise RuntimeError("Duplicate order")
        return before["id"], local

    t0 = monotonic()
    with ThreadPoolExecutor(max_workers=CLIENTS) as pool:
        created = list(pool.map(create, range(CLIENTS)))
    ids = [order_id for order_id, _ in created]
    if len(set(ids)) != CLIENTS:
        raise RuntimeError("Order identities overlap")
    samples.extend(s for _, local in created for s in local)
    create_seconds = monotonic()-t0

    # Read traffic competes with the automatic matcher, across sessions.
    def reader(index):
        client, dispatcher = clone(clients[index]), clone(admin)
        local = []
        for _ in range(args.read_rounds):
            timed(local, "customer_orders", lambda: client.call("/orders/summary"))
            timed(local, "workers_page", lambda: dispatcher.call("/workers?paged=1&limit=100&q=market-worker-"))
            timed(local, "organizations_page", lambda: dispatcher.call("/admin/organizations"))
        return local

    with ThreadPoolExecutor(max_workers=CLIENTS) as pool:
        samples.extend(s for local in pool.map(reader, range(CLIENTS)) for s in local)
    deadline = t0 + args.offer_timeout
    pending = set(range(CLIENTS))
    jobs = {}
    while pending and monotonic() < deadline:
        for index in sorted(pending):
            job = clients[index].call(f"/orders/{ids[index]}")
            if job["status"] == "offered":
                jobs[index] = job
                pending.remove(index)
            elif job["status"] != "created":
                raise RuntimeError(f"Unexpected status: {job['status']}")
        if pending:
            sleep(.5)
    if pending:
        raise RuntimeError(f"Automatic matcher left {len(pending)} orders without offers")
    offer_seconds = monotonic()-t0
    if len({job["executor"] for job in jobs.values()}) != CLIENTS:
        raise RuntimeError("Overlapping appointments share a physical worker")
    for index, job in jobs.items():
        if job["provider_kind"] != KINDS[index % 3] or job["offer_attempts"] != 1:
            raise RuntimeError("Wrong category or repeated offer")
    with ThreadPoolExecutor(max_workers=CLIENTS) as pool:
        def cancel(index):
            local = []
            timed(local, "cancel", lambda: clients[index].call(f"/orders/{ids[index]}", "PATCH", {"status": "cancelled"}))
            if clients[index].call("/orders/summary")["total"] != 1:
                raise RuntimeError("Unexpected customer order count")
            return local
        samples.extend(s for local in pool.map(cancel, range(CLIENTS)) for s in local)
    groups = summarize(samples)
    report = admin.call("/admin/operations")
    if report["latency"]["samples"] <= 0 or report["runtime"]["goroutines"] <= 0:
        raise RuntimeError("Telemetry did not record load")
    result = {"fixture": {"workers": len(workers), **counts, "clients": CLIENTS, "historical_orders": 6000},
              "created": CLIENTS, "offered": len(jobs), "per_category": {k: sum(job["provider_kind"] == k for job in jobs.values()) for k in KINDS},
              "create_seconds": round(create_seconds, 3), "all_offers_observed_seconds": round(offer_seconds, 3),
              "requests_measured": len(samples), "latencies": groups, "duplicate_orders": 0, "overlapping_workers": 0,
              "p95_budget_ms": args.p95_ms, "passed": all(g["errors"] == 0 and g["p95_ms"] <= args.p95_ms for g in groups.values())}
    serialized = json.dumps(result, indent=2)
    if args.output:
        # Keep a machine-readable result for version-to-version comparison.
        args.output.write_text(serialized + "\n", encoding="utf-8")
    print(serialized, flush=True)
    return 0 if result["passed"] else 1


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.add_argument("--read-rounds", type=int, default=5)
    parser.add_argument("--offer-timeout", type=int, default=75)
    parser.add_argument("--p95-ms", type=int, default=1500)
    parser.add_argument("--output", type=Path, help="Optional JSON result file")
    args = parser.parse_args()
    if not 1 <= args.read_rounds <= 15 or not 15 <= args.offer_timeout <= 100 or not 1 <= args.p95_ms <= 10000:
        parser.error("Use 1–15 read rounds, 15–100s offer deadline and 1–10000ms p95 budget")
    raise SystemExit(main(args))
