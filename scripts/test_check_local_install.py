"""Diagnostic tests: no Docker engine and no actual project data."""
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from threading import Thread
import unittest

from check_local_install import (
    REQUIRED, LocalHTTP, check_http, compose_checks, gateway_origin, parse_compose_ps,
)


PROJECT = "platform-test"


def rows():
    return [
        {"Project": PROJECT, "Service": service, "State": "running",
         "Health": "healthy" if required else "", "Publishers": (
             [{"URL": "127.0.0.1", "TargetPort": 80, "PublishedPort": 18080, "Protocol": "tcp"}]
             if service == "gateway" else None
         )}
        for service, required in REQUIRED.items()
    ]


class ComposeInspectionTest(unittest.TestCase):
    def test_both_compose_formats(self):
        data = rows()
        self.assertEqual(parse_compose_ps(json.dumps(data)), data)
        self.assertEqual(parse_compose_ps("\n".join(map(json.dumps, data))), data)
        self.assertEqual(parse_compose_ps(""), [])
        with self.assertRaises(ValueError):
            parse_compose_ps("42")

    def test_healthy_core(self):
        self.assertTrue(all(c.passed for c in compose_checks(rows(), PROJECT)))
        self.assertEqual(gateway_origin(rows(), PROJECT), "http://127.0.0.1:18080")

    def test_missing_and_failed_worker(self):
        for state in ("exited", "restarting", "running"):
            with self.subTest(state=state):
                data = rows()
                worker = next(r for r in data if r["Service"] == "worker")
                worker["State"] = state
                worker["Health"] = "unhealthy"
                checks = {c.name: c for c in compose_checks(data, PROJECT)}
                self.assertFalse(checks["compose:worker"].passed)
                self.assertTrue(checks["compose:db"].passed)
        data = [r for r in rows() if r["Service"] != "worker"]
        self.assertFalse(next(c for c in compose_checks(data, PROJECT) if c.name == "compose:worker").passed)

    def test_replica_and_wrong_project(self):
        data = rows()
        data.append({"Project": PROJECT, "Service": "api", "State": "running", "Health": "starting"})
        self.assertFalse(next(c for c in compose_checks(data, PROJECT) if c.name == "compose:api").passed)
        self.assertTrue(all(not c.passed for c in compose_checks(data, "other")))

    def test_unsafe_gateway(self):
        data = rows()
        gateway = next(r for r in data if r["Service"] == "gateway")
        gateway["Publishers"][0]["URL"] = "0.0.0.0"
        with self.assertRaisesRegex(ValueError, "loopback"):
            gateway_origin(data, PROJECT)
        gateway["Publishers"] = []
        with self.assertRaises(ValueError):
            gateway_origin(data, PROJECT)


def response(status=200, mime="application/json", body=b"{}", **headers):
    return status, {"Content-Type": mime, "Cache-Control": "private, no-store", **headers}, body


def routes():
    html = b'<div id="app"></div><script type="module" src="/assets/app-abc.js"></script><link rel="stylesheet" href="/assets/app-def.css">'
    return {
        "/": response(mime="text/html", body=html, **{"X-Content-Type-Options": "nosniff"}),
        "/assets/app-abc.js": response(mime="application/javascript", body=b"let x=1;"),
        "/assets/app-def.css": response(mime="text/css", body=b"body{color:red}"),
        "/api/v1/health/live": response(body=b'{"status":"ok"}'),
        "/api/v1/health": response(body=b'{"status":"ok"}'),
        "/api/v1/config": response(body=b'{"demo_mode":true}'),
        "/api/v1/me": response(status=401, body=b'{"error":"unauthenticated"}'),
        "/api/v1/public/catalog": response(body=b'[{"id":1,"name":"Repair"}]'),
    }


@contextmanager
def server(data):
    visited = []

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            visited.append(self.path)
            status, headers, body = data.get(self.path, response(status=404))
            self.send_response(status)
            for name, value in headers.items():
                self.send_header(name, value)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as httpd:
        worker = Thread(target=httpd.serve_forever, daemon=True)
        worker.start()
        try:
            yield LocalHTTP(f"http://127.0.0.1:{httpd.server_port}"), visited
        finally:
            httpd.shutdown()
            worker.join(timeout=3)


class HTTPInspectionTest(unittest.TestCase):
    def check(self, data):
        with server(data) as (http, visited):
            result = {c.name: c for c in check_http(http)}
            return result, visited

    def test_actual_http_requests(self):
        checks, visited = self.check(routes())
        self.assertEqual(len(checks), 6)
        self.assertTrue(all(c.passed for c in checks.values()), checks)
        self.assertEqual(len(visited), 8)
        self.assertIn("/assets/app-abc.js", visited)

    def test_html_instead_of_javascript(self):
        data = routes()
        data["/assets/app-abc.js"] = response(mime="text/html", body=b"<html>not JS</html>")
        checks, _ = self.check(data)
        self.assertFalse(checks["http:frontend"].passed)
        self.assertTrue(checks["http:api-db"].passed)

    def test_unhealthy_db_does_not_hide_frontend(self):
        data = routes()
        data["/api/v1/health"] = response(status=503, body=b'{"status":"db unavailable"}')
        checks, _ = self.check(data)
        self.assertTrue(checks["http:frontend"].passed)
        self.assertFalse(checks["http:api-db"].passed)

    def test_auth_and_cache_regression(self):
        data = routes()
        data["/api/v1/me"] = response(body=b'{"id":1}')
        data["/api/v1/public/catalog"] = response(body=b"[]", **{"Cache-Control": "public"})
        checks, _ = self.check(data)
        self.assertFalse(checks["http:anonymous"].passed)
        self.assertFalse(checks["http:catalog"].passed)

    def test_no_external_assets_or_redirect(self):
        data = routes()
        data["/"] = response(mime="text/html", body=b'<div id="app"></div><script type="module" src="https://example.invalid/a.js"></script><link rel="stylesheet" href="/assets/a.css">', **{"X-Content-Type-Options": "nosniff"})
        data["/api/v1/health"] = response(status=302, Location="/redirected")
        checks, visited = self.check(data)
        self.assertFalse(checks["http:frontend"].passed)
        self.assertFalse(checks["http:api-db"].passed)
        self.assertNotIn("/redirected", visited)
        self.assertFalse(any("/assets/" in x for x in visited))

    def test_empty_catalog_and_private_configuration(self):
        data = routes()
        data["/api/v1/config"] = response(body=b'{"demo_mode":false}')
        data["/api/v1/public/catalog"] = response(body=b"[]")
        checks, _ = self.check(data)
        self.assertFalse(checks["http:demo-config"].passed)
        self.assertTrue(checks["http:catalog"].passed)
        self.assertIn("empty", checks["http:catalog"].detail)


if __name__ == "__main__":
    unittest.main()
