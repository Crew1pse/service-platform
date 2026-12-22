"""Browser end-to-end organization flow on disposable demo data."""
import os
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

BASE = os.getenv("PLATFORM_URL", "http://localhost:8080")
PW = os.getenv("DEMO_PASSWORD", "LocalDemo123!")
screens = os.getenv("SCREENSHOT_DIR")

with sync_playwright() as pw:
    browser = pw.chromium.launch(**({"executable_path": os.environ["CHROMIUM_EXECUTABLE"]} if os.getenv("CHROMIUM_EXECUTABLE") else {}))
    errors = []
    def login(role, mobile=False):
        context = browser.new_context(viewport={"width":390,"height":844} if mobile else {"width":1440,"height":1000})
        page = context.new_page()
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.goto(BASE+"/#login")
        page.get_by_label("Email", exact=True).fill(role+"@demo.local")
        page.get_by_label("Пароль", exact=True).fill(PW)
        page.get_by_role("button", name="Войти", exact=True).click()
        expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
        return context,page
    def nav(page, name, mobile=False):
        if mobile: page.get_by_role("button", name="Меню", exact=True).click()
        page.locator(".nav-link").filter(has_text=name).click()
        expect(page.locator(".workspace-header h1")).to_have_text(name)
    def screenshot(page,name):
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth+1"), name+" overflow"
        if screens:
            Path(screens).mkdir(parents=True,exist_ok=True)
            page.screenshot(path=str(Path(screens)/(name+".png")), full_page=True)

    oc, owner = login("client")
    nav(owner,"Организации")
    owner.get_by_label("Название организации",exact=True).fill("Строй Сервис")
    owner.get_by_role("button",name="Создать организацию").click()
    expect(owner.locator(".org-content h2")).to_have_text("Строй Сервис")
    owner.get_by_label("Email сотрудника",exact=True).fill("executor@demo.local")
    owner.get_by_role("button",name="Отправить приглашение").click()
    expect(owner.get_by_text("Приглашение отправлено")).to_be_visible()
    owner.get_by_role("button",name="Приглашения",exact=True).click()
    expect(owner.get_by_text("executor@demo.local")).to_be_visible()
    wc, worker = login("executor")
    nav(worker,"Организации")
    worker.get_by_role("button",name="Принять",exact=True).click()
    expect(worker.get_by_text("Приглашение принято")).to_be_visible()
    worker.locator(".org-choice").filter(has_text="Строй Сервис").click()
    expect(worker.locator(".org-content h2")).to_have_text("Строй Сервис")
    expect(worker.get_by_role("button",name="Отправить приглашение")).to_have_count(0)
    owner.get_by_role("button",name="Обновить",exact=True).click()
    owner.get_by_role("button",name="Сотрудники",exact=True).click()
    expect(owner.get_by_text("Исполнитель 1",exact=True)).to_be_visible()
    screenshot(owner,"v20-company-members")
    owner.get_by_role("button",name="Бригады",exact=True).click()
    owner.get_by_label("Название бригады",exact=True).fill("Монтаж")
    owner.get_by_role("button",name="Создать бригаду",exact=True).click()
    expect(owner.get_by_text("Бригада создана",exact=True)).to_be_visible()
    owner.get_by_role("button",name="Открыть состав").click()
    owner.get_by_label("Email мастера организации",exact=True).fill("executor@demo.local")
    owner.get_by_label("Роль в бригаде").select_option("leader")
    owner.get_by_role("button",name="Добавить в бригаду").click()
    expect(owner.locator("article p").filter(has_text="Бригадир")).to_be_visible()
    screenshot(owner,"v20-company-teams")
    ac, admin = login("admin")
    nav(admin,"Компании и бригады")
    expect(admin.get_by_text("Строй Сервис",exact=True)).to_be_visible()
    screenshot(admin,"v20-admin-organizations")
    mc, mobile = login("client",True)
    nav(mobile,"Организации",True)
    expect(mobile.locator(".org-content h2")).to_have_text("Строй Сервис")
    screenshot(mobile,"v20-mobile-organizations")
    assert not errors, errors
    print("PASS: browser company creation, invitation, acceptance, member access, brigade leader, admin directory, mobile layout")
    browser.close()
