"""Real browser regression: API outage, lost response, session revocation.

Use a disposable demo database. Creates one ordinary order; no actual payments.
"""
import datetime as dt
import os
from uuid import uuid4

from playwright.sync_api import expect, sync_playwright
from smoke_interaction_browser import api, BASE, PASSWORD


def sign_in(page, role):
    expect(page.get_by_role("heading", name="Вход в платформу")).to_be_visible(timeout=20000)
    page.get_by_label("Email", exact=True).fill(role + "@demo.local")
    page.get_by_label("Пароль", exact=True).fill(PASSWORD)
    page.get_by_role("button", name="Войти", exact=True).click()
    expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)


def fill_order(page, address):
    page.get_by_role("button", name="+ Новая заявка").click()
    expect(page.locator(".workspace-header h1")).to_have_text("Оформление заказа")
    service = next(s for s in api(page, "GET", "/catalog") if s["skill"] == "general")
    page.get_by_label("Услуга", exact=True).select_option(str(service["id"]))
    page.get_by_label("Опишите задачу").fill("Проверка восстановления отправки")
    page.get_by_role("button", name="Далее →").click()
    page.get_by_label("Автоматически подобрать мастера").uncheck()
    page.get_by_label("Адрес", exact=True).fill(address)
    page.get_by_label("Широта", exact=True).fill("50.12")
    page.get_by_label("Долгота", exact=True).fill("8.69")
    now = dt.datetime.now(dt.timezone.utc)
    page.get_by_label("Начало окна").fill((now + dt.timedelta(minutes=15)).strftime("%Y-%m-%dT%H:%M"))
    page.get_by_label("Конец окна").fill((now + dt.timedelta(hours=3)).strftime("%Y-%m-%dT%H:%M"))
    page.get_by_role("button", name="Далее →").click()
    page.get_by_label("Данные и итоговая стоимость проверены").check()


def run(browser):
    context = browser.new_context(timezone_id="UTC", viewport={"width": 1366, "height": 900})
    customer = context.new_page()
    errors = []
    customer.on("pageerror", lambda error: errors.append(str(error)))

    # At startup a database outage is not an unauthenticated session.
    customer.route("**/api/v1/me", lambda route: route.fulfill(
        status=503, content_type="application/json", body='{"error":"Временная ошибка базы"}'))
    customer.goto(BASE + "/#login")
    expect(customer.get_by_role("heading", name="Не удалось подключиться")).to_be_visible()
    expect(customer.get_by_role("alert")).to_have_text("Временная ошибка базы")
    customer.unroute("**/api/v1/me")
    customer.get_by_role("button", name="Повторить подключение").click()
    sign_in(customer, "client")
    account_id = api(customer, "GET", "/me")["id"]
    key = f"platform:pending-order:{account_id}"
    before = api(customer, "GET", "/orders/summary")["total"]
    address = "V40 " + uuid4().hex[:12]
    fill_order(customer, address)

    attempted = []
    def drop_after_commit(route):
        if route.request.method != "POST":
            route.continue_()
            return
        attempted.append(route.request.post_data_json)
        if len(attempted) == 1:
            result = route.fetch()
            assert result.status == 201, result.text()
            route.abort()
        else:
            route.continue_()

    customer.route("**/api/v1/orders", drop_after_commit)
    # No durable key, no POST. Restore the browser storage and submit.
    customer.evaluate("""() => {
      window.originalSetItem = Storage.prototype.setItem;
      Storage.prototype.setItem = function(key, value) {
        if (key.startsWith('platform:pending-order:')) throw new Error('storage disabled');
        return window.originalSetItem.call(this, key, value);
      };
    }""")
    customer.get_by_role("button", name="Создать заявку", exact=True).click()
    expect(customer.get_by_text("Заявка не отправлена.", exact=False)).to_be_visible()
    assert attempted == []
    assert api(customer, "GET", "/orders/summary")["total"] == before
    customer.evaluate("() => { Storage.prototype.setItem = window.originalSetItem; }")
    customer.get_by_role("button", name="Создать заявку", exact=True).click()
    expect(customer.get_by_role("button", name="Повторить отправку")).to_be_enabled()
    assert customer.evaluate("(key) => JSON.parse(sessionStorage.getItem(key))", key) == attempted[0]

    # Revoke the current session from another independently logged-in device.
    other_context = browser.new_context(timezone_id="UTC")
    other = other_context.new_page()
    other.goto(BASE + "/#login")
    sign_in(other, "client")
    api(other, "POST", "/profile/sessions/revoke-others")
    # Force the normal protected refresh path if the event stream hasn't yet noticed.
    customer.evaluate("""async () => {
      const response = await fetch('/api/v1/me');
      if (response.status !== 401) throw new Error('Revocation not applied');
    }""")
    if customer.get_by_role("button", name="Повторить отправку").is_visible():
        customer.get_by_role("button", name="Повторить отправку").click()
    expect(customer.get_by_role("heading", name="Вход в платформу")).to_be_visible(timeout=25000)
    assert customer.evaluate("(key) => JSON.parse(sessionStorage.getItem(key))", key) == attempted[0]

    sign_in(customer, "client")
    expect(customer.locator(".workspace-header h1")).to_have_text("Оформление заказа")
    expect(customer.get_by_role("button", name="Повторить отправку")).to_be_enabled()
    customer.get_by_role("button", name="Повторить отправку").click()
    expect(customer.locator(".workspace-header h1")).to_have_text("Мои заказы")
    expect(customer.locator(".order-detail")).to_contain_text(address)
    assert attempted[-1] == attempted[0]
    assert api(customer, "GET", "/orders/summary")["total"] == before + 1
    assert customer.evaluate("(key) => sessionStorage.getItem(key)", key) is None

    # A different account on the same tab cannot recover another client's data.
    customer.evaluate("(key) => sessionStorage.setItem(key, 'old private draft')", key)
    customer.route("**/api/v1/notifications", lambda route: route.fulfill(status=401, body="{}"))
    customer.locator(".header-notifications").click()
    expect(customer.get_by_role("heading", name="Вход в платформу")).to_be_visible()
    customer.unroute("**/api/v1/notifications")
    sign_in(customer, "executor")
    expect(customer.locator(".workspace-header h1")).to_have_text("Доступные заявки")
    assert customer.evaluate("(key) => sessionStorage.getItem(key)", key) is None
    assert not errors, errors
    other_context.close()
    context.close()
    print("PASS: startup recovery, storage refusal before POST, committed order with lost response, revoked session, same-account restoration, exactly one order, account-switch cleanup.")


if __name__ == "__main__":
    with sync_playwright() as pw:
        browser = pw.chromium.launch(**({"executable_path": os.environ["CHROMIUM_EXECUTABLE"]}
                                      if os.getenv("CHROMIUM_EXECUTABLE") else {}))
        try:
            run(browser)
        finally:
            browser.close()
