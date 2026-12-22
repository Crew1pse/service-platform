"""Rate-paced mixed read/write acceptance test for the synthetic demo DB.

Requires seed_schedule_load.sql. Never run on a live installation.
Each write cycle creates a synthetic order, replays its key, offers it
to a synthetic master and cancels it. Results are measured, not inferred.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from copy import copy
from datetime import datetime, timedelta, timezone
import json
from math import ceil
import os
from pathlib import Path
from threading import Event
from time import monotonic, sleep
from urllib.parse import urlencode
from uuid import uuid4

from load_mixed_schedule import cookies
from smoke import Session
from verify_release import local_origin, read_state


def percentile(values, fraction):
    ordered = sorted(values)
    return round(ordered[max(0, ceil(len(ordered) * fraction) - 1)], 2) if ordered else None


def clone(session):
    result = Session()
    for item in cookies(session):
        cookies(result).set_cookie(copy(item))
    return result


def summarize(samples):
    groups = {}
    for name, elapsed, success in samples:
        groups.setdefault(name, []).append((elapsed, success))
    return {
        name: {
            "requests": len(values),
            "errors": sum(not ok for _, ok in values),
            "p50_ms": percentile([ms for ms, ok in values if ok], .5),
            "p95_ms": percentile([ms for ms, ok in values if ok], .95),
            "p99_ms": percentile([ms for ms, ok in values if ok], .99),
        } for name, values in sorted(groups.items())
    }


def pace(target, deadline, stopped):
    if target >= deadline or stopped.is_set():
        return False
    return not stopped.wait(max(0, target - monotonic())) and monotonic() < deadline


def main(args):
    origin = local_origin(os.getenv("PLATFORM_URL", "http://localhost:8080"))
    if read_state(origin, "config").get("demo_mode") is not True:
        raise RuntimeError("Only a disposable demo database is supported")
    owner, admin = Session(), Session()
    owner.login("client@demo.local")
    admin.login("admin@demo.local")
    now = datetime.now(timezone.utc)
    paths = [
        ("schedule", admin, "/schedule?" + urlencode({"from": now.isoformat(), "to": (now+timedelta(days=1)).isoformat()})),
        ("health", admin, "/schedule/health"),
        ("workload", owner, f"/organizations/{args.organization_id}/workload"),
    ]
    baseline = owner.call(paths[2][2])
    if (baseline["eligible_workers"], baseline["booked_workers"], baseline["single_jobs"], baseline["crew_jobs"]) != (1000, 200, 400, 50):
        raise RuntimeError("Synthetic fixture does not match expected starting counts")
    workers = []
    cursor = 0
    while len(workers) < 280:
        page = admin.call("/workers?" + urlencode({"paged": 1, "limit": 100, "q": "load-worker-", "after_id": cursor}))
        workers.extend(page["items"])
        cursor = page["next_after_id"]
        if not cursor:
            break
    workers = workers[200:280]
    if len(workers) != 80 or not all(w["email"].endswith("@example.invalid") for w in workers):
        raise RuntimeError("Expected 80 unreserved synthetic masters")
    service = next(s for s in owner.call("/catalog") if s["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 15}
    quote = owner.call("/catalog/quote", "POST", quote_body)
    stopped = Event()
    start = monotonic() + 0.1
    deadline = start + args.seconds
    cycle = args.lanes / args.read_rate

    def timed(samples, name, fn):
        t = monotonic()
        try:
            result = fn()
        except Exception:
            samples.append((name, (monotonic()-t)*1000, False))
            raise
        samples.append((name, (monotonic()-t)*1000, True))
        return result

    def read_lane(index):
        samples = []
        clients = {s: clone(s) for s in (owner, admin)}
        due = start + index / args.read_rate
        i = index
        while pace(due, deadline, stopped):
            name, template, path = paths[i % len(paths)]
            try:
                timed(samples, name, lambda: clients[template].call(path))
            except Exception:
                stopped.set()
                break
            # Avoid a burst of catch-up requests when an endpoint is slow.
            due = max(due + cycle, monotonic())
            i += 1
        return samples

    def write_lane():
        samples = []
        client, dispatcher = clone(owner), clone(admin)
        due, i = start, 0
        while pace(due, deadline, stopped):
            key = uuid4().hex
            t = datetime.now(timezone.utc)
            body = {**quote_body, "request_key": key, "quote_revision": quote["revision"],
                    "quote_price_minor": quote["price_minor"], "address": "Synthetic soak " + key,
                    "latitude": 50.11, "longitude": 8.68, "provider_preference": "company",
                    "auto_match": False, "window_start": (t+timedelta(minutes=30)).isoformat(),
                    "window_end": (t+timedelta(minutes=120)).isoformat()}
            order_id = None
            try:
                first = timed(samples, "create", lambda: client.call("/orders", "POST", body, 201))
                order_id = first["id"]
                replay = timed(samples, "replay", lambda: client.call("/orders", "POST", body, 201))
                if replay["id"] != order_id:
                    raise RuntimeError("Idempotency mismatch")
                path = f"/orders/{order_id}"
                timed(samples, "offer", lambda: dispatcher.call(path, "PATCH", {"status": "offered", "executor": workers[i % len(workers)]["email"]}))
            except Exception:
                stopped.set()
            finally:
                if order_id is not None:
                    try:
                        timed(samples, "cancel", lambda: client.call(f"/orders/{order_id}", "PATCH", {"status": "cancelled"}))
                    except Exception:
                        stopped.set()
            due = max(due + args.write_interval, monotonic())
            i += 1
        return samples

    with ThreadPoolExecutor(max_workers=args.lanes+1) as pool:
        futures = [pool.submit(read_lane, i) for i in range(args.lanes)]
        futures.append(pool.submit(write_lane))
        samples = [sample for future in futures for sample in future.result()]
    if not stopped.is_set():
        stopped.wait(max(0, deadline - monotonic()))
    elapsed = monotonic() - start
    after = owner.call(paths[2][2])
    keys = ("eligible_workers", "booked_workers", "single_jobs", "crew_jobs", "reserved_person_minutes")
    invariant = all(before == after[key] for key, before in baseline.items() if key in keys)
    groups = summarize(samples)
    complete = not stopped.is_set() and elapsed >= args.seconds - .25
    enough_reads = sum(groups.get(k, {}).get("requests", 0) for k in ("schedule", "health", "workload")) >= args.seconds * args.read_rate * .85
    p95_ok = all(g["p95_ms"] is not None and g["p95_ms"] <= args.p95_ms for g in groups.values())
    cycles = [groups.get(k, {}).get("requests", 0) for k in ("create", "replay", "offer", "cancel")]
    writes_ok = len(set(cycles)) == 1 and cycles[0] >= args.seconds / args.write_interval * .85
    passed = complete and invariant and enough_reads and writes_ok and p95_ok and not any(g["errors"] for g in groups.values())
    result = {"passed": passed, "duration_seconds": round(elapsed, 2), "requests": len(samples),
              "read_rate_target": args.read_rate, "p95_limit_ms": args.p95_ms, "rates_and_latency": groups,
              "fixture_restored": invariant, "write_cycles": cycles[0], "writes_ok": writes_ok, "complete": complete, "enough_reads": enough_reads}
    encoded = json.dumps(result, indent=2)
    if args.output:
        Path(args.output).write_text(encoded + "\n", encoding="utf-8")
    print(encoded, flush=True)
    return 0 if passed else 1


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.add_argument("--organization-id", type=int, default=1)
    parser.add_argument("--seconds", type=int, default=90)
    parser.add_argument("--read-rate", type=int, default=15)
    parser.add_argument("--lanes", type=int, default=8)
    parser.add_argument("--write-interval", type=float, default=2)
    parser.add_argument("--p95-ms", type=float, default=750)
    parser.add_argument("--output")
    args = parser.parse_args()
    if not (10 <= args.seconds <= 3600 and 1 <= args.read_rate <= 18 and
            1 <= args.lanes <= 16 and 2 <= args.write_interval <= 60 and
            1 <= args.p95_ms <= 10000 and args.organization_id > 0):
        parser.error("Use 10–3600 s, 1–18 reads/s, 1–16 lanes, 2–60 s/write, positive organization ID")
    raise SystemExit(main(args))
