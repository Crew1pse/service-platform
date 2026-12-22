"""Read-only acceptance check for a local demo installation.

Checks Compose services (including exited containers) and the published
gateway. Does not log in, change database rows, or output environment values.
Requires Python 3.10+ and Docker Compose v2 for --project mode.
"""
import argparse
from dataclasses import asdict, dataclass
from html.parser import HTMLParser
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import urllib.error
import urllib.request

from verify_release import NoRedirect, local_origin


ROOT = Path(__file__).resolve().parents[1]
# Mailpit images need not expose HEALTHCHECK; all other core services do.
REQUIRED = {
    "db": True, "redis": True, "optimizer": True, "worker": True,
    "api": True, "frontend": True, "gateway": True, "mailpit": False,
}
MAX_BODY = 8 * 1024 * 1024
ASSET_PATH = re.compile(r"/assets/[A-Za-z0-9._-]+\.(?:js|css)\Z")


@dataclass(frozen=True)
class Check:
    name: str
    passed: bool
    detail: str


def parse_compose_ps(raw):
    """Compose v2 versions emit either a JSON array or one object per line."""
    if not raw.strip():
        return []
    try:
        data = json.loads(raw)
    except json.JSONDecodeError:
        data = [json.loads(line) for line in raw.splitlines() if line.strip()]
    if isinstance(data, dict):
        data = [data]
    if not isinstance(data, list) or not all(isinstance(item, dict) for item in data):
        raise ValueError("Unexpected Compose ps JSON")
    return data


def compose_checks(rows, project):
    checks = []
    for service, needs_health in REQUIRED.items():
        containers = [r for r in rows if r.get("Service") == service and r.get("Project") == project]
        if not containers:
            checks.append(Check("compose:" + service, False, "container missing"))
            continue
        states = []
        good = True
        for r in containers:
            state = r.get("State")
            health = r.get("Health")
            passed = state == "running" and (
                health == "healthy" if needs_health else health in ("", None, "healthy")
            )
            good = good and passed
            # Do not echo arbitrary container output or configuration.
            state = state if state in ("running", "exited", "created", "paused", "restarting", "dead") else "unknown"
            health = health if health in ("healthy", "unhealthy", "starting") else "no healthcheck"
            states.append(f"{state}/{health}")
        checks.append(Check("compose:" + service, good, ", ".join(states)))
    return checks


def gateway_origin(rows, project):
    ports = set()
    for r in rows:
        if r.get("Project") != project or r.get("Service") != "gateway":
            continue
        for pub in r.get("Publishers") or []:
            if not isinstance(pub, dict) or pub.get("TargetPort") != 80 or pub.get("Protocol") != "tcp":
                continue
            host, port = pub.get("URL"), pub.get("PublishedPort")
            if host not in ("127.0.0.1", "::1") or type(port) is not int or not 1 <= port <= 65535:
                raise ValueError("Gateway is not bound exclusively to a loopback port")
            ports.add((host, port))
    if len(ports) != 1:
        raise ValueError("Expected one loopback gateway port for this project")
    host, port = ports.pop()
    return f"http://{'[::1]' if host == '::1' else host}:{port}"


def docker_output(*args):
    try:
        return subprocess.run(
            ["docker", *args], cwd=ROOT, capture_output=True, text=True,
            encoding="utf-8", check=True, timeout=25,
        ).stdout
    except FileNotFoundError as e:
        raise RuntimeError("Docker CLI not found; start Docker Desktop") from e
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as e:
        # Docker stderr can include expanded configuration values.
        raise RuntimeError("Docker command failed; check Docker Desktop and project name") from e


class AssetParser(HTMLParser):
    def __init__(self):
        super().__init__()
        self.app = False
        self.scripts = []
        self.styles = []

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        if values.get("id") == "app":
            self.app = True
        elif tag == "script" and values.get("type") == "module":
            self.scripts.append(values.get("src", ""))
        elif tag == "link" and values.get("rel") == "stylesheet":
            self.styles.append(values.get("href", ""))


class LocalHTTP:
    def __init__(self, base):
        self.base = local_origin(base)
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())

    def get(self, path, status=200):
        # Paths are constants or validated local Vite asset names.
        request = urllib.request.Request(self.base + path, headers={"X-Platform-Request": "1"})
        try:
            response = self.opener.open(request, timeout=8)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            if response.status != status:
                raise ValueError(f"{path}: HTTP {response.status}, expected {status}")
            data = response.read(MAX_BODY + 1)
            if len(data) > MAX_BODY:
                raise ValueError(f"{path}: response exceeds diagnostic limit")
            return response.headers, data

    def json(self, path, status=200):
        hdr, data = self.get(path, status)
        if hdr.get_content_type() != "application/json":
            raise ValueError(f"{path}: API did not return JSON")
        if "no-store" not in hdr.get("Cache-Control", "").lower():
            raise ValueError(f"{path}: missing no-store cache policy")
        return json.loads(data)


def check_http(http):
    checks = []

    def run(name, action):
        try:
            detail = action()
        except (OSError, ValueError, UnicodeError) as error:
            # Error details from local JSON parsing can include response data.
            detail = str(error) if isinstance(error, ValueError) and not isinstance(error, json.JSONDecodeError) else type(error).__name__
            checks.append(Check(name, False, detail[:200]))
        else:
            checks.append(Check(name, True, detail))

    def frontend():
        hdr, html = http.get("/")
        if hdr.get_content_type() != "text/html":
            raise ValueError("Gateway did not serve HTML")
        parser = AssetParser()
        parser.feed(html.decode("utf-8"))
        if not parser.app or not parser.scripts or not parser.styles:
            raise ValueError("Missing Vue root or production JS/CSS")
        if hdr.get("X-Content-Type-Options") != "nosniff":
            raise ValueError("Missing gateway nosniff header")
        assets = parser.scripts + parser.styles
        if len(assets) > 16 or not all(ASSET_PATH.fullmatch(a) for a in assets):
            raise ValueError("Unexpected non-local or unbuilt asset path")
        for path in dict.fromkeys(assets):
            asset_headers, content = http.get(path)
            mime = asset_headers.get_content_type()
            expected = ("text/css",) if path.endswith(".css") else ("application/javascript", "text/javascript")
            if mime not in expected or not content.strip() or content.lstrip().startswith(b"<"):
                raise ValueError(f"{path}: wrong MIME type or HTML fallback")
        return f"Vue HTML and {len(set(assets))} built assets"

    def healthy(path):
        data = http.json(path)
        if not isinstance(data, dict) or data.get("status") != "ok":
            raise ValueError(f"{path}: unexpected health response")
        return "ok"

    def demo_mode():
        data = http.json("/api/v1/config")
        if not isinstance(data, dict) or data.get("demo_mode") is not True:
            raise ValueError("Not a demo instance")
        return "demo mode"

    def anonymous():
        # No auth cookies or credentials are sent.
        http.json("/api/v1/me", 401)
        return "unauthenticated request rejected"

    def catalog():
        services = http.json("/api/v1/public/catalog")
        if not isinstance(services, list):
            raise ValueError("Public catalog is not a list")
        if not all(isinstance(s, dict) and type(s.get("id")) is int and s["id"] > 0
                   and isinstance(s.get("name"), str) and s["name"].strip()
                   for s in services):
            raise ValueError("Unexpected public service payload")
        return f"{len(services)} public services" + (" (empty catalog)" if not services else "")

    run("http:frontend", frontend)
    run("http:api-live", lambda: healthy("/api/v1/health/live"))
    run("http:api-db", lambda: healthy("/api/v1/health"))
    run("http:demo-config", demo_mode)
    run("http:anonymous", anonymous)
    run("http:catalog", catalog)
    return checks


def project_name(raw):
    if not re.fullmatch(r"[a-z0-9][a-z0-9_-]{0,62}", raw):
        raise argparse.ArgumentTypeError("Invalid Compose project name")
    return raw


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    target = parser.add_mutually_exclusive_group(required=True)
    target.add_argument("--project", type=project_name, help="Existing local Compose project name")
    target.add_argument("--base-url", type=local_origin, help="Only HTTP checks; no container readiness claim")
    parser.add_argument("--json", action="store_true", help="Print structured result")
    args = parser.parse_args()
    checks = []
    base = args.base_url
    if args.project:
        try:
            endpoint = (os.environ.get("DOCKER_HOST") if not os.environ.get("DOCKER_CONTEXT") else None)
            if not endpoint:
                endpoint = docker_output("context", "inspect", "--format", "{{.Endpoints.docker.Host}}").strip()
            if not endpoint.startswith(("unix://", "npipe://")):
                raise RuntimeError("Only a local Docker socket is supported")
            rows = parse_compose_ps(docker_output("compose", "-p", args.project, "ps", "-a", "--format", "json"))
            checks.extend(compose_checks(rows, args.project))
            base = gateway_origin(rows, args.project)
        except (RuntimeError, ValueError, OSError) as exc:
            checks.append(Check("compose:inspection", False, str(exc)))
    if base:
        checks.extend(check_http(LocalHTTP(base)))
    passed = bool(checks) and all(c.passed for c in checks)
    if args.json:
        print(json.dumps({"passed": passed, "scope": "compose+http" if args.project else "http-only",
                          "checks": [asdict(c) for c in checks]}, ensure_ascii=True))
    else:
        for c in checks:
            print(f"{'PASS' if c.passed else 'FAIL'} {c.name}: {c.detail}")
        print("PASS: local installation checks" if passed else "FAIL: local installation needs attention")
        if not args.project:
            print("HTTP only: container/worker readiness not checked.")
    return 0 if passed else 1


if __name__ == "__main__":
    sys.exit(main())
