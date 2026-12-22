"""Full ordinary order lifecycle through Chromium and a real backend.

Use a fresh disposable demo database. Creates an order, feedback and a demo payout.
No payments are transferred. Requires Playwright Chromium.
"""
import datetime as dt
import os
from urllib.parse import unquote, urlsplit
from uuid import uuid4

from playwright.sync_api import expect, sync_playwright
from smoke_interaction_browser import api, BASE, PASSWORD


def navigate(page, label):
    page.bring_to_front()
    page.locator(".nav-link").filter(has_text=label).click()
    expect(page.locator(".workspace-header h1")).to_have_text(label)


def run(browser):
    errors = []

    def login(role):
        context = browser.new_context(viewport={"width": 1366, "height": 900}, timezone_id="UTC")
        page = context.new_page()
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.on("dialog", lambda dialog: dialog.accept())
        page.goto(BASE + "/#login")
        page.get_by_label("Email", exact=True).fill(role + "@demo.local")
        page.get_by_label("Пароль", exact=True).fill(PASSWORD)
        page.get_by_role("button", name="Войти", exact=True).click()
        expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
        return page

    client, worker, admin = login("client"), login("executor"), login("admin")
    assert api(client, "GET", "/orders/summary")["total"] == 0, "Use a fresh demo database"
    worker_id = api(worker, "GET", "/me")["id"]
    now = dt.datetime.now(dt.timezone.utc)
    api(worker, "PUT", "/location", {"latitude": 50.11, "longitude": 8.68})
    api(worker, "PUT", "/availability", {"online": True})
    api(admin, "PUT", f"/workers/{worker_id}", {"skill": "general", "rating": 90})
    if not any(dt.datetime.fromisoformat(s["starts_at"]) <= now and
               dt.datetime.fromisoformat(s["ends_at"]) >= now + dt.timedelta(hours=3)
               for s in api(worker, "GET", "/shifts")):
        api(worker, "POST", "/shifts", {"starts_at": (now-dt.timedelta(minutes=5)).isoformat(),
                                       "ends_at": (now+dt.timedelta(hours=8)).isoformat()}, 201)
    service = next(s for s in api(client, "GET", "/catalog") if s["skill"] == "general")
    address = "V32 lifecycle " + uuid4().hex[:10]

    navigate(client, "Оформление заказа")
    client.get_by_label("Опишите задачу").fill("Тестовый бытовой ремонт")
    client.get_by_label("Услуга", exact=True).select_option(str(service["id"]))
    client.get_by_role("button", name="Далее →").click()
    client.get_by_label("Адрес", exact=True).fill(address)
    client.get_by_label("Широта", exact=True).fill("50.12")
    client.get_by_label("Долгота", exact=True).fill("8.69")
    client.get_by_label("Автоматически подобрать мастера").uncheck()
    client.get_by_label("Начало окна").fill((now + dt.timedelta(minutes=5)).strftime("%Y-%m-%dT%H:%M"))
    client.get_by_label("Конец окна").fill((now + dt.timedelta(hours=3)).strftime("%Y-%m-%dT%H:%M"))
    client.get_by_role("button", name="Далее →").click()
    client.get_by_label("Данные и итоговая стоимость проверены").check()
    client.get_by_role("button", name="Создать заявку", exact=True).click()
    expect(client.locator(".workspace-header h1")).to_have_text("Мои заказы")
    expect(client.locator(".order-detail")).to_contain_text(address)
    order = next(o for o in api(client, "GET", "/orders") if o["address"] == address)
    order_id = order["id"]
    assert unquote(urlsplit(client.url).fragment) == f"Клиент/orders/{order_id}"
    client.reload()
    expect(client.locator(".order-detail")).to_contain_text(address)

    navigate(admin, "Диспетчерская")
    admin.locator(".order-row").filter(has_text=address).click()
    admin.get_by_label("Email исполнителя").fill("executor@demo.local")
    admin.get_by_role("button", name="Назначить мастера").click()
    expect(admin.locator(".order-detail .status-pill")).to_have_text("Предложена")
    navigate(worker, "Доступные заявки")
    worker.locator(".order-row").filter(has_text=address).click()
    worker.get_by_role("button", name="Принять заявку").click()
    expect(worker.locator(".workspace-header h1")).to_have_text("Активные заказы")
    expect(worker.locator(".order-detail")).to_contain_text(address)
    worker.reload()
    expect(worker.locator(".order-detail")).to_contain_text(address)

    for action, status in (
        ("Выехать", "В пути"),
        ("Подтвердить прибытие", "Прибыл"),
        ("Начать работы", "В работе"),
        ("Завершить работы", "Ожидает подтверждения"),
    ):
        worker.get_by_role("button", name=action, exact=True).click()
        expect(worker.locator(".order-detail .status-pill")).to_have_text(status)

    client.bring_to_front()
    client.reload()
    client.get_by_role("button", name="Подтвердить выполнение", exact=True).click()
    expect(client.locator(".order-detail .status-pill")).to_have_text("Завершена")
    client.get_by_role("button", name="Оставить отзыв").click()
    client.get_by_label("Оценка").select_option("5")
    client.get_by_label("Комментарий").fill("Проверка V32")
    client.locator(".review-form").get_by_role("button", name="Отправить").click()
    expect(client.locator(".order-detail")).to_contain_text("Отзыв: 5/5")
    finance = api(worker, "GET", "/finance")
    entries = [e for e in finance["entries"] if e["order_id"] == order_id]
    assert len(entries) == 1
    entry = entries[0]
    assert entry["gross_minor"] == order["price_minor"]
    assert entry["net_minor"] + entry["commission_minor"] == entry["gross_minor"]
    amount = finance["totals"]["available_minor"]
    assert amount > 0

    # Drop only the response after the database has committed the payout.
    navigate(worker, "Выплаты")
    worker.get_by_label("Сумма, ₽").fill(f"{amount/100:.2f}")
    sent = []

    def drop_after_commit(route):
        if route.request.method != "POST":
            route.continue_()
            return
        sent.append(route.request.post_data_json)
        if len(sent) == 1:
            result = route.fetch()
            assert result.status == 201, result.text()
            route.abort()
        else:
            route.continue_()

    worker.route("**/api/v1/payouts", drop_after_commit)
    worker.get_by_role("button", name="Создать заявку", exact=True).click()
    expect(worker.get_by_role("button", name="Повторить отправку выплаты")).to_be_enabled()
    worker.reload()
    expect(worker.get_by_role("button", name="Повторить отправку выплаты")).to_be_enabled()
    assert api(worker, "GET", "/finance")["totals"]["available_minor"] == 0
    worker.get_by_role("button", name="Повторить отправку выплаты").click()
    expect(worker.get_by_text("Заявка на выплату создана", exact=True)).to_be_visible()
    assert len(sent) == 2 and sent[0] == sent[1]
    payouts = api(worker, "GET", "/payouts")
    assert len(payouts) == 1 and payouts[0]["amount_minor"] == amount
    assert worker.evaluate("Object.keys(sessionStorage).filter(k=>k.startsWith('platform:pending-payout:')).length") == 0

    navigate(admin, "Выплаты")
    admin.locator("article").filter(has_text=f"#{payouts[0]['id']} ·").get_by_role("button", name="Учесть выплату").click()
    expect(admin.get_by_text("Решение сохранено", exact=True)).to_be_visible()
    assert api(worker, "GET", "/finance")["totals"]["paid_minor"] == amount
    assert api(worker, "GET", "/payouts")[0]["status"] == "paid"
    assert not errors, errors
    print("PASS: real browser: wizard, deep links, administrator assignment, all status actions, customer confirmation, review, single settlement, lost payout response + reload, single payout, administrator resolution")


if __name__ == "__main__":
    with sync_playwright() as pw:
        browser = pw.chromium.launch(**({"executable_path": os.environ["CHROMIUM_EXECUTABLE"]}
                                      if os.getenv("CHROMIUM_EXECUTABLE") else {}))
        try:
            run(browser)
        finally:
            browser.close()
