#!/usr/bin/env bash
# Synthetic private deployment acceptance; never use an existing project or data.
set -euo pipefail
if [[ "${1:-}" != "--confirm-disposable" || "$#" != 1 ]]; then
    echo "This test creates and removes its OWN randomly named Compose project. Pass --confirm-disposable." >&2
    exit 2
fi
cd "$(dirname "$0")/.."
ROOT="$PWD"
TEST_DIR="$(mktemp -d)"
PROJECT="platform-private-check-$(python3 -c 'import uuid; print(uuid.uuid4().hex[:16])')"
ENV_FILE="$TEST_DIR/private.env"
SECRET_DIR="$TEST_DIR/secrets"
BASE=(docker compose -p "$PROJECT" --env-file "$ENV_FILE" -f "$ROOT/compose.private.yml")
BOOT=("${BASE[@]}" -f "$ROOT/compose.private.bootstrap.yml")
MON=("${BASE[@]}" -f "$ROOT/compose.private.monitoring.yml")
ALL=("${BOOT[@]}" -f "$ROOT/compose.private.monitoring.yml")
cleanup() {
    if [[ -f "$ENV_FILE" ]]; then
        "${ALL[@]}" down --volumes --remove-orphans >/dev/null 2>&1 || true
    fi
    rm -rf -- "$TEST_DIR"
}
trap cleanup EXIT
read -r PORT PROM_PORT AM_PORT GF_PORT < <(python3 - <<'PYPORT'
import socket
sockets = [socket.socket() for _ in range(4)]
for sock in sockets:
    sock.bind(("127.0.0.1", 0))
print(*(sock.getsockname()[1] for sock in sockets))
for sock in sockets:
    sock.close()
PYPORT
)
HOST=stage.example.test
URL="https://$HOST:$PORT"
python3 scripts/init_private_secrets.py --directory "$SECRET_DIR"
python3 - "$SECRET_DIR/smtp_password" <<'PY'
import secrets, sys
from pathlib import Path
path = Path(sys.argv[1])
path.write_text(secrets.token_urlsafe(32)+"\n")
path.chmod(0o444)
PY
openssl req -x509 -newkey rsa:2048 -nodes -days 14 -subj "/CN=$HOST" \
    -addext "subjectAltName=DNS:$HOST" -keyout "$SECRET_DIR/tls_private_key.pem" \
    -out "$SECRET_DIR/tls_certificate.pem" >/dev/null 2>&1
cat > "$ENV_FILE" <<ENV
PRIVATE_HOST=$HOST
PRIVATE_PUBLIC_ORIGIN=$URL
PRIVATE_BIND_IP=127.0.0.1
PRIVATE_HTTPS_PORT=$PORT
PRIVATE_PROMETHEUS_PORT=$PROM_PORT
PRIVATE_ALERTMANAGER_PORT=$AM_PORT
PRIVATE_GRAFANA_PORT=$GF_PORT
PRIVATE_SMTP_ADDR=smtp.example.test:587
PRIVATE_SMTP_FROM=accounts@example.test
PRIVATE_SMTP_USERNAME=accounts@example.test
PRIVATE_ADMIN_EMAIL=admin@example.test
PRIVATE_SECRETS_DIR=$SECRET_DIR
ENV
python3 scripts/private_preflight.py --env-file "$ENV_FILE" --project "$PROJECT" --bootstrap --compose-check
"${BOOT[@]}" up --build -d --wait --wait-timeout 240
check() {
    python3 scripts/check_private_gateway.py --base-url "$URL" --resolve-ip 127.0.0.1 \
        --ca-file "$SECRET_DIR/tls_certificate.pem" "$@"
}
check --admin-email admin@example.test --admin-password-file "$SECRET_DIR/bootstrap_admin_password"
[[ "$(curl -sS --noproxy '*' --cacert "$SECRET_DIR/tls_certificate.pem" \
    --resolve "$HOST:$PORT:127.0.0.1" -H 'Host: other.example.test' -o /dev/null -w '%{http_code}' "$URL/")" == 421 ]]
role="$("${BOOT[@]}" exec -T db psql -U platform_admin -d platform -Atc \
    "SELECT rolname,rolsuper,rolcreaterole,rolcreatedb,rolreplication,rolbypassrls FROM pg_roles WHERE rolname='platform_app'")"
[[ "$role" == 'platform_app|f|f|f|f|f' ]]
[[ "$("${BOOT[@]}" exec -T db psql -U platform_admin -d platform -Atc "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname=current_database()")" == platform_admin ]]
[[ "$("${BOOT[@]}" exec -T db psql -U platform_admin -d platform -Atc "SELECT tableowner FROM pg_tables WHERE schemaname='public' AND tablename='orders'")" == platform_app ]]

[[ "$("${BOOT[@]}" exec -T db psql -U platform_admin -d platform -Atc "SELECT count(*) FROM accounts WHERE email LIKE '%@demo.local'")" == 0 ]]
"${BASE[@]}" up -d --force-recreate --no-deps --wait --wait-timeout 120 api
"${BASE[@]}" exec -T api sh -c 'test ! -e /run/secrets/bootstrap_admin_password && test -z "${BOOTSTRAP_ADMIN_PASSWORD_FILE:-}"'
# The dynamic resolver can cache the old API container address briefly.
for attempt in $(seq 1 15); do
    if check; then break; fi
    if [[ "$attempt" == 15 ]]; then exit 1; fi
    sleep 2
done
check --admin-email admin@example.test --admin-password-file "$SECRET_DIR/bootstrap_admin_password"
python3 scripts/database_backup.py --project "$PROJECT" --env-file "$ENV_FILE" --compose-file "$ROOT/compose.private.yml" \
    --user platform_admin backup --directory "$TEST_DIR/backups"
archive="$(find "$TEST_DIR/backups" -name '*.dump' -print -quit)"
python3 scripts/database_backup.py verify --archive "$archive"
python3 scripts/database_backup.py --project "$PROJECT" --env-file "$ENV_FILE" --compose-file "$ROOT/compose.private.yml" \
    --user platform_admin restore --archive "$archive" --name platform_restore_check
echo "PASS: standalone private Compose, TLS/host routing, admin and cookie, role isolation, bootstrap removal, backup and restore."

# Production alert thresholds; use only the disposable project above.
python3 scripts/configure_private_monitoring.py --env-file "$ENV_FILE"
python3 scripts/private_preflight.py --env-file "$ENV_FILE" --project "$PROJECT" --monitoring --compose-check
"${MON[@]}" run --rm --no-deps --entrypoint /bin/promtool \
    -v "$ROOT/infrastructure/monitoring/alerts.test.yml:/etc/prometheus/alerts.test.yml:ro" \
    prometheus test rules /etc/prometheus/alerts.test.yml
"${MON[@]}" run --rm --no-deps --entrypoint /bin/amtool alertmanager check-config /run/secrets/alertmanager_config
"${MON[@]}" up -d --wait --wait-timeout 180
python3 scripts/check_private_monitoring.py --env-file "$ENV_FILE"
"${MON[@]}" stop optimizer
python3 scripts/check_private_monitoring.py --env-file "$ENV_FILE" --expect-optimizer-alert --timeout 180
"${MON[@]}" start optimizer
python3 scripts/check_private_monitoring.py --env-file "$ENV_FILE" --expect-optimizer-recovered --timeout 180
check --admin-email admin@example.test --admin-password-file "$SECRET_DIR/bootstrap_admin_password"
echo "PASS: private monitoring, optimizer outage and recovery, existing admin preserved."
