"""Local disposable demo check; requires a slow local SMTP fixture.

Configure API_CONCURRENCY=16 and expose the metrics listener only on loopback.
The fixture delays acceptance of mail to pressure-...@example.test by 2.5s.
Never run this test against real accounts or a production SMTP service.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from http.cookiejar import CookieJar
import json
import os
from threading import Barrier
from time import sleep
from urllib.error import HTTPError
from urllib.request import build_opener, HTTPCookieProcessor, ProxyHandler, Request
from uuid import uuid4

from verify_release import local_origin, read_state


def call(opener, base, path, body=None):
    request = Request(base + "/api/v1" + path,
                      data=None if body is None else json.dumps(body).encode(),
                      headers={"Content-Type": "application/json", "X-Platform-Request": "1"})
    try:
        response = opener.open(request, timeout=10)
    except HTTPError as exc:
        response = exc
    with response:
        return response.code, json.loads(response.read())


def metric_snapshot(opener, origin):
    with opener.open(origin + "/metrics", timeout=3) as response:
        lines = response.read().decode().splitlines()
    result = {}
    for line in lines:
        if line.startswith("#"):
            continue
        name, _, value = line.partition(" ")
        if name in ("platform_auth_work_inflight", "platform_auth_work_rejected_total"):
            result[name] = int(value)
    if len(result) != 2:
        raise RuntimeError("Account work metrics unavailable")
    return result


def check(base, metrics):
    if read_state(base, "config").get("demo_mode") is not True:
        raise RuntimeError("Refusing to test non-demo API")
    # Keep the authenticated control session independent from account forms.
    client = build_opener(ProxyHandler({}), HTTPCookieProcessor(CookieJar()))
    public = build_opener(ProxyHandler({}))
    password = os.getenv("DEMO_PASSWORD", "LocalDemo123!")
    if call(client, base, "/login", {"email": "client@demo.local", "password": password})[0] != 200:
        raise RuntimeError("Demo client unavailable")
    before = metric_snapshot(public, metrics)
    if before["platform_auth_work_inflight"] != 0:
        raise RuntimeError("Check requires a quiescent test API")
    barrier = Barrier(12)

    def form(index):
        opener = build_opener(ProxyHandler({}))
        barrier.wait(timeout=10)
        return call(opener, base, "/auth/register", {
            "name": "Pressure test", "role": "client",
            "email": f"pressure-{index}-{uuid4().hex[:8]}@example.test",
            "password": "SyntheticTest123!",
        })[0]

    with ThreadPoolExecutor(max_workers=12) as pool:
        jobs = [pool.submit(form, index) for index in range(12)]
        peak = 0
        for _ in range(25):
            peak = max(peak, metric_snapshot(public, metrics)["platform_auth_work_inflight"])
            if peak == 4:
                break
            sleep(.05)
        controls = []
        for _ in range(10):
            controls.append(call(public, base, "/health")[0])
            controls.append(call(client, base, "/orders/summary")[0])
        statuses = [job.result(timeout=12) for job in jobs]
    after = metric_snapshot(public, metrics)
    rejected = after["platform_auth_work_rejected_total"] - before["platform_auth_work_rejected_total"]
    if (peak != 4 or statuses.count(202) != 4 or statuses.count(503) != 8 or controls != [200]*20
            or after["platform_auth_work_inflight"] != 0 or rejected != 8):
        raise RuntimeError(f"Unexpected pressure result: peak={peak}, forms={statuses}, controls={controls}, rejected={rejected}")
    if call(public, base, "/auth/forgot", {"email": "none@example.test"})[0] != 202:
        raise RuntimeError("Account permits were not restored")
    return {"peak_account_work": peak, "accepted": 4, "rejected_503": 8,
            "healthy_business_and_health": 20, "released": True}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.add_argument("--base-url", type=local_origin, required=True)
    parser.add_argument("--metrics-url", type=local_origin, required=True)
    args = parser.parse_args()
    print(json.dumps(check(args.base_url, args.metrics_url), indent=2))


if __name__ == "__main__":
    main()
