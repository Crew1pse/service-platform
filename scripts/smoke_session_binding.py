"""Browser acceptance for account changes across tabs and stale view responses.

Use a new disposable demo deployment. Does not create real payments or orders.
"""
import os

from playwright.sync_api import expect, sync_playwright

BASE = os.getenv("PLATFORM_URL", "http://localhost:8080")
PASSWORD = os.getenv("DEMO_PASSWORD", "LocalDemo123!")


def sign_in(page, role):
    page.goto(BASE + "/#login")
    page.get_by_label("Email", exact=True).fill(role + "@demo.local")
    page.get_by_label("Пароль", exact=True).fill(PASSWORD)
    page.get_by_role("button", name="Войти", exact=True).click()
    expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)


def nav(page, title):
    page.locator(".nav-link").filter(has_text=title).click()
    expect(page.locator(".workspace-header h1")).to_have_text(title)


def run(browser):
    context = browser.new_context(viewport={"width": 1366, "height": 900})
    customer = context.new_page()
    errors = []
    customer.on("pageerror", lambda exc: errors.append(str(exc)))
    sign_in(customer, "client")
    old_account = context.request.get(BASE + "/api/v1/me").json()
    nav(customer, "Профиль")

    # A second tab shares the cookie. Simulate a successful login in that
    # context without modifying the first tab's locally displayed identity.
    headers = {"X-Platform-Request": "1"}
    login = context.request.post(BASE + "/api/v1/login", headers=headers,
                                 data={"email": "executor@demo.local", "password": PASSWORD})
    assert login.status == 200, login.text()
    new_account = login.json()
    assert old_account["id"] != new_account["id"]

    stale_headers = {**headers, "X-Platform-Account": str(old_account["id"])}
    for method, path, body in [
        ("GET", "/me", None),
        ("PUT", "/profile", {"name": "Stale tab must not rename", "phone": ""}),
        ("POST", "/logout", None),
    ]:
        response = context.request.fetch(BASE + "/api/v1" + path, method=method,
                                         headers=stale_headers, data=body)
        assert response.status == 401, (path, response.status, response.text())
        assert response.json()["code"] == "account_changed"

    for path in ("/events", "/orders/1/photos/1"):
        response = context.request.get(BASE + "/api/v1" + path,
                                       params={"account_context": str(old_account["id"])})
        assert response.status == 401 and response.json()["code"] == "account_changed"

    current_headers = {**headers, "X-Platform-Account": str(new_account["id"])}
    current = context.request.get(BASE + "/api/v1/me", headers=current_headers)
    assert current.status == 200 and current.json() == new_account

    if customer.locator(".header-notifications").is_visible():
        customer.locator(".header-notifications").click()
    expect(customer.get_by_role("heading", name="Вход в платформу")).to_be_visible(timeout=25000)
    expect(customer.get_by_text("В другой вкладке изменился аккаунт.", exact=False)).to_be_visible()
    # The refusal must not clear the new tab's cookie.
    assert context.request.get(BASE + "/api/v1/me", headers=current_headers).json() == new_account
    context.close()

    # Real dispatcher UI, delayed HTTP response, navigating away and back.
    context = browser.new_context(viewport={"width": 1366, "height": 900})
    dispatcher = context.new_page()
    dispatcher.on("pageerror", lambda exc: errors.append(str(exc)))
    sign_in(dispatcher, "admin")
    pending = []

    def hold(route):
        response = route.fetch()
        assert response.status == 200, response.text()
        pending.append((route, response))

    dispatcher.route("**/api/v1/dispatch/preview", hold)
    dispatcher.get_by_role("button", name="Автораспределение").click()
    for _ in range(100):
        if pending:
            break
        dispatcher.wait_for_timeout(100)
    assert len(pending) == 1, "Preview request not captured"
    nav(dispatcher, "Интеграции")
    nav(dispatcher, "Диспетчерская")
    route, response = pending.pop()
    route.fulfill(response=response)
    expect(dispatcher.get_by_role("button", name="Автораспределение")).to_be_enabled()
    expect(dispatcher.get_by_role("button", name="Подтвердить план")).to_have_count(0)
    dispatcher.unroute("**/api/v1/dispatch/preview")
    dispatcher.get_by_role("button", name="Автораспределение").click()
    expect(dispatcher.get_by_role("button", name="Подтвердить план")).to_be_visible(timeout=20000)
    assert not errors, errors
    context.close()
    print("PASS: stale account GET, profile mutation, logout refused; new session preserved; stale dispatch preview discarded after navigation")


if __name__ == "__main__":
    with sync_playwright() as pw:
        browser = pw.chromium.launch(**({"executable_path": os.environ["CHROMIUM_EXECUTABLE"]}
                                      if os.getenv("CHROMIUM_EXECUTABLE") else {}))
        try:
            run(browser)
        finally:
            browser.close()
