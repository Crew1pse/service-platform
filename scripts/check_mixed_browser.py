"""Browser checks for active bookings prepared by smoke_mixed_schedule.py."""
import os

from playwright.sync_api import expect, sync_playwright
from smoke_interaction_browser import BASE, PASSWORD


def check_mixed_browser(org_name):
    errors=[]
    with sync_playwright() as pw:
        exe=os.getenv("CHROMIUM_EXECUTABLE")
        browser=pw.chromium.launch(**({"executable_path":exe} if exe else {}))
        def login(role, mobile=False):
            context=browser.new_context(viewport={"width":390,"height":844} if mobile else {"width":1366,"height":900},
                                        timezone_id="UTC")
            page=context.new_page()
            page.on("pageerror",lambda e: errors.append(str(e)))
            page.goto(BASE+"/#login")
            page.get_by_label("Email",exact=True).fill(role+"@demo.local")
            page.get_by_label("Пароль",exact=True).fill(PASSWORD)
            page.get_by_role("button",name="Войти",exact=True).click()
            expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
            return page
        def navigate(page,title,mobile=False):
            if mobile:
                page.get_by_role("button",name="Меню",exact=True).click()
            page.locator(".nav-link").filter(has_text=title).click()
            expect(page.locator(".workspace-header h1")).to_have_text(title)
        admin=login("admin")
        navigate(admin,"Планировщик")
        expect(admin.locator(".week-event.crew-work")).to_have_count(4,timeout=15000)
        expect(admin.locator(".week-event.order:not(.crew-work)")).to_have_count(2)
        admin.get_by_role("button",name="День",exact=True).click()
        expect(admin.locator(".timeline-order.crew-work")).to_have_count(4)
        expect(admin.locator(".timeline-order:not(.crew-work)")).to_have_count(2)
        admin.get_by_role("button",name="Неделя",exact=True).click()
        admin.locator(".week-event.crew-work").first.click()
        expect(admin.locator(".workspace-header h1")).to_have_text("Сложные заказы")
        navigate(admin,"Диспетчерская")
        admin.get_by_role("checkbox",name="Только визиты с предупреждениями").uncheck()
        group=admin.locator(".schedule-risk-row").filter(has_text="Сложный заказ").first
        expect(group).to_be_visible()
        group.get_by_role("button",name="Открыть заявку").click()
        expect(admin.locator(".workspace-header h1")).to_have_text("Сложные заказы")
        worker=login("executor",True)
        navigate(worker,"Расписание",True)
        expect(worker.locator(".week-event.crew-work")).to_have_count(2)
        expect(worker.locator(".week-event.order:not(.crew-work)")).to_have_count(2)
        assert worker.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
        owner=login("client",True)
        navigate(owner,"Организации",True)
        owner.get_by_role("button",name=org_name,exact=False).click()
        owner.get_by_role("button",name="Приём заказов",exact=True).click()
        expect(owner.get_by_role("heading",name="Загрузка организации")).to_be_visible(timeout=15000)
        expect(owner.get_by_text("Человеко-часов на 24 ч",exact=True)).to_be_visible()
        assert owner.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
        assert not errors,errors
        browser.close()
        print("PASS: mixed day/week calendar, crew navigation from monitor, mobile worker calendar and company workload")
