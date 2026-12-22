"""Browser smoke test against the synthetic 1,000-worker fixture."""
import os

from playwright.sync_api import expect, sync_playwright
from smoke_interaction_browser import BASE, PASSWORD


def main():
    errors=[]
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
        page.locator(".nav-link").filter(has_text="Исполнители").click()
        expect(page.get_by_text("Мастеров на странице: 50",exact=True)).to_be_visible()
        first=page.locator("article").filter(has_text="@demo.local").first
        expect(first).to_be_visible()
        page.get_by_role("button",name="Следующие",exact=True).click()
        expect(page.get_by_role("button",name="Предыдущие",exact=True)).to_be_enabled()
        expect(first).to_have_count(0)
        page.get_by_role("button",name="Предыдущие",exact=True).click()
        expect(first).to_be_visible()
        page.get_by_label("Поиск мастера").fill("load-worker-1000@example.invalid")
        page.get_by_role("button",name="Найти",exact=True).click()
        expect(page.get_by_text("Мастеров на странице: 1",exact=True)).to_be_visible()
        expect(page.get_by_text("load-worker-1000@example.invalid",exact=True)).to_be_visible()
        expect(page.get_by_role("button",name="Следующие",exact=True)).to_be_disabled()
        page.locator(".nav-link").filter(has_text="Планировщик").click()
        expect(page.get_by_label("Поиск мастера")).to_be_visible()
        page.get_by_label("Поиск мастера").fill("load-worker-1@example.invalid")
        page.get_by_role("button",name="Найти",exact=True).click()
        expect(page.get_by_text("Мастеров на странице: 1",exact=True)).to_be_visible()
        with page.expect_response(lambda r:"/api/v1/schedule?" in r.url and "worker_id=" in r.url) as response:
            page.get_by_label("Мастер",exact=True).select_option(label="Тестовый мастер 1")
        result=response.value.json()
        assert len(result["orders"])==2 and len(result["crew"])==1
        assert len({v["executor_id"] for v in result["orders"]+result["crew"]})==1
        assert not errors,errors
        browser.close()
        print("PASS: browser 50-worker pages, back/next, email search and server-side calendar filter")


if __name__=="__main__":
    main()
