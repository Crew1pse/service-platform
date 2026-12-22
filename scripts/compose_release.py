"""Run release checks in newly created, disposable Compose projects.

No existing project name, volume, .env file or target URL is accepted.
Docker must be running locally. Each suite gets its own database.
"""
import argparse
from contextlib import contextmanager
import ipaddress
import json
import os
import re
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
from uuid import uuid4

from verify_release import SUITES

ROOT = Path(__file__).resolve().parents[1]
TABLES = (
    "schema_migrations", "accounts", "orders", "crew_requests",
    "organizations", "order_settlements", "payout_requests", "crew_settlements",
    "crew_creation_requests",
)


@contextmanager
def reserved_ports():
    # Keep both sockets open until the caller has constructed the configuration.
    with socket.socket() as http, socket.socket() as mail:
        http.bind(("127.0.0.1", 0))
        mail.bind(("127.0.0.1", 0))
        yield http.getsockname()[1], mail.getsockname()[1]


def demo_environment(http_port, mail_port):
    env = {k: v for k, v in os.environ.items()
           if not k.startswith("COMPOSE_") and k not in (
               "MAILBOX_CAPTURE_DIR", "PYTHONOPTIMIZE", "SCREENSHOT_DIR")}
    # /28 with a fixed gateway and separate dynamic pool, as in the main config.
    subnet = ipaddress.IPv4Network(
        f"172.{16 + secrets.randbelow(16)}.{secrets.randbelow(256)}."
        f"{16 * secrets.randbelow(16)}/28")
    password = secrets.token_hex(18)
    bypass = ",".join(filter(None, (env.get("NO_PROXY"), "localhost,127.0.0.1,::1")))
    env.update(
        HTTP_PORT=str(http_port), MAILPIT_PORT=str(mail_port),
        EDGE_SUBNET=str(subnet), EDGE_GATEWAY_IP=str(subnet.network_address + 2),
        EDGE_IP_RANGE=str(ipaddress.IPv4Network((subnet.network_address + 8, 29))),
        DB_NAME="platform", DB_PASSWORD=password, DEMO_PASSWORD="SmokeDemo!" + password,
        PLATFORM_URL=f"http://127.0.0.1:{http_port}",
        MAILPIT_URL=f"http://127.0.0.1:{mail_port}",
        NO_PROXY=bypass, no_proxy=bypass,
        OSRM_URL="", MATCH_MODEL_PATH="", MATCH_QUEUE_REGION="",
        OFFER_TIMEOUT_SECONDS="120", AUTO_MATCH_INTERVAL_SECONDS="10",
        MATCH_RADIUS_KM="50", API_PUBLIC_LIMIT="1200", API_READ_LIMIT="900",
        API_WRITE_LIMIT="180", API_ADMIN_WRITE_LIMIT="900",
        API_CONCURRENCY="128", OPTIMIZER_CONCURRENCY="4", DB_POOL_MAX_CONNS="16",
    )
    return env


class Deployment:
    def __init__(self, project, env, env_file):
        self.project = project
        self.env = env
        self.command = ["docker", "compose", "--project-directory", str(ROOT),
                        "--env-file", str(env_file), "-f", str(ROOT / "docker-compose.yml"),
                        "-p", project]

    def run(self, args, *, capture=False, timeout=300, check=True, input_text=None):
        return subprocess.run(
            args, cwd=ROOT, env=self.env, check=check, timeout=timeout,
            text=True, input=input_text, stdout=subprocess.PIPE if capture else None,
        )

    def compose(self, *args, **kwargs):
        return self.run([*self.command, *args], **kwargs)

    def verify_unused(self):
        # Do not silently run test containers on a remote Docker host.
        endpoint = (self.env.get("DOCKER_HOST") if not self.env.get("DOCKER_CONTEXT") else None) or self.run(
            ["docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"],
            capture=True, timeout=30,
        ).stdout.strip()
        if not endpoint.startswith(("unix://", "npipe://")):
            raise RuntimeError("Release checks require a local Docker socket")
        # Also refuse stale volumes/networks from a previous interrupted run.
        label = "label=com.docker.compose.project=" + self.project
        for kind, args in (
            ("container", ["ps", "-aq"]), ("volume", ["volume", "ls", "-q"]),
            ("network", ["network", "ls", "-q"]),
        ):
            if self.run(["docker", *args, "--filter", label], capture=True).stdout.strip():
                raise RuntimeError(f"Refusing to use existing {kind}: {self.project}")

    def fingerprint(self, database):
        # Hash all rows, order-independent, on a quiescent *test* database.
        # Only digests and row counts leave PostgreSQL, not user data.
        results = {}
        for table in TABLES:
            sql = (
                "SELECT count(*)::text || ':' || "
                "md5(coalesce(string_agg(data, chr(10) ORDER BY data COLLATE \"C\"), '')) "
                f"FROM (SELECT to_jsonb(t)::text AS data FROM public.{table} t) q"
            )
            results[table] = self.compose(
                "exec", "-T", "db", "psql", "-XAt", "-v", "ON_ERROR_STOP=1",
                "-U", "platform", "-d", database, "-c", sql, capture=True,
            ).stdout.strip()
        results["postgis"] = self.compose(
            "exec", "-T", "db", "psql", "-XAt", "-v", "ON_ERROR_STOP=1",
            "-U", "platform", "-d", database, "-c", "SELECT PostGIS_Version()",
            capture=True,
        ).stdout.strip()
        return results

    def backup_roundtrip(self, directory):
        # Stop the only business-data writer before comparing snapshots.
        self.compose("stop", "api")
        before = self.fingerprint("platform")
        if int(before["orders"].split(":")[0]) == 0:
            raise RuntimeError("Backup drill requires a suite that created orders")
        backup = [sys.executable, str(ROOT / "scripts/database_backup.py"),
                  "--project", self.project, "--env-file", str(directory / "empty.env")]
        self.run([*backup, "backup", "--directory", str(directory)])
        archive, = directory.glob("platform-*.dump")
        self.run([*backup, "verify", "--archive", str(archive)])
        self.run([*backup, "restore", "--archive", str(archive),
                  "--name", "platform_restore_check"])
        after = self.fingerprint("platform_restore_check")
        if before != after:
            raise RuntimeError("Restored data differs: " +
                               ", ".join(k for k in before if before[k] != after[k]))
        print(f"PASS: restore matches source rows in {len(TABLES)} tables and PostGIS version", flush=True)


def replica_origins(deployment):
    origins = []
    for index in ("1", "2"):
        endpoint = deployment.compose("port", "--index", index, "api", "8080",
                                      capture=True).stdout.strip()
        match = re.fullmatch(r"127[.]0[.]0[.]1:([0-9]+)", endpoint)
        if not match or not 1 <= int(match.group(1)) <= 65535:
            raise RuntimeError("Unexpected replica port: " + endpoint)
        origins.append("http://" + endpoint)
    if origins[0] == origins[1]:
        raise RuntimeError("Replica endpoints must differ")
    return origins


def check_replicas(deployment, suite, directory):
    gateway = deployment.env["PLATFORM_URL"]
    first, second = replica_origins(deployment)
    deployment.env.update(PLATFORM_URL=first, SECOND_API_URL=second)
    script = "smoke_distributed_limits.py" if suite == "replica-limits" else "smoke_replicas.py"
    args = [] if suite == "replica-limits" else ["--confirm-disposable"]
    deployment.run([sys.executable, str(ROOT / "scripts" / script), *args], timeout=120)
    if suite == "replica-limits":
        return
    deployment.run([sys.executable, str(ROOT / "scripts/smoke_dependencies.py")], timeout=120)
    deployment.compose("exec", "-T", "optimizer", "python", "-c",
        "import json,urllib.request; assert json.load(urllib.request.urlopen("
        "'http://127.0.0.1:8000/internal/worker-health', timeout=5))['workers'] == 2")
    probe = [sys.executable, str(ROOT / "scripts/restart_probe.py"),
             "--confirm-disposable", "--state", str(directory / "failover.json")]
    deployment.run([*probe, "prepare"])
    container = deployment.run(["docker", "ps", "-q",
        "--filter", "label=com.docker.compose.project=" + deployment.project,
        "--filter", "label=com.docker.compose.service=api",
        "--filter", "label=com.docker.compose.container-number=1"], capture=True).stdout.strip()
    if not re.fullmatch(r"[a-f0-9]{12,64}", container):
        raise RuntimeError("Expected one owned API container")
    deployment.run(["docker", "stop", container], timeout=120)
    deployment.env["PLATFORM_URL"] = gateway
    deployment.run([*probe, "verify", "--allow-replica-origin"], timeout=120)


def check_dependency_recovery(deployment, directory):
    probe = [sys.executable, str(ROOT / "scripts/restart_probe.py"),
             "--confirm-disposable", "--state", str(directory / "dependencies.json")]
    failure = [sys.executable, str(ROOT / "scripts/smoke_dependency_failure.py"),
               "--confirm-disposable"]
    deployment.run([*failure, "ready"], timeout=100)
    deployment.run([*probe, "prepare"])
    deployment.compose("stop", "redis", timeout=60)
    deployment.run([*failure, "redis-down"], timeout=60)
    deployment.compose("start", "redis", timeout=60)
    deployment.run([*failure, "ready"], timeout=100)
    deployment.compose("stop", "db", timeout=60)
    deployment.run([*failure, "db-down"], timeout=30)
    deployment.compose("start", "db", timeout=60)
    deployment.run([*probe, "verify"], timeout=120)
    deployment.run([*failure, "ready"], timeout=100)


def check_worker_jobs(deployment, directory):
    script = [sys.executable, str(ROOT / "scripts/smoke_worker_jobs.py"),
              "--confirm-disposable", "--state", str(directory / "job.json")]
    admission = (ROOT / "scripts/check_worker_admission.py").read_text(encoding="utf-8")
    deployment.compose("exec", "-T", "optimizer", "python", "-", "--confirm-disposable", input_text=admission)
    deployment.run([*script, "basic"], timeout=100)
    deployment.compose("stop", "worker", timeout=60)
    deployment.run([*script, "prepare"], timeout=60)
    deployment.compose("stop", "optimizer", timeout=60)
    deployment.compose("restart", "redis", timeout=60)
    deployment.compose("up", "-d", "--wait", "--wait-timeout", "60", "optimizer", "worker", timeout=90)
    deployment.run([*script, "verify"], timeout=100)


def run_suite(suite, backup, wait_timeout):
    project = "platform-check-" + uuid4().hex[:16]
    with tempfile.TemporaryDirectory(prefix=project + "-") as temporary:
        directory = Path(temporary)
        env_file = directory / "empty.env"
        env_file.touch()
        with reserved_ports() as (http_port, mail_port):
            env = demo_environment(http_port, mail_port)
            if suite in ("soak", "soak-long"):
                env["DB_NAME"] = "platform_load"
            if suite in ("replicas", "replica-limits"):
                env["DB_POOL_MAX_CONNS"] = "8"
            if suite == "replica-limits":
                env.update(API_READ_LIMIT="5", API_WRITE_LIMIT="3")
            if suite in ("replicas", "market-load"):
                env["AUTO_MATCH_INTERVAL_SECONDS"] = "1"
            if suite == "market-load":
                env.update(DB_NAME="platform_market_load", DB_POOL_MAX_CONNS="8")
            if suite == "monitoring":
                with reserved_ports() as (prom_port, grafana_port):
                    env.update(PROMETHEUS_PORT=str(prom_port), GRAFANA_PORT=str(grafana_port),
                               PROMETHEUS_URL=f"http://127.0.0.1:{prom_port}",
                               GRAFANA_URL=f"http://127.0.0.1:{grafana_port}",
                               GRAFANA_PASSWORD=secrets.token_hex(18))
            deployment = Deployment(project, env, env_file)
        deployment.verify_unused()
        print(f"Starting disposable {project} for {suite}", flush=True)
        try:
            scale = []
            if suite == "monitoring":
                deployment.command[-2:-2] = ["--profile", "monitoring"]
            if suite in ("replicas", "replica-limits"):
                override = directory / "replicas.yml"
                override.write_text('services:\n  api:\n    ports: ["127.0.0.1::8080"]\n')
                deployment.command[-2:-2] = ["-f", str(override)]
                scale = ["--scale", "api=2", "--scale", "worker=2"]
            deployment.compose("up", "--build", "-d", "--wait", "--wait-timeout",
                               str(wait_timeout), *scale, timeout=1800)
            if suite in ("replicas", "replica-limits"):
                check_replicas(deployment, suite, directory)
            elif suite == "market-load":
                seed = (ROOT / "scripts/seed_market_load.sql").read_text(encoding="utf-8")
                deployment.compose("exec", "-T", "db", "psql", "-U", "platform",
                                   "-d", "platform_market_load", "-v", "ON_ERROR_STOP=1",
                                   input_text=seed)
                deployment.run([sys.executable, str(ROOT / "scripts/load_market.py"),
                                "--confirm-disposable"], timeout=180)
            elif suite == "monitoring":
                deployment.run([sys.executable, str(ROOT / "scripts/smoke_monitoring.py"), "--confirm-disposable"], timeout=110)
            elif suite == "worker-jobs":
                check_worker_jobs(deployment, directory)
            elif suite == "soak-long":
                seed = (ROOT / "scripts/seed_schedule_load.sql").read_text(encoding="utf-8")
                deployment.compose("exec", "-T", "db", "psql", "-U", "platform",
                                   "-d", "platform_load", "-v", "ON_ERROR_STOP=1", input_text=seed)
                deployment.run([sys.executable, str(ROOT / "scripts/load_soak.py"),
                                "--confirm-disposable", "--seconds", "120", "--read-rate", "12"], timeout=210)
            elif suite == "dependency-recovery":
                check_dependency_recovery(deployment, directory)
            elif suite == "soak":
                seed = (ROOT / "scripts/seed_schedule_load.sql").read_text(encoding="utf-8")
                deployment.compose("exec", "-T", "db", "psql", "-U", "platform",
                                   "-d", "platform_load", "-v", "ON_ERROR_STOP=1",
                                   input_text=seed)
                deployment.run([sys.executable, str(ROOT / "scripts/load_soak.py"),
                                "--confirm-disposable"], timeout=180)
                probe = [sys.executable, str(ROOT / "scripts/restart_probe.py"),
                         "--confirm-disposable", "--state", str(directory / "restart.json")]
                deployment.run([*probe, "prepare"])
                deployment.compose("restart", "api", timeout=120)
                deployment.run([*probe, "verify"], timeout=120)
            else:
                if suite == "core-api":
                    # Compose --wait checks service health; independently verify the
                    # actual gateway, built frontend assets and anonymous API before
                    # the business scenario creates any orders.
                    deployment.run([sys.executable, str(ROOT / "scripts/check_local_install.py"),
                                    "--base-url", deployment.env["PLATFORM_URL"]], timeout=110)
                deployment.run([sys.executable, str(ROOT / "scripts/verify_release.py"), suite,
                                "--base-url", deployment.env["PLATFORM_URL"],
                                "--confirm-disposable"], timeout=360)
            if backup:
                deployment.backup_roundtrip(directory)
        except (Exception, KeyboardInterrupt):
            # Diagnostics may fail too; the finally block still runs.
            try:
                deployment.compose("ps", "-a", check=False, timeout=30)
                deployment.compose("logs", "--tail", "60", check=False, timeout=30)
            except (OSError, subprocess.SubprocessError):
                pass
            raise
        finally:
            # This project was generated here and checked to be unused before up.
            failed = sys.exc_info()[0] is not None
            try:
                deployment.compose("down", "--volumes", "--remove-orphans", "--rmi", "local", timeout=120)
            except (OSError, subprocess.SubprocessError) as exc:
                print(f"Cleanup failed for {project}: {exc}", file=sys.stderr)
                if not failed:
                    raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("suites", nargs="+", choices=[*SUITES, "soak", "replicas", "replica-limits", "market-load", "dependency-recovery", "worker-jobs", "soak-long", "monitoring"])
    parser.add_argument("--backup-roundtrip", action="store_true",
                        help="After core-api, check backup and restore in its disposable database")
    parser.add_argument("--wait-timeout", type=int, default=180)
    args = parser.parse_args()
    if args.backup_roundtrip and "core-api" not in args.suites:
        parser.error("--backup-roundtrip requires core-api")
    if not 30 <= args.wait_timeout <= 600:
        parser.error("--wait-timeout must be from 30 to 600 seconds")
    try:
        for suite in args.suites:
            run_suite(suite, args.backup_roundtrip and suite == "core-api", args.wait_timeout)
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"Release check failed: {exc}", file=sys.stderr)
        return 1
    print(json.dumps({"passed": args.suites, "backup_roundtrip": args.backup_roundtrip}))
    return 0


if __name__ == "__main__":
    sys.exit(main())
