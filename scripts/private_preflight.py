"""Offline preflight for the standalone Linux private Compose stack.

Does not contact SMTP, Docker, the database or a certificate authority unless
--compose-check is requested (Compose config validation only).
"""
import argparse
import ipaddress
import os
from pathlib import Path
import re
import ssl
import stat
import subprocess
import sys
import time
from urllib.parse import urlsplit


ROOT = Path(__file__).resolve().parents[1]
DEFAULTS = {
    "PRIVATE_BIND_IP": "127.0.0.1",
    "PRIVATE_HTTPS_PORT": "443",
    "PRIVATE_PROMETHEUS_PORT": "9090",
    "PRIVATE_ALERTMANAGER_PORT": "9093",
    "PRIVATE_GRAFANA_PORT": "3000",
    "PRIVATE_ALERT_EMAIL": "",
    "PRIVATE_SECRETS_DIR": "./private-secrets",
    "PRIVATE_EDGE_SUBNET": "172.30.241.0/28",
    "PRIVATE_EDGE_IP_RANGE": "172.30.241.8/29",
    "PRIVATE_EDGE_GATEWAY_IP": "172.30.241.2",
    "PRIVATE_MATCH_MODEL_PATH": "",
    "DB_POOL_MAX_CONNS": "16",
    "OPTIMIZER_CONCURRENCY": "4",
    "API_CONCURRENCY": "128",
    "API_PUBLIC_LIMIT": "1200",
    "API_READ_LIMIT": "900",
    "API_WRITE_LIMIT": "180",
    "API_ADMIN_WRITE_LIMIT": "900",
    "MATCH_RADIUS_KM": "50",
    "OFFER_TIMEOUT_SECONDS": "120",
    "AUTO_MATCH_INTERVAL_SECONDS": "10",
}
REQUIRED = {
    "PRIVATE_HOST", "PRIVATE_PUBLIC_ORIGIN", "PRIVATE_SMTP_ADDR",
    "PRIVATE_SMTP_FROM", "PRIVATE_SMTP_USERNAME",
}
ALLOWED = set(DEFAULTS) | REQUIRED | {"PRIVATE_ADMIN_EMAIL"}
DOMAIN = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+\Z")
EMAIL = re.compile(r"[a-z0-9.!#%&'*+/=?^_`{|}~-]+@[a-z0-9-]+(?:\.[a-z0-9-]+)+\Z")
PLAIN_VALUE = re.compile(r"[A-Za-z0-9._:/@+,%-]*\Z")
MIN_CERT_SECONDS = 7 * 86400


def number(settings, key, low, high):
    raw = settings.get(key, "")
    if not raw.isascii() or not raw.isdecimal() or not low <= int(raw) <= high:
        raise ValueError(f"{key} must be between {low} and {high}")
    return int(raw)


def read_settings(path, environment=None):
    """Use the deliberately small, unquoted KEY=value subset of dotenv."""
    settings = dict(DEFAULTS)
    seen = set()
    for index, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        key, sep, value = line.partition("=")
        if not sep or key not in ALLOWED or key in seen or not PLAIN_VALUE.fullmatch(value):
            raise ValueError(f"Unsupported, duplicate or invalid setting on line {index}")
        seen.add(key)
        settings[key] = value
    missing = sorted(key for key in REQUIRED if not settings.get(key))
    if missing:
        raise ValueError("Missing required settings: " + ", ".join(missing))
    environment = os.environ if environment is None else environment
    # Shell variables take precedence over --env-file in Compose. Avoid checking
    # one value while Compose actually uses a different value.
    for key in ALLOWED:
        if key in environment and environment[key] != settings.get(key, ""):
            raise ValueError(f"Shell overrides {key}; unset it and repeat preflight")
    return settings


def check_network(settings, allow_non_loopback=False):
    host = settings["PRIVATE_HOST"]
    if len(host) > 253 or not DOMAIN.fullmatch(host) or host == "stage.example.com":
        raise ValueError("PRIVATE_HOST must be the configured lowercase DNS name, not the example")
    port = number(settings, "PRIVATE_HTTPS_PORT", 1, 65535)
    origin = urlsplit(settings["PRIVATE_PUBLIC_ORIGIN"])
    if (origin.scheme != "https" or origin.hostname != host or origin.username is not None
            or origin.password is not None or origin.path not in ("", "/")
            or origin.query or origin.fragment or (origin.port or 443) != port):
        raise ValueError("PRIVATE_PUBLIC_ORIGIN must be the same HTTPS host and published port")
    # IPv4 only in this supplied Compose stack; IPv6 needs explicit design.
    bind = ipaddress.IPv4Address(settings["PRIVATE_BIND_IP"])
    if not bind.is_loopback and not allow_non_loopback:
        raise ValueError("Non-loopback bind requires --allow-non-loopback after firewall/VPN review")
    if bind.is_multicast or bind.is_link_local or bind.is_reserved:
        raise ValueError("Invalid PRIVATE_BIND_IP")
    subnet = ipaddress.IPv4Network(settings["PRIVATE_EDGE_SUBNET"])
    pool = ipaddress.IPv4Network(settings["PRIVATE_EDGE_IP_RANGE"])
    gateway = ipaddress.IPv4Address(settings["PRIVATE_EDGE_GATEWAY_IP"])
    private_ranges = [ipaddress.ip_network(x) for x in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")]
    if (not any(subnet.subnet_of(block) for block in private_ranges)
            or not pool.subnet_of(subnet) or pool.num_addresses < 4
            or gateway not in subnet or gateway in pool
            or gateway in {subnet.network_address, subnet.broadcast_address, subnet.network_address + 1}):
        raise ValueError("Invalid private edge subnet, pool or fixed gateway IP")


def check_smtp(settings, bootstrap):
    address, separator, port = settings["PRIVATE_SMTP_ADDR"].rpartition(":")
    if (not separator or not DOMAIN.fullmatch(address) or not port.isdecimal()
            or not 1 <= int(port) <= 65535 or int(port) == 465
            or address == "smtp.example.com"):
        raise ValueError("PRIVATE_SMTP_ADDR must be the configured STARTTLS hostname:port (not 465)")
    sender = settings["PRIVATE_SMTP_FROM"]
    if not EMAIL.fullmatch(sender) or sender.endswith(("@example.com", "@platform.demo", "@demo.local")):
        raise ValueError("PRIVATE_SMTP_FROM requires a configured lowercase sender")
    if not settings.get("PRIVATE_SMTP_USERNAME"):
        raise ValueError("PRIVATE_SMTP_USERNAME is missing")
    if bootstrap:
        email = settings.get("PRIVATE_ADMIN_EMAIL", "")
        if not EMAIL.fullmatch(email) or email.endswith(("@example.com", "@demo.local", "@platform.demo")):
            raise ValueError("PRIVATE_ADMIN_EMAIL requires a non-demo administrator address")


def secret_path(directory, name, shared_with_nonroot=True):
    path = directory / name
    if path.is_symlink() or not path.is_file():
        raise ValueError(f"Missing regular file: {name}")
    mode = stat.S_IMODE(path.stat().st_mode)
    if os.name == "posix" and shared_with_nonroot and not (mode & stat.S_IROTH):
        raise ValueError(f"{name} must be readable by the non-root container user inside the protected directory")
    return path


def single_line(path):
    if path.stat().st_size > 8192:
        raise ValueError(f"Secret too large: {path.name}")
    value = path.read_bytes()
    if value.endswith(b"\r\n"):
        value = value[:-2]
    elif value.endswith(b"\n"):
        value = value[:-1]
    if not value or any(c in value for c in (b"\x00", b"\r", b"\n")):
        raise ValueError(f"Secret must contain a single nonempty line: {path.name}")
    return value


def openssl(*args):
    try:
        result = subprocess.run(
            ["openssl", *map(str, args)], stdin=subprocess.DEVNULL,
            capture_output=True, timeout=8, env={**os.environ, "LC_ALL": "C"},
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        raise ValueError("OpenSSL unavailable or timed out") from exc
    if result.returncode:
        # Never echo supplied private-key contents or external process output.
        raise ValueError("OpenSSL certificate/key validation failed")
    return result.stdout


def check_certificate(cert, key, host, now=None):
    try:
        host_result = openssl("x509", "-in", cert, "-noout", "-checkhost", host)
    except ValueError as exc:
        raise ValueError("TLS certificate requires a DNS SAN matching PRIVATE_HOST") from exc
    san = openssl("x509", "-in", cert, "-noout", "-ext", "subjectAltName")
    if b"does match certificate" not in host_result or b"DNS:" not in san:
        raise ValueError("TLS certificate requires a DNS SAN matching PRIVATE_HOST")
    dates = dict(line.split("=", 1) for line in openssl("x509", "-in", cert, "-noout", "-dates").decode("ascii").splitlines())
    now = time.time() if now is None else now
    if ssl.cert_time_to_seconds(dates["notBefore"]) > now or ssl.cert_time_to_seconds(dates["notAfter"]) < now + MIN_CERT_SECONDS:
        raise ValueError("TLS certificate not yet valid or expires within seven days")
    cert_public = openssl("x509", "-in", cert, "-noout", "-pubkey")
    key_public = openssl("pkey", "-in", key, "-passin", "pass:", "-pubout")
    if cert_public.strip() != key_public.strip():
        raise ValueError("TLS certificate and private key do not match")


def validate(settings, root=ROOT, bootstrap=False, allow_non_loopback=False):
    check_network(settings, allow_non_loopback)
    check_smtp(settings, bootstrap)
    for name, low, high in [
        ("DB_POOL_MAX_CONNS", 2, 128), ("OPTIMIZER_CONCURRENCY", 1, 32),
        ("API_CONCURRENCY", 1, 2048), ("API_PUBLIC_LIMIT", 1, 100000),
        ("API_READ_LIMIT", 1, 100000), ("API_WRITE_LIMIT", 1, 100000),
        ("API_ADMIN_WRITE_LIMIT", 1, 100000), ("MATCH_RADIUS_KM", 1, 200),
        ("OFFER_TIMEOUT_SECONDS", 5, 900), ("AUTO_MATCH_INTERVAL_SECONDS", 1, 120),
    ]:
        number(settings, name, low, high)
    directory = root / settings["PRIVATE_SECRETS_DIR"]
    if directory.is_symlink() or not directory.is_dir():
        raise ValueError("PRIVATE_SECRETS_DIR must be an existing real directory")
    if os.name == "posix" and directory.stat().st_mode & 0o077:
        raise ValueError("PRIVATE_SECRETS_DIR must not grant group or other access (chmod 700)")
    admin = single_line(secret_path(directory, "db_admin_password"))
    app = single_line(secret_path(directory, "db_app_password"))
    if admin == app or any(not re.fullmatch(rb"[A-Za-z0-9_-]{32,128}", value) or len(set(value)) < 12 for value in (admin, app)):
        raise ValueError("Use two distinct generated URL-safe database passwords, at least 32 characters")
    single_line(secret_path(directory, "smtp_password"))
    if bootstrap:
        secret = single_line(secret_path(directory, "bootstrap_admin_password"))
        if not 12 <= len(secret) <= 72 or secret in (admin, app):
            raise ValueError("Bootstrap password must contain 12–72 bytes and differ from database passwords")
    cert = secret_path(directory, "tls_certificate.pem", shared_with_nonroot=False)
    key = secret_path(directory, "tls_private_key.pem", shared_with_nonroot=False)
    check_certificate(cert, key, settings["PRIVATE_HOST"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env-file", type=Path, default=ROOT / ".env.private")
    parser.add_argument("--project", default="platform-private")
    parser.add_argument("--bootstrap", action="store_true")
    parser.add_argument("--monitoring", action="store_true")
    parser.add_argument("--allow-non-loopback", action="store_true")
    parser.add_argument("--compose-check", action="store_true",
                        help="Also validate Compose rendering; does not launch containers")
    args = parser.parse_args()
    try:
        settings = read_settings(args.env_file)
        validate(settings, bootstrap=args.bootstrap, allow_non_loopback=args.allow_non_loopback)
        if args.monitoring:
            from configure_private_monitoring import verify
            verify(settings)
        if args.compose_check:
            command = ["docker", "compose", "-p", args.project, "--env-file", str(args.env_file.resolve()),
                       "-f", str(ROOT / "compose.private.yml")]
            if args.bootstrap:
                command += ["-f", str(ROOT / "compose.private.bootstrap.yml")]
            if args.monitoring:
                command += ["-f", str(ROOT / "compose.private.monitoring.yml")]
            subprocess.run([*command, "config", "--quiet"], cwd=ROOT, check=True, timeout=30)
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        # Do not echo arbitrary subprocess arguments or the contents of env/secret files.
        detail = str(exc) if isinstance(exc, ValueError) else type(exc).__name__
        parser.exit(2, f"Private preflight failed: {detail}\n")
    print("Private preflight passed. No containers were started; certificate trust, SMTP delivery and firewall still require live checks.")


if __name__ == "__main__":
    main()
