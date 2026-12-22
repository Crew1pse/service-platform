"""Browser regression for order wizard, lost response recovery, and chat.

Run on a disposable demo database through the frontend HTTP gateway.
Optional: CHROMIUM_EXECUTABLE for a preinstalled Chromium, SCREENSHOT_DIR.
Requires Python Playwright and a Chromium-compatible browser.
"""
import datetime as dt
import os
from pathlib import Path
from uuid import uuid4

from playwright.sync_api import sync_playwright, expect

BASE = os.getenv("PLATFORM_URL", "http://localhost:8080")
PASSWORD = os.getenv("DEMO_PASSWORD", "LocalDemo123!")
HEADERS = {"X-Platform-Request": "1"}
SCREENSHOTS = os.getenv("SCREENSHOT_DIR")


def api(page, method, path, body=None, status=200):
    response = page.context.request.fetch(BASE + "/api/v1" + path, method=method, headers=HEADERS, data=body)
    assert response.status == status, (path, response.status, response.text())
    return response.json()


def nav(page, title):
    page.locator(".nav-link").filter(has_text=title).click()
    expect(page.locator(".workspace-header h1")).to_have_text(title)


def screenshot(page, name):
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth+1"), f"Overflow: {name}"
    if SCREENSHOTS:
        Path(SCREENSHOTS).mkdir(parents=True, exist_ok=True)
        page.screenshot(path=str(Path(SCREENSHOTS)/(name+".png")), full_page=True)


def main():
    errors = []
    with sync_playwright() as pw:
        options = {}
        executable = os.getenv("CHROMIUM_EXECUTABLE")
        if executable:
            options["executable_path"] = executable
        browser = pw.chromium.launch(**options)
        def login(role):
            context = browser.new_context(viewport={"width": 1366, "height": 900}, timezone_id="UTC")
            page = context.new_page()
            page.on("pageerror", lambda e: errors.append(str(e)))
            page.goto(BASE + "/#login")
            page.get_by_label("Email", exact=True).fill(role+"@demo.local")
            page.get_by_label("Пароль", exact=True).fill(PASSWORD)
            page.get_by_role("button", name="Войти", exact=True).click()
            expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
            return page

        client, worker, admin = login("client"), login("executor"), login("admin")
        client.bring_to_front()
        services = api(client, "GET", "/catalog")
        service = next(s for s in services if s["skill"] == "general")
        worker_id = api(worker, "GET", "/me")["id"]
        now = dt.datetime.now(dt.timezone.utc)
        api(worker, "PUT", "/location", {"latitude": 50.11, "longitude": 8.68})
        api(worker, "PUT", "/availability", {"online": True})
        api(admin, "PUT", f"/workers/{worker_id}", {"skill": "general", "rating": 90})
        if not any(dt.datetime.fromisoformat(s["starts_at"]) <= now and dt.datetime.fromisoformat(s["ends_at"]) >= now+dt.timedelta(hours=3) for s in api(worker, "GET", "/shifts")):
            api(worker, "POST", "/shifts", {"starts_at": (now-dt.timedelta(minutes=5)).isoformat(), "ends_at": (now+dt.timedelta(hours=8)).isoformat()}, 201)
        total = api(client, "GET", "/orders/summary")["total"]
        nav(client, "Оформление заказа")
        client.get_by_label("Опишите задачу").fill("Согласование времени визита")
        client.get_by_label("Услуга", exact=True).select_option(str(service["id"]))
        client.get_by_role("button", name="Далее →").click()
        expect(client.get_by_role("heading", name="Где и когда провести работы?")).to_be_visible()
        address = "V14 browser " + uuid4().hex
        client.get_by_label("Автоматически подобрать мастера").uncheck()
        client.get_by_label("Адрес", exact=True).fill(address)
        client.get_by_role("button", name="Далее →").click()
        expect(client.get_by_role("heading", name="Где и когда провести работы?")).to_be_visible()
        client.get_by_label("Широта", exact=True).fill("50.12")
        client.get_by_label("Долгота", exact=True).fill("8.69")
        client.get_by_label("Начало окна").fill((now+dt.timedelta(minutes=20)).strftime("%Y-%m-%dT%H:%M"))
        client.get_by_label("Конец окна").fill((now+dt.timedelta(hours=3)).strftime("%Y-%m-%dT%H:%M"))
        client.get_by_role("button", name="Далее →").click()
        expect(client.get_by_role("heading", name="Проверьте заказ")).to_be_visible()
        expect(client.locator(".quote-total")).not_to_have_text("—")
        expect(client.get_by_role("button", name="Создать заявку", exact=True)).to_be_disabled()
        client.get_by_role("button", name="← Назад").click()
        expect(client.get_by_label("Адрес", exact=True)).to_have_value(address)
        client.get_by_role("button", name="Далее →").click()
        client.get_by_label("Данные и итоговая стоимость проверены").check()
        screenshot(client, "v14-review")
        sent = []
        def drop_first(route):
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
        client.route("**/api/v1/orders", drop_first)
        client.get_by_role("button", name="Создать заявку", exact=True).click()
        expect(client.get_by_role("button", name="Повторить отправку")).to_be_enabled()
        client.reload()
        expect(client.get_by_role("button", name="Повторить отправку")).to_be_enabled(timeout=20000)
        client.get_by_role("button", name="Повторить отправку").click()
        expect(client.locator(".workspace-header h1")).to_have_text("Мои заказы", timeout=20000)
        assert len(sent) == 2 and sent[0] == sent[1]
        assert api(client, "GET", "/orders/summary")["total"] == total+1
        item = next(o for o in api(client, "GET", "/orders") if o["address"] == address)
        order_id = item["id"]
        assert client.evaluate("Object.keys(sessionStorage).filter(k=>k.startsWith('platform:pending-order:')).length") == 0

        api(admin, "PATCH", f"/orders/{order_id}", {"status":"offered", "executor":"executor@demo.local"})
        worker.bring_to_front()
        nav(worker, "Доступные заявки")
        worker.locator(".order-row").filter(has_text=address).click()
        worker.get_by_role("button", name="Принять заявку").click()
        expect(worker.locator(".workspace-header h1")).to_have_text("Активные заказы")
        client.bring_to_front()
        client.get_by_role("button", name="↻ Обновить", exact=True).first.click()
        client.get_by_role("button", name="Открыть чат").click()
        expect(client.locator(".chat-stream")).to_be_visible()
        client.get_by_label("Сообщение", exact=True).fill("Здравствуйте, когда будете? <b>текст</b>")
        client.get_by_role("button", name="Отправить", exact=True).click()
        expect(client.locator(".chat-bubble.mine")).to_contain_text("<b>текст</b>")
        assert client.locator(".chat-bubble p b").count() == 0

        worker.bring_to_front()
        nav(worker, "Уведомления")
        alert = worker.locator("article").filter(has_text=f"Новое сообщение по заказу #{order_id}")
        alert.get_by_role("button", name="Открыть", exact=True).click()
        expect(worker.locator(".workspace-header h1")).to_have_text("Активные заказы")
        expect(worker.locator(".chat-stream")).to_contain_text("Здравствуйте, когда будете?")
        worker.get_by_label("Сообщение", exact=True).fill("Буду в согласованное время.")
        worker.get_by_role("button", name="Отправить", exact=True).click()
        expect(worker.locator(".chat-bubble.mine")).to_contain_text("Буду в согласованное время.")
        client.bring_to_front()
        expect(client.locator(".chat-stream")).to_contain_text("Буду в согласованное время.", timeout=15000)
        screenshot(client, "v14-chat")
        client.set_viewport_size({"width":390,"height":844})
        screenshot(client, "v14-chat-mobile")
        api(admin, "PATCH", f"/orders/{order_id}", {"status":"cancelled"})
        expect(client.get_by_text("Заказ закрыт. История доступна для чтения.")).to_be_visible(timeout=15000)
        expect(client.get_by_role("button", name="Отправить", exact=True)).to_have_count(0)
        assert not errors, errors
        print("PASS: real Chromium, 3-step wizard, required fields, lost HTTP response + reload, single order, chat notification navigation, both-way messages, plain text, mobile overflow, read-only closure")
        browser.close()


if __name__ == "__main__":
    main()
