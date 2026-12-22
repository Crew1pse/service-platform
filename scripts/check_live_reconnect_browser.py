"""Verify EventSource recovery from terminal HTTP errors and logout fencing."""
import os
from time import monotonic
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from check_frontend_mock import BASE, MockAPI


class RecoveryAPI(MockAPI):
    def __init__(self, failures):
        super().__init__("client")
        self.failures = failures
        self.streams = []
        self.inbox_reads = 0

    def __call__(self, route):
        url = urlsplit(route.request.url)
        path = url.path.removeprefix("/api/v1")
        if path == "/events":
            self.streams.append(monotonic())
            assert url.query == "account_context=1", url.query
            if len(self.streams) <= self.failures:
                return route.fulfill(status=503, json={"error": "Service unavailable"})
            return route.fulfill(status=200, content_type="text/event-stream",
                                 body="retry: 3000\nevent: refresh\ndata: {}\n\n")
        if path == "/notifications":
            self.inbox_reads += 1
        if path == "/logout":
            self.role = None
            return route.fulfill(json={"ok": True})
        return super().__call__(route)


def wait_streams(page, api, count):
    # Playwright's own wait pumps route callbacks.
    for _ in range(130):
        if len(api.streams) >= count:
            return
        page.wait_for_timeout(100)
    raise AssertionError(f"Expected {count} connections, got {len(api.streams)}")


def run(browser):
    context = browser.new_context(viewport={"width": 1280, "height": 900})
    api = RecoveryAPI(2)
    context.route("**/api/v1/**", api)
    page = context.new_page()
    page.goto(BASE + "/#Клиент/orders/42")
    expect(page.locator(".order-detail h2")).to_be_visible()
    wait_streams(page, api, 3)
    assert api.streams[1] - api.streams[0] >= 2.8
    assert api.streams[2] - api.streams[1] >= 5.8
    page.wait_for_timeout(500)
    assert api.inbox_reads >= 2, "SSE refresh did not reload notifications"
    assert not api.unexpected, api.unexpected
    context.close()

    context = browser.new_context(viewport={"width": 1280, "height": 900})
    api = RecoveryAPI(100)
    context.route("**/api/v1/**", api)
    page = context.new_page()
    page.goto(BASE + "/#Клиент/orders/42")
    wait_streams(page, api, 1)
    page.get_by_role("button", name="Выйти из аккаунта").click()
    expect(page.get_by_role("heading", name="Что нужно сделать?")).to_be_visible()
    before = len(api.streams)
    page.wait_for_timeout(3500)
    assert len(api.streams) == before == 1, "Retry leaked after logout"
    assert not api.unexpected, api.unexpected
    context.close()
    print("PASS: terminal SSE 503, 3s/6s backoff, refreshed inbox, no reconnection after logout.")


if __name__ == "__main__":
    with sync_playwright() as playwright:
        options = {}
        if executable := os.environ.get("CHROMIUM_EXECUTABLE"):
            options["executable_path"] = executable
        browser = playwright.chromium.launch(**options)
        try:
            run(browser)
        finally:
            browser.close()
