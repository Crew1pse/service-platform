"""Check the loopback-only Prometheus / Alertmanager / Grafana stack."""
import argparse
import base64
import json
from pathlib import Path
import time
from urllib.error import URLError
from urllib.parse import urlencode
from urllib.request import build_opener, ProxyHandler, Request

from private_preflight import ROOT, number, read_settings, single_line

HTTP = build_opener(ProxyHandler({}))


def get(port, endpoint, auth=None):
    request = Request(f"http://127.0.0.1:{port}{endpoint}")
    if auth:
        request.add_header("Authorization", "Basic " + auth)
    with HTTP.open(request, timeout=4) as response:
        return json.load(response)


def query(port, expression):
    result = get(port, "/api/v1/query?" + urlencode({"query": expression}))
    return result.get("status") == "success" and bool(result["data"]["result"])


def healthy(settings):
    prom = number(settings, "PRIVATE_PROMETHEUS_PORT", 1, 65535)
    am = number(settings, "PRIVATE_ALERTMANAGER_PORT", 1, 65535)
    grafana = number(settings, "PRIVATE_GRAFANA_PORT", 1, 65535)
    if not all(query(prom, expr) for expr in [
        'max(up{job="platform-api"}) == 1',
        'max(platform_db_ready{job="platform-api"}) == 1',
        'max(platform_redis_ready{job="platform-api"}) == 1',
        'max(platform_optimizer_ready{job="platform-api"}) == 1',
        'max(platform_solve_publisher_ready{job="platform-api"}) == 1',
        'max(platform_celery_workers{job="platform-api"}) >= 1',
        'min(time() - platform_dependency_sample_timestamp_seconds{job="platform-api"}) < 60',
        'up{job="alertmanager"} == 1',
    ]):
        return False
    rules = get(prom, "/api/v1/rules")
    if not any(r["name"] == "PlatformOptimizerUnavailable" for group in rules["data"]["groups"] for r in group["rules"]):
        return False
    if not isinstance(get(am, "/api/v2/alerts"), list):
        return False
    directory = ROOT / settings["PRIVATE_SECRETS_DIR"]
    auth = base64.b64encode(b"admin:" + single_line(directory / "grafana_password")).decode("ascii")
    dashboard = get(grafana, "/api/dashboards/uid/platform-operations", auth)
    return dashboard.get("dashboard", {}).get("uid") == "platform-operations"


def alert_state(settings, name, firing):
    prom = number(settings, "PRIVATE_PROMETHEUS_PORT", 1, 65535)
    am = number(settings, "PRIVATE_ALERTMANAGER_PORT", 1, 65535)
    active_prom = query(prom, 'ALERTS{alertname="' + name + '",alertstate="firing"}')
    active_am = any(alert.get("labels", {}).get("alertname") == name
                    for alert in get(am, "/api/v2/alerts"))
    return active_prom == firing and active_am == firing


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env-file", type=Path, default=ROOT / ".env.private")
    parser.add_argument("--timeout", type=int, default=150)
    group = parser.add_mutually_exclusive_group()
    group.add_argument("--expect-optimizer-alert", action="store_true")
    group.add_argument("--expect-optimizer-recovered", action="store_true")
    args = parser.parse_args()
    settings = read_settings(args.env_file)
    deadline = time.monotonic() + args.timeout
    while time.monotonic() < deadline:
        try:
            if args.expect_optimizer_alert or args.expect_optimizer_recovered:
                passed = alert_state(settings, "PlatformOptimizerUnavailable", args.expect_optimizer_alert)
                if args.expect_optimizer_recovered:
                    passed = passed and healthy(settings)
            else:
                passed = healthy(settings)
            if passed:
                print("PASS: monitoring check")
                return
        except (OSError, URLError, ValueError, KeyError):
            pass
        time.sleep(2)
    parser.exit(1, "Monitoring check timed out; inspect service logs and local monitoring UI.\n")


if __name__ == "__main__":
    main()
