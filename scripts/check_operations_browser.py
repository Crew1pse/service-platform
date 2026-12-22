"""Browser smoke test for operations panel on an isolated demo installation."""
import os
from datetime import datetime, timedelta, timezone

from playwright.sync_api import expect, sync_playwright
from smoke import Session
from smoke_interaction_browser import BASE, PASSWORD


def main():
    owner=Session()
    owner.login("client@demo.local")
    service=next(s for s in owner.call("/catalog") if s["skill"]=="general")
    quote=owner.call("/catalog/quote","POST",{"service_id":service["id"],"duration_minutes":15})
    now=datetime.now(timezone.utc)
    order=owner.call("/orders","POST",{"service_id":service["id"],"duration_minutes":15,
        "quote_revision":quote["revision"],"quote_price_minor":quote["price_minor"],
        "address":"Synthetic monitoring test","latitude":-70.1,"longitude":15.6,
        "window_start":(now+timedelta(minutes=30)).isoformat(),
        "window_end":(now+timedelta(hours=2)).isoformat(),"provider_preference":"any","auto_match":True},201)
    errors=[]
    try:
        with sync_playwright() as pw:
            exe=os.getenv("CHROMIUM_EXECUTABLE")
            browser=pw.chromium.launch(**({"executable_path":exe} if exe else {}))
            page=browser.new_page(viewport={"width":1366,"height":900})
            page.on("pageerror",lambda e: errors.append(str(e)))
            page.goto(BASE+"/#login")
            page.get_by_label("Email",exact=True).fill("admin@demo.local")
            page.get_by_label("Пароль",exact=True).fill(PASSWORD)
            page.get_by_role("button",name="Войти",exact=True).click()
            expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
            page.locator(".nav-link").filter(has_text="Интеграции").click()
            expect(page.get_by_role("heading",name="Очередь автоподбора")).to_be_visible(timeout=15000)
            expect(page.get_by_role("heading",name="Экземпляр API")).to_be_visible()
            expect(page.locator("table tbody tr")).not_to_have_count(0)
            expect(page.get_by_text("Соединения PostgreSQL",exact=True)).to_be_visible()
            expect(page.get_by_text("Python / FastAPI",exact=True)).to_be_visible()
            page.get_by_role("button",name="Проверить",exact=True).click()
            expect(page.get_by_role("button",name="Проверить",exact=True)).to_be_enabled(timeout=15000)
            page.set_viewport_size({"width":390,"height":844})
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
            assert not errors,errors
            browser.close()
        print("PASS: live service checks, geographic queue, local process metrics, refresh, mobile layout")
    finally:
        owner.call(f"/orders/{order['id']}","PATCH",{"status":"cancelled"})


if __name__=="__main__":
    main()
