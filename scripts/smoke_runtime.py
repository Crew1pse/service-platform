"""Destructive-to-rate-limit smoke test: run last, against a fresh LOCAL demo DB.

Consumes a login quota without doing password hashing. Wait for the returned
Retry-After interval before logging in again. Tests the gateway as well as API
when PLATFORM_URL points to the local Compose gateway.
"""
import json
import urllib.error
import urllib.request

from smoke import BASE


def call(path, method="GET", body=None, headers=None):
    req = urllib.request.Request(
        BASE + path, method=method, data=body,
        headers={"X-Platform-Request": "1", "Content-Type": "application/json", **(headers or {})},
    )
    try:
        response = urllib.request.urlopen(req, timeout=5)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        return response.status, response.headers, response.read()


def main():
    status, _, body = call("/config")
    assert status == 200 and json.loads(body) == {"demo_mode": True}
    assert call("/health")[0] == 200
    assert call("/login", "POST", b"{", {"X-Platform-Request": "0"})[0] == 403
    # Change spoofed client addresses on every request. Neither a correctly
    # configured gateway nor a direct untrusted peer should honor them.
    limited = False
    for i in range(61):
        status, headers, _ = call("/login", "POST", b"{", {"X-Forwarded-For": f"198.51.100.{i+1}"})
        if status == 429:
            assert headers.get("Retry-After") == "60"
            limited = True
            break
        assert status == 400, status
    assert limited, "rate limit bypassed"
    assert call("/login", "POST", b"{", {"X-Forwarded-For": "203.0.113.100"})[0] == 429
    print("Runtime smoke passed: mode, health, form guard, forwarded-header spoofing and login rate limit.")


if __name__ == "__main__":
    main()
