"""Browser E2E for provider consent, activation and assignment.
Seed membership/availability through the API on a disposable demo database.
"""
from datetime import datetime, timedelta, timezone
from pathlib import Path
import os

from playwright.sync_api import sync_playwright, expect
from smoke import Session

BASE = os.getenv("PLATFORM_URL", "http://localhost:8080")
PW = os.getenv("DEMO_PASSWORD", "LocalDemo123!")
screens = os.getenv("SCREENSHOT_DIR")

owner_api, worker_api, admin_api = Session(), Session(), Session()
owner_api.login("client@demo.local")
master = worker_api.login("executor@demo.local")
admin_api.login("admin@demo.local")
org_id = owner_api.call("/organizations", "POST", {"kind":"company","name":"Сервис Профи"},201)["id"]
invite = owner_api.call(f"/organizations/{org_id}/invitations","POST",{"email":"executor@demo.local","role":"master"},201)["id"]
worker_api.call(f"/organizations/invitations/{invite}/decision","POST",{"accept":True})
now = datetime.now(timezone.utc)
worker_api.call("/location","PUT",{"latitude":55.75,"longitude":37.62})
worker_api.call("/availability","PUT",{"online":True})
admin_api.call(f"/workers/{master['id']}","PUT",{"skill":"general","rating":90})
worker_api.call("/shifts","POST",{"starts_at":(now-timedelta(minutes=2)).isoformat(),"ends_at":(now+timedelta(hours=8)).isoformat()},201)
service = next(s for s in owner_api.call("/catalog") if s["skill"]=="general")

with sync_playwright() as pw:
    browser = pw.chromium.launch(**({"executable_path":os.environ["CHROMIUM_EXECUTABLE"]} if os.getenv("CHROMIUM_EXECUTABLE") else {}))
    errors = []
    def login(role, mobile=False):
        ctx = browser.new_context(viewport={"width":390,"height":844} if mobile else {"width":1440,"height":1000})
        page = ctx.new_page()
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.goto(BASE+"/#login")
        page.get_by_label("Email",exact=True).fill(role+"@demo.local")
        page.get_by_label("Пароль",exact=True).fill(PW)
        page.get_by_role("button",name="Войти",exact=True).click()
        expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
        return ctx,page
    def nav(page,title,mobile=False):
        if mobile: page.get_by_role("button",name="Меню",exact=True).click()
        page.locator(".nav-link").filter(has_text=title).click()
        expect(page.locator(".workspace-header h1")).to_have_text(title)
    def screenshot(page,name):
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth+1"),name+" overflow"
        if screens:
            Path(screens).mkdir(parents=True,exist_ok=True)
            page.screenshot(path=str(Path(screens)/(name+".png")),full_page=True)

    wc, worker=login("executor")
    nav(worker,"Организации")
    worker.get_by_role("button",name="Приём заказов",exact=True).click()
    worker.get_by_role("button",name="Согласен получать заказы").click()
    expect(worker.get_by_text("Согласие на работу обновлено")).to_be_visible()
    expect(worker.get_by_text("Вы подключены",exact=False)).to_be_visible()
    screenshot(worker,"v21-worker-consent")
    oc, owner=login("client")
    nav(owner,"Организации")
    owner.get_by_role("button",name="Приём заказов",exact=True).click()
    owner.get_by_role("button",name="Включить приём",exact=True).click()
    expect(owner.get_by_text("Статус приёма заказов обновлён")).to_be_visible()
    expect(owner.get_by_text("Приём включён",exact=False)).to_be_visible()
    screenshot(owner,"v21-provider-active")
    nav(owner,"Оформление заказа")
    owner.get_by_label("Услуга",exact=True).select_option(str(service["id"]))
    owner.get_by_label("Тип исполнителя",exact=False).select_option("company")
    owner.get_by_role("button",name="Далее →").click()
    owner.get_by_label("Автоматически подобрать мастера").uncheck()
    owner.get_by_label("Адрес",exact=True).fill("Тест компании, 10")
    owner.get_by_label("Широта",exact=True).fill("55.75")
    owner.get_by_label("Долгота",exact=True).fill("37.62")
    local = datetime.now()+timedelta(minutes=30)
    owner.get_by_label("Начало окна").fill(local.strftime("%Y-%m-%dT%H:%M"))
    owner.get_by_label("Конец окна").fill((local+timedelta(hours=3)).strftime("%Y-%m-%dT%H:%M"))
    owner.get_by_role("button",name="Далее →").click()
    expect(owner.locator(".booking-review").get_by_text("Мастер от компании",exact=True)).to_be_visible()
    owner.get_by_label("Данные и итоговая стоимость проверены").check()
    owner.get_by_role("button",name="Создать заявку").click()
    expect(owner.locator(".workspace-header h1")).to_have_text("Мои заказы",timeout=20000)
    ac, admin=login("admin")
    admin.get_by_role("button",name="Автораспределение").click()
    expect(admin.locator(".route-jobs > li > p").filter(has_text="Сервис Профи")).to_be_visible(timeout=20000)
    screenshot(admin,"v21-provider-plan")
    admin.once("dialog", lambda dialog: dialog.accept())
    admin.get_by_role("button",name="Подтвердить план").click()
    expect(admin.locator(".order-detail").get_by_text("Сервис Профи",exact=True)).to_be_visible(timeout=20000)
    nav(worker,"Доступные заявки")
    expect(worker.locator(".order-detail").get_by_text("Сервис Профи",exact=True)).to_be_visible()
    worker.get_by_role("button",name="Принять заявку").click()
    expect(worker.locator(".workspace-header h1")).to_have_text("Активные заказы")
    nav(owner,"Организации")
    owner.get_by_role("button",name="Приём заказов",exact=True).click()
    expect(owner.locator(".provider-card").filter(has_text="Исполнитель 1")).to_be_visible()
    screenshot(owner,"v21-provider-jobs")
    mc,mobile=login("client",True)
    nav(mobile,"Организации",True)
    mobile.get_by_role("button",name="Приём заказов",exact=True).click()
    expect(mobile.get_by_text("Приём включён",exact=False)).to_be_visible()
    screenshot(mobile,"v21-mobile-provider")
    assert not errors,errors
    print("PASS: browser consent, provider activation, booking preference, dispatch plan, acceptance, organization jobs, mobile")
    browser.close()
