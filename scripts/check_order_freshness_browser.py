"""Browser regression: a stale action is not resubmitted after reloading."""
import os
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from check_frontend_mock import BASE, MockAPI, ORDER


class FreshnessAPI(MockAPI):
    def __init__(self):
        super().__init__("client")
        self.order = {**ORDER, "status": "offered", "offer_attempts": 1}
        self.actions = []

    def __call__(self, route):
        url = urlsplit(route.request.url)
        path = url.path.removeprefix("/api/v1")
        if path == "/orders/page":
            return route.fulfill(json={"items": [self.order], "total": 1, "limit": 20, "offset": 0})
        if path == "/orders/42" and route.request.method == "PATCH":
            self.actions.append(route.request.post_data_json)
            self.order = {**self.order, "status": "accepted", "offer_attempts": 2}
            return route.fulfill(status=409, json={"error": "Заявка или назначение изменились. Проверьте обновлённый статус.",
                                                  "code": "stale_order"})
        return super().__call__(route)


def run(browser):
    context = browser.new_context(viewport={"width": 1280, "height": 900})
    api = FreshnessAPI()
    context.route("**/api/v1/**", api)
    page = context.new_page()
    page.on("dialog", lambda dialog: dialog.accept())
    page.goto(BASE + "/#Клиент/orders/42")
    cancel = page.get_by_role("button", name="Отменить", exact=True)
    expect(cancel).to_be_enabled()
    cancel.click()
    expect(page.get_by_text("Заявка или назначение изменились.", exact=False)).to_be_visible()
    expect(page.locator(".order-detail .status-pill").first).to_have_text("Принята")
    expect(cancel).to_have_count(0)
    assert api.actions == [{"status": "cancelled", "executor": "",
                            "expected_status": "offered", "expected_offer_attempts": 1}], api.actions
    assert not api.unexpected, api.unexpected
    context.close()
    print("PASS: browser sent original snapshot, refreshed on conflict and did not retry automatically.")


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
