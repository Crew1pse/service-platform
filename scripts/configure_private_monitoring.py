"""Prepare the optional private monitoring overlay without contacting SMTP."""
import argparse
import json
import os
from pathlib import Path
import re
import secrets
import tempfile

from private_preflight import (ROOT, EMAIL, number, read_settings, secret_path,
                               single_line, validate)

PORTS = ("PRIVATE_PROMETHEUS_PORT", "PRIVATE_ALERTMANAGER_PORT", "PRIVATE_GRAFANA_PORT")


def configuration(settings):
    ports = [number(settings, key, 1, 65535) for key in (*PORTS, "PRIVATE_HTTPS_PORT")]
    if len(set(ports)) != len(ports):
        raise ValueError("Monitoring and HTTPS ports must be different")
    email = settings.get("PRIVATE_ALERT_EMAIL", "")
    if email and (not EMAIL.fullmatch(email) or email.endswith(("@example.com", "@demo.local", "@platform.demo"))):
        raise ValueError("PRIVATE_ALERT_EMAIL must be a configured lowercase address")
    config = {
        "route": {
            "receiver": "operator" if email else "local-only",
            "group_by": ["alertname"],
            "group_wait": "30s",
            "group_interval": "5m",
            "repeat_interval": "4h",
        },
        "receivers": [{"name": "local-only"}],
        "inhibit_rules": [{
            "source_matchers": ['alertname="PlatformAPIMissing"'],
            "target_matchers": ['alertname="PlatformReplicaUnavailable"'],
        }],
    }
    if email:
        config["global"] = {
            "smtp_smarthost": settings["PRIVATE_SMTP_ADDR"],
            "smtp_from": settings["PRIVATE_SMTP_FROM"],
            "smtp_auth_username": settings["PRIVATE_SMTP_USERNAME"],
            "smtp_auth_password_file": "/run/secrets/smtp_password",
            "smtp_require_tls": True,
        }
        config["receivers"].append({
            "name": "operator",
            "email_configs": [{"to": email, "send_resolved": True}],
        })
    return config


def verify(settings, root=ROOT):
    directory = root / settings["PRIVATE_SECRETS_DIR"]
    expected = configuration(settings)
    password = single_line(secret_path(directory, "grafana_password"))
    if not re.fullmatch(rb"[A-Za-z0-9_-]{32,128}", password) or len(set(password)) < 12:
        raise ValueError("Invalid generated Grafana password")
    try:
        actual = json.loads(secret_path(directory, "alertmanager.yml").read_text(encoding="utf-8"))
    except (ValueError, UnicodeError) as exc:
        raise ValueError("Invalid Alertmanager config; run configure_private_monitoring.py") from exc
    if actual != expected:
        raise ValueError("Alertmanager config does not match settings; regenerate it and recreate Alertmanager")


def prepare(settings, root=ROOT):
    directory = root / settings["PRIVATE_SECRETS_DIR"]
    config = configuration(settings)
    password = directory / "grafana_password"
    if not password.exists() and not password.is_symlink():
        with password.open("x", encoding="ascii") as output:
            output.write(secrets.token_urlsafe(36) + "\n")
        password.chmod(0o444)
    # Never overwrite existing credentials, including malformed ones.
    if not re.fullmatch(rb"[A-Za-z0-9_-]{32,128}", single_line(secret_path(directory, "grafana_password"))):
        raise ValueError("Existing Grafana password invalid; not overwritten")
    destination = directory / "alertmanager.yml"
    if destination.is_symlink() or (destination.exists() and not destination.is_file()):
        raise ValueError("Alertmanager config destination must be a regular file")
    temporary = None
    try:
        with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=directory, delete=False) as output:
            temporary = Path(output.name)
            json.dump(config, output, indent=2)
            output.write("\n")
        temporary.chmod(0o444)
        os.replace(temporary, destination)
    finally:
        if temporary is not None:
            temporary.unlink(missing_ok=True)
    verify(settings, root)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env-file", type=Path, default=ROOT / ".env.private")
    parser.add_argument("--allow-non-loopback", action="store_true")
    args = parser.parse_args()
    try:
        settings = read_settings(args.env_file)
        validate(settings, allow_non_loopback=args.allow_non_loopback)
        prepare(settings)
    except (ValueError, OSError) as exc:
        parser.exit(2, f"Monitoring setup failed: {str(exc) if isinstance(exc, ValueError) else type(exc).__name__}\n")
    print("Private monitoring prepared. Grafana password is stored in the secrets directory.")
    print("Email receiver configured; delivery not yet verified." if settings.get("PRIVATE_ALERT_EMAIL")
          else "Local-only alerts; no external email delivery is configured.")


if __name__ == "__main__":
    main()
