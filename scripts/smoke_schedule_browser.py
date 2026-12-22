"""Browser smoke test for the live schedule and manual recovery flow."""
import datetime as dt
import os

from playwright.sync_api import sync_playwright, expect
from smoke_interaction_browser import api, nav, screenshot, BASE, PASSWORD


def main():
    errors = []
    with sync_playwright() as pw:
        options = {}
        if os.getenv("CHROMIUM_EXECUTABLE"):
            options["executable_path"] = os.environ["CHROMIUM_EXECUTABLE"]
        browser = pw.chromium.launch(**options)

        def login(role):
            context = browser.new_context(viewport={"width": 1366, "height": 900}, timezone_id="UTC")
            page = context.new_page()
            page.on("pageerror", lambda exc: errors.append(str(exc)))
            page.on("dialog", lambda dialog: dialog.accept())
            page.goto(BASE + "/#login")
            page.get_by_label("Email", exact=True).fill(role+"@demo.local")
            page.get_by_label("Пароль", exact=True).fill(PASSWORD)
            page.get_by_role("button", name="Войти", exact=True).click()
            expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
            return page

        client, worker, admin = [login(role) for role in ("client", "executor", "admin")]
        worker_id = api(worker, "GET", "/me")["id"]
        now = dt.datetime.now(dt.timezone.utc)
        api(worker, "PUT", "/location", {"latitude": 50.11, "longitude": 8.68})
        api(worker, "PUT", "/availability", {"online": True})
        api(admin, "PUT", f"/workers/{worker_id}", {"skill": "general", "rating": 90})
        api(worker, "POST", "/shifts", {"starts_at": (now-dt.timedelta(minutes=5)).isoformat(),
                                      "ends_at": (now+dt.timedelta(hours=8)).isoformat()}, 201)
        service = next(s for s in api(client, "GET", "/catalog") if s["skill"] == "general")
        quote = api(client, "POST", "/catalog/quote", {"service_id": service["id"], "duration_minutes": 30})
        orders = []
        for offset in (30, 100):
            order = api(client, "POST", "/orders", {"service_id": service["id"], "duration_minutes": 30,
                "address": f"Браузерный сценарий {offset}", "latitude": 50.11, "longitude": 8.68,
                "window_start": (now+dt.timedelta(minutes=offset)).isoformat(),
                "window_end": (now+dt.timedelta(minutes=offset+45)).isoformat(),
                "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"]}, 201)
            orders.append(order["id"])
            api(admin, "PATCH", f"/orders/{order['id']}", {"status": "offered", "executor": "executor@demo.local"})
        for status in ("accepted", "on_the_way", "arrived", "in_progress"):
            api(worker, "PATCH", f"/orders/{orders[0]}", {"status": status})
        nav(worker, "Активные заказы")
        worker.locator(".order-row").filter(has_text=f"#{orders[0]}").click()
        worker.get_by_label("Осталось минут").fill("200")
        worker.get_by_role("button", name="Сохранить оценку").click()
        expect(worker.get_by_text("Оценка сохранена.", exact=False)).to_be_visible()
        expect(worker.get_by_text("Ожидаемое окончание:", exact=False)).to_be_visible()
        screenshot(worker, "v16-progress-estimate")

        nav(admin, "Диспетчерская")
        monitor = admin.locator(".schedule-monitor")
        expect(monitor).to_be_visible()
        monitor.get_by_role("button", name="Обновить", exact=True).click()
        risk = monitor.locator(".schedule-risk-row").filter(has_text=f"#{orders[1]} ·")
        expect(risk).to_be_visible()
        expect(risk.get_by_text("Прогнозируется опоздание", exact=False)).to_be_visible()
        expect(risk.get_by_role("button", name="Вернуть в подбор")).to_be_enabled()
        screenshot(admin, "v16-risk-monitor")
        admin.set_viewport_size({"width": 390, "height": 844})
        screenshot(admin, "v16-risk-mobile")
        risk.get_by_role("button", name="Вернуть в подбор").click()
        expect(monitor.get_by_text("Заказ возвращён в подбор.", exact=False)).to_be_visible()
        expect(risk).to_have_count(0)
        assert api(client, "GET", f"/orders/{orders[1]}")["status"] == "created"
        assert api(client, "GET", f"/orders/{orders[0]}")["status"] == "in_progress"
        for status in ("awaiting_confirmation",):
            api(worker, "PATCH", f"/orders/{orders[0]}", {"status": status})
        api(client, "PATCH", f"/orders/{orders[0]}", {"status": "completed"})
        api(client, "PATCH", f"/orders/{orders[1]}", {"status": "cancelled"})
        assert not errors, errors
        print("PASS: browser progress estimate, forecast, confirmation, mobile layout, safe requeue")
        browser.close()


if __name__ == "__main__":
    main()
