"""Browser regression checks against a built frontend, with an isolated fake API.

Run npm run preview in frontend/, then install Playwright + Chromium and run this
script. No backend requests or persistent data are modified.
"""
import os
from urllib.parse import parse_qs, unquote, urlsplit

from playwright.sync_api import expect, sync_playwright

BASE = os.environ.get("FRONTEND_URL", "http://127.0.0.1:4173")
NOW = "2026-12-20T12:00:00Z"
SERVICES = [
    dict(id=11, name="Ремонт крана", description="Устранение течи", skill="plumbing", base_minor=50000, hourly_minor=90000, active=True),
    dict(id=12, name="Замена розетки", description="Замена электроустановки", skill="electrical", base_minor=40000, hourly_minor=80000, active=True),
]
ORDER = dict(id=42, title="Проверка крана", address="Тестовый адрес", status="accepted",
             executor="Тестовый мастер", created_at=NOW, skill="plumbing", window_start=NOW,
             window_end=NOW, planned_start=NOW, duration_minutes=60, price_minor=140000,
             net_minor=100000, review_rating=None, review_comment=None,
             description="Тестовый заказ", competency="", auto_match=False,
             offer_expires_at=None, offer_attempts=1, last_match_attempt=None)


class MockAPI:
    def __init__(self, role=None):
        self.role = role
        self.requests = []
        self.unexpected = []

    def account(self):
        return dict(id=1, role=self.role, name="Тестовый пользователь", email="test@example.invalid", phone="")

    def __call__(self, route):
        url = urlsplit(route.request.url)
        path = url.path.removeprefix("/api/v1")
        params = parse_qs(url.query)
        self.requests.append((path, params))
        status = 200
        if path == "/me":
            status, data = (200, self.account()) if self.role else (401, {"error": "Не авторизован"})
        elif path == "/login":
            self.role = "client"
            data = self.account()
        elif path == "/config":
            data = {"demo_mode": False}
        elif path in ("/catalog", "/public/catalog"):
            data = SERVICES
        elif path == "/orders":
            data = [ORDER]
        elif path == "/orders/summary":
            data = dict(total=1, active=1, completed=0)
        elif path == "/orders/page":
            items = [ORDER] if params.get("scope") not in (["offered"], ["history"]) else []
            data = dict(items=items, total=len(items), limit=20, offset=0)
        elif path == "/notifications":
            data = {"unread": 0, "entries": []}
        elif path == "/events":
            return route.fulfill(status=200, content_type="text/event-stream", body=": mock\n\n")
        elif path == "/schedule/health":
            data = dict(calculated_at=NOW, routing_source="estimated", visits=[])
        elif path.endswith("/history"):
            data = []
        elif path.endswith("/photos"):
            data = dict(photos=[], writable=False, limit=8)
        elif path.endswith("/chat"):
            data = dict(messages=[], has_more=False, writable=True)
        else:
            self.unexpected.append(path)
            status, data = 404, {"error": f"Unmocked endpoint: {path}"}
        return route.fulfill(status=status, json=data)


def no_overflow(page):
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), page.url


def assert_page(page, name):
    expect(page.get_by_role("heading", level=1, name=name, exact=True)).to_be_visible()


def run(browser):
    context = browser.new_context(viewport={"width": 390, "height": 844}, is_mobile=True, has_touch=True)
    api = MockAPI()
    context.route("**/api/v1/**", api)
    page = context.new_page()
    errors = []
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.goto(BASE)
    expect(page.get_by_role("heading", name="Что нужно сделать?")).to_be_visible()
    no_overflow(page)
    page.get_by_role("button", name="Сантехника Услуг: 1").click()
    assert_page(page, "Каталог услуг")
    expect(page.get_by_text("Ремонт крана", exact=True)).to_be_visible()
    expect(page.get_by_text("Замена розетки", exact=True)).to_have_count(0)
    page.get_by_role("button", name="Подробнее").click()
    page.get_by_role("button", name="Заказать услугу").click()
    page.get_by_label("Email").fill("test@example.invalid")
    page.get_by_label("Пароль", exact=True).fill("mock-password")
    page.get_by_role("button", name="Войти", exact=True).click()
    assert_page(page, "Оформление заказа")
    expect(page.get_by_label("Услуга", exact=True)).to_have_value("11")
    assert unquote(urlsplit(page.url).fragment) == "Клиент/new/11"
    page.reload()
    expect(page.get_by_label("Услуга", exact=True)).to_have_value("11")
    no_overflow(page)
    quick = page.get_by_role("navigation", name="Быстрые разделы")
    quick.get_by_role("button", name="Главная").click()
    page.locator(".recent-order").first.click()
    expect(page.locator(".order-detail h2")).to_have_text(ORDER["title"])
    assert unquote(urlsplit(page.url).fragment) == "Клиент/orders/42"
    page.reload()
    expect(page.locator(".order-detail h2")).to_be_visible()
    assert any(path == "/orders/page" and params.get("id") == ["42"] for path, params in api.requests)
    page.get_by_role("button", name="Ко всем заявкам").click()
    expect(page.locator(".focus-order")).to_have_count(0)
    page.go_back()
    expect(page.locator(".focus-order")).to_be_visible()
    page.set_viewport_size({"width": 320, "height": 720})
    no_overflow(page)
    assert not errors, errors
    assert not api.unexpected, api.unexpected
    context.close()

    for role, label, initial in (("executor", "Исполнитель", "available"), ("admin", "Администратор", "dispatch")):
        context = browser.new_context(viewport={"width": 390 if role == "executor" else 1366, "height": 820})
        api = MockAPI(role)
        context.route("**/api/v1/**", api)
        page = context.new_page()
        page.goto(BASE)
        if role == "executor":
            assert_page(page, "Доступные заявки")
            quick = page.get_by_role("navigation", name="Быстрые разделы")
            quick.get_by_role("button", name="Работа").click()
            assert_page(page, "Активные заказы")
            page.get_by_role("button", name="Меню", exact=True).click()
            page.get_by_role("button", name="История заказов").click()
            assert_page(page, "История заказов")
        else:
            assert_page(page, "Диспетчерская")
            expect(page.get_by_role("heading", name="Контроль расписания")).to_be_visible()
            expect(page.get_by_role("button", name="Автораспределение")).to_be_visible()
            page.get_by_label("Поиск по заявкам").fill("42")
            page.get_by_role("button", name="Найти", exact=True).click()
            page.wait_for_function("document.querySelector('.workspace-main').getAttribute('aria-busy') === 'false'")
            assert any(path == "/orders/page" and params.get("q") == ["42"] for path, params in api.requests)
            page.get_by_label("Поиск раздела").fill("Аналитика")
            expect(page.get_by_role("button", name="Аналитика")).to_be_visible()
            expect(page.get_by_role("button", name="Диспетчерская")).to_have_count(0)
        no_overflow(page)
        assert not api.unexpected, api.unexpected
        context.close()
    print("PASS: real Chromium, client booking and deep links/reload/back, executor navigation, admin filters, mobile and desktop widths.")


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
