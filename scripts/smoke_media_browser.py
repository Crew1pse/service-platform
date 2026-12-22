"""Browser smoke test: authenticated photo gallery and push-driven chat."""
import datetime as dt
import os

from playwright.sync_api import sync_playwright, expect
from smoke_interaction_browser import api, nav, screenshot, BASE, PASSWORD
from smoke_media_live import png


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
            with page.expect_response(lambda response: response.url.split("?", 1)[0].endswith("/api/v1/events") and response.status == 200, timeout=15000):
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
        order = api(client, "POST", "/orders", {"service_id": service["id"], "duration_minutes": 30,
            "address": "Браузерная проверка фотографий", "latitude": 50.11, "longitude": 8.68, "auto_match": False,
            "window_start": (now+dt.timedelta(minutes=30)).isoformat(),
            "window_end": (now+dt.timedelta(hours=3)).isoformat(),
            "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"]}, 201)
        path = f"/orders/{order['id']}"
        nav(client, "Мои заказы")
        client.locator(".order-row").filter(has_text=f"#{order['id']}").click()
        gallery = client.locator(".order-photos")
        gallery.locator("input[type=file]").set_input_files({"name":"problem.png", "mimeType":"image/png", "buffer":png(120)})
        expect(gallery.get_by_role("button", name="Прикрепить фото")).to_be_enabled()
        gallery.get_by_role("button", name="Прикрепить фото").click()
        expect(gallery.locator(".photo-card")).to_have_count(1)
        expect(gallery.get_by_text("Фотография сохранена")).to_be_visible()
        assert gallery.locator(".photo-card img").first.evaluate("(image) => image.complete && image.naturalWidth > 0")
        screenshot(client, "v17-photos-client")
        api(admin, "PATCH", path, {"status": "offered", "executor": "executor@demo.local"})
        nav(worker, "Доступные заявки")
        worker.locator(".order-row").filter(has_text=f"#{order['id']}").click()
        expect(worker.locator(".photo-card")).to_have_count(1)
        api(worker, "PATCH", path, {"status": "accepted"})
        nav(worker, "Активные заказы")
        worker.locator(".order-row").filter(has_text=f"#{order['id']}").click()
        expect(client.get_by_role("button", name="Открыть чат")).to_be_visible(timeout=5000)
        client.get_by_role("button", name="Открыть чат").click()
        worker.get_by_role("button", name="Открыть чат").click()
        worker.get_by_label("Сообщение", exact=True).fill("Сообщение через SSE")
        worker.get_by_role("button", name="Отправить", exact=True).click()
        expect(client.locator(".chat-stream").get_by_text("Сообщение через SSE", exact=True)).to_be_visible(timeout=5000)
        worker_gallery = worker.locator(".order-photos")
        worker_gallery.locator("input[type=file]").set_input_files({"name":"result.png", "mimeType":"image/png", "buffer":png(180)})
        worker_gallery.get_by_role("button", name="Прикрепить фото").click()
        expect(worker_gallery.locator(".photo-card")).to_have_count(2)
        expect(gallery.locator(".photo-card")).to_have_count(2, timeout=5000)
        screenshot(worker, "v17-photos-worker")
        client.set_viewport_size({"width":390,"height":844})
        screenshot(client, "v17-photos-mobile")
        for status in ("on_the_way","arrived","in_progress","awaiting_confirmation"):
            api(worker, "PATCH", path, {"status":status})
        api(client, "PATCH", path, {"status":"completed"})
        expect(gallery.get_by_text("Фотографии доступны только для просмотра.")).to_be_visible(timeout=5000)
        assert not errors, errors
        print("PASS: browser SSE connection, live chat, live gallery update, mobile layout, read-only closure")
        browser.close()


if __name__ == "__main__":
    main()
