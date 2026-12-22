"""Check actual Prometheus samples, alert rules and the provisioned dashboard."""
import argparse
import base64
import json
import os
from time import monotonic, sleep
from urllib.parse import urlencode
from urllib.request import build_opener, ProxyHandler, Request

from verify_release import local_origin, read_state

OPENER = build_opener(ProxyHandler({}))


def fetch(origin, path, headers=None):
    with OPENER.open(Request(origin + path, headers=headers or {}), timeout=5) as response:
        return json.load(response)


def main():
    platform = local_origin(os.environ["PLATFORM_URL"])
    if read_state(platform, "config").get("demo_mode") is not True:
        raise RuntimeError("Only a disposable demo is supported")
    prom = local_origin(os.environ["PROMETHEUS_URL"])
    grafana = local_origin(os.environ["GRAFANA_URL"])
    auth = base64.b64encode(("admin:" + os.environ["GRAFANA_PASSWORD"]).encode()).decode()
    deadline = monotonic()+90
    while True:
        try:
            def query(expr):
                return fetch(prom, "/api/v1/query?" + urlencode({"query": expr}))["data"]["result"]
            api = query('up{job="platform-api"}')
            assert api and all(float(row["value"][1]) == 1 for row in api)
            assert query("platform_http_duration_seconds_count")
            rules = fetch(prom, "/api/v1/rules")["data"]["groups"]
            names = {r["name"] for g in rules if g["name"] == "platform" for r in g["rules"]}
            assert {"PlatformAPIMissing", "PlatformOptimizerUnavailable", "PlatformSolvePublisherUnavailable"} <= names
            assert query('platform_solve_publisher_ready{job="platform-api"}')
            board = fetch(grafana, "/api/dashboards/uid/platform-operations", {"Authorization": "Basic " + auth})
            assert board["dashboard"]["uid"] == "platform-operations"
            titles = {panel["title"] for panel in board["dashboard"]["panels"]}
            assert {"HTTP requests / sec", "Background solve publisher readiness (0 / 1)"} <= titles
            print("PASS: real Prometheus samples and rules, authenticated provisioned Grafana dashboard")
            return
        except (OSError, ValueError, KeyError, AssertionError):
            if monotonic() >= deadline:
                raise RuntimeError("Monitoring profile did not become ready") from None
            sleep(2)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.parse_args()
    main()
