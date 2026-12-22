"""Existing payout page: malformed receipt, conflict, reload and terminal replay."""
import os
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from check_frontend_mock import BASE, MockAPI, NOW


class PayoutAPI(MockAPI):
    def __init__(self):
        super().__init__("executor")
        self.sent = []
        self.saved = None

    def __call__(self, route):
        path = urlsplit(route.request.url).path.removeprefix("/api/v1")
        if path == "/finance":
            return route.fulfill(json={"totals": {
                "gross_minor": 200000, "commission_minor": 20000,
                "organization_minor": 0, "net_minor": 180000,
                "requested_minor": 0, "paid_minor": 12000 if self.saved else 0,
                "available_minor": 168000 if self.saved else 180000,
            }, "entries": []})
        if path == "/payouts" and route.request.method == "GET":
            return route.fulfill(json=[] if self.saved is None else [{
                **self.saved, "executor_id": 1, "executor": "Тестовый пользователь",
                "created_at": NOW, "resolved_at": NOW}])
        if path == "/payouts" and route.request.method == "POST":
            self.sent.append(route.request.post_data_json)
            if self.saved is None:
                self.saved = {"id": 71, "amount_minor": self.sent[-1]["amount_minor"], "status": "paid"}
                # The operation exists but a malformed response cannot prove it.
                return route.fulfill(status=201, json={"id": 71})
            if len(self.sent) == 2:
                return route.fulfill(status=409, json={"code": "request_key_conflict",
                                                     "error": "Ключ уже использован для другой суммы. Проверьте историю выплат."})
            return route.fulfill(json=self.saved)
        return super().__call__(route)


def run(browser):
    context = browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True)
    api = PayoutAPI()
    context.route("**/api/v1/**", api)
    page = context.new_page()
    page.goto(BASE + "/#Исполнитель/payouts")
    page.get_by_label("Сумма, ₽").fill("120")
    page.get_by_role("button", name="Создать заявку", exact=True).click()
    expect(page.get_by_role("alert")).to_contain_text("Сервер не подтвердил")
    retry = page.get_by_role("button", name="Повторить отправку выплаты")
    expect(retry).to_be_enabled()
    expect(page.get_by_role("button", name="Создать заявку", exact=True)).to_have_count(0)
    retry.click()
    expect(page.get_by_role("alert")).to_contain_text("Ключ уже использован")
    expect(retry).to_be_enabled()
    page.reload()
    expect(retry).to_be_enabled()
    retry.click()
    expect(page.get_by_text("Заявка №71 уже учтена как выплаченная.", exact=True)).to_be_visible()
    expect(retry).to_have_count(0)
    assert len(api.sent) == 3 and api.sent[0] == api.sent[1] == api.sent[2], api.sent
    assert page.evaluate("sessionStorage.getItem('platform:pending-payout:1:personal')") is None
    assert not api.unexpected, api.unexpected
    context.close()
    print("PASS: malformed receipt and conflict retain original payout, reload, terminal status, correct amount.")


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
