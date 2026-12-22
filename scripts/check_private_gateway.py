"""Verify HTTPS, private mode, and optionally an operator-provided admin login.

Uses curl with certificate/hostname verification enabled. No SMTP email is sent.
The optional login creates and immediately revokes only its own session.
"""
import argparse
from http.cookies import SimpleCookie
import ipaddress
import json
from pathlib import Path
import subprocess
import tempfile
from urllib.parse import urlsplit


def origin(value):
    parsed = urlsplit(value)
    if (parsed.scheme != "https" or parsed.hostname is None
            or parsed.username is not None or parsed.password is not None
            or parsed.path not in ("", "/") or parsed.query or parsed.fragment):
        raise argparse.ArgumentTypeError("Use an HTTPS origin without a path")
    try:
        _ = parsed.port
    except ValueError as exc:
        raise argparse.ArgumentTypeError("Invalid origin port") from exc
    return value.rstrip("/")


def headers_from(raw):
    headers = {}
    for line in raw.decode("iso-8859-1").splitlines():
        if line.startswith("HTTP/"):
            headers = {}
        elif ":" in line:
            key, value = line.split(":", 1)
            headers.setdefault(key.lower(), []).append(value.strip())
    return headers


class Gateway:
    def __init__(self, base, directory, ca_file=None, resolve_ip=None):
        self.base = base
        self.directory = directory
        parsed = urlsplit(base)
        self.options = ["curl", "--silent", "--show-error", "--noproxy", "*",
                        "--proto", "=https", "--connect-timeout", "5", "--max-time", "20"]
        if ca_file:
            self.options += ["--cacert", str(ca_file)]
        if resolve_ip:
            self.options += ["--resolve", f"{parsed.hostname}:{parsed.port or 443}:{ipaddress.IPv4Address(resolve_ip)}"]
        self.jar = directory / "cookies.txt"

    def request(self, path, status, method="GET", body=None, request_origin=None):
        headers = self.directory / "headers"
        response = self.directory / "body"
        args = [*self.options, "--request", method, "--dump-header", str(headers),
                "--output", str(response), "--write-out", "%{http_code}",
                "--cookie-jar", str(self.jar), "-H", "X-Platform-Request: 1"]
        if self.jar.exists():
            args += ["--cookie", str(self.jar)]
        if method != "GET":
            args += ["-H", "Origin: " + (request_origin or self.base)]
        if body is not None:
            args += ["-H", "Content-Type: application/json", "--data-binary", "@-"]
        args.append(self.base + path)
        result = subprocess.run(args, input=json.dumps(body).encode() if body is not None else None,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=True, timeout=25)
        actual = int(result.stdout)
        if actual != status:
            raise ValueError(f"{method} {path}: expected HTTP {status}, received {actual}")
        data = response.read_bytes()
        parsed = headers_from(headers.read_bytes())
        return parsed, data


def check(gateway, email=None, password=None):
    front, html = gateway.request("/", 200)
    if b'id="app"' not in html or "content-security-policy" not in front:
        raise ValueError("Frontend or CSP unavailable")
    for path, want in (("/api/v1/config", {"demo_mode": False}), ("/api/v1/health", {"status": "ok"})):
        hdr, body = gateway.request(path, 200)
        actual = json.loads(body)
        if any(actual.get(key) != value for key, value in want.items()):
            raise ValueError(f"Unexpected state at {path}")
        if (not any("no-store" in v for v in hdr.get("cache-control", []))
                or not any("max-age=" in v for v in hdr.get("strict-transport-security", []))
                or hdr.get("referrer-policy") != ["no-referrer"]):
            raise ValueError(f"Required security headers missing at {path}")
    gateway.request("/api/v1/me", 401)
    if email is None:
        return
    hdr, body = gateway.request("/api/v1/login", 200, "POST", {"email": email, "password": password})
    try:
        if json.loads(body).get("role") != "admin":
            raise ValueError("The supplied account is not an administrator")
        cookies = SimpleCookie()
        for entry in hdr.get("set-cookie", []):
            cookies.load(entry)
        session = cookies.get("session")
        if session is None or not session["secure"] or not session["httponly"] or session["samesite"].lower() != "strict":
            raise ValueError("Session cookie flags are unsafe")
        gateway.request("/api/v1/me", 200)
        # Foreign browser origin cannot log this account out.
        gateway.request("/api/v1/logout", 403, "POST", request_origin="https://foreign.example.test")
        gateway.request("/api/v1/me", 200)
    finally:
        gateway.request("/api/v1/logout", 200, "POST")
    gateway.request("/api/v1/me", 401)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", type=origin, required=True)
    parser.add_argument("--ca-file", type=Path)
    parser.add_argument("--resolve-ip", help="Explicit IPv4 for a DNS/SSH-tunnel staging check")
    parser.add_argument("--admin-email")
    parser.add_argument("--admin-password-file", type=Path)
    args = parser.parse_args()
    if bool(args.admin_email) != bool(args.admin_password_file):
        parser.error("Provide both admin arguments or neither")
    try:
        password = None
        if args.admin_password_file:
            password = args.admin_password_file.read_text(encoding="utf-8").removesuffix("\n").removesuffix("\r")
        with tempfile.TemporaryDirectory(prefix="platform-gateway-check-") as directory:
            gateway = Gateway(args.base_url, Path(directory), args.ca_file, args.resolve_ip)
            check(gateway, args.admin_email, password)
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        parser.exit(2, f"Private gateway check failed: {str(exc) if isinstance(exc, ValueError) else type(exc).__name__}\n")
    print("PASS: verified TLS, frontend, private mode, API health and protected session" +
          (", administrator login, cookie flags, origin rejection and logout." if args.admin_email else "."))


if __name__ == "__main__":
    main()
