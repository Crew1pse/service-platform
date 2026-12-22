"""Browser E2E for specialty-specific creation and automatic matching."""
import os
from datetime import datetime, timedelta, timezone
from uuid import uuid4

from playwright.sync_api import sync_playwright, expect
from smoke import Session

BASE = os.getenv("PLATFORM_URL", "http://localhost:8080")
PASSWORD = os.getenv("DEMO_PASSWORD", "LocalDemo123!")
owner, first, second, admin = [Session() for _ in range(4)]
owner.login("client@demo.local")
users = [first.login("executor@demo.local"), second.login("executor2@demo.local")]
admin.login("admin@demo.local")
now = datetime.now(timezone.utc)
org = owner.call("/organizations","POST",{"kind":"company","name":"Browser Crew "+uuid4().hex[:8]},201)["id"]
root = f"/organizations/{org}"
provider = owner.call(root+"/providers")["items"][0]["id"]
for worker, user in zip([first,second],users):
    worker.call("/location","PUT",{"latitude":50.11,"longitude":8.68})
    worker.call("/availability","PUT",{"online":True})
    admin.call(f"/workers/{user['id']}","PUT",{"skill":"electrical" if worker is first else "plumbing","rating":90})
    admin.call(f"/workers/{user['id']}/competencies","PUT",{"codes":[]})
    if not any(datetime.fromisoformat(s["starts_at"])<=now<datetime.fromisoformat(s["ends_at"]) for s in worker.call("/shifts")):
        worker.call("/shifts","POST",{"starts_at":(now-timedelta(minutes=2)).isoformat(),"ends_at":(now+timedelta(hours=5)).isoformat()},201)
    invite=owner.call(root+"/invitations","POST",{"email":user["email"],"role":"master"},201)["id"]
    worker.call(f"/organizations/invitations/{invite}/decision","POST",{"accept":True})
    worker.call(root+f"/providers/{provider}/consent","PUT",{"enabled":True})
owner.call(root+f"/providers/{provider}/status","PUT",{"enabled":True})

with sync_playwright() as pw:
    executable = os.getenv("CHROMIUM_EXECUTABLE")
    browser = pw.chromium.launch(**({"executable_path": executable} if executable else {}))
    errors = []
    def login(role, page_name, mobile=False):
        ctx = browser.new_context(viewport={"width":390,"height":844} if mobile else {"width":1440,"height":1000})
        page=ctx.new_page()
        page.on("pageerror",lambda e: errors.append(str(e)))
        page.goto(BASE+"/#login")
        page.get_by_label("Email",exact=True).fill(role+"@demo.local")
        page.get_by_label("Пароль",exact=True).fill(PASSWORD)
        page.get_by_role("button",name="Войти",exact=True).click()
        expect(page.locator(".workspace-header h1")).to_be_visible(timeout=20000)
        if mobile: page.get_by_role("button",name="Меню",exact=True).click()
        page.locator(".nav-link").filter(has_text=page_name).click()
        expect(page.locator(".workspace-header h1")).to_have_text(page_name)
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
        return ctx,page

    ctx,client=login("client","Сложные заказы",True)
    client.get_by_role("button",name="Создать заявку").click()
    label="Проверка UI "+uuid4().hex[:8]
    client.get_by_label("Специальность старшего мастера").select_option("plumbing")
    client.get_by_label("Специальность мастера 2").select_option("electrical")
    client.get_by_label("Автоматически подбирать состав").check()
    client.get_by_label("Описание работ").fill(label)
    client.get_by_label("Адрес",exact=True).fill("Тестовый объект")
    client.get_by_label("Широта").fill("50.11")
    client.get_by_label("Долгота").fill("8.68")
    client.get_by_role("button",name="Рассчитать стоимость").click()
    client.get_by_text("Стоимость заказа:", exact=False).wait_for()
    client.get_by_role("button",name="Отправить заявку").click()
    entry=client.locator(".crew-entry").filter(has_text=label)
    expect(entry.get_by_text("Подтверждение состава",exact=True)).to_be_visible(timeout=25000)
    assert client.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
    actx,dispatcher=login("admin","Сложные заказы")
    dispatch_entry=dispatcher.locator(".crew-entry").filter(has_text=label)
    expect(dispatch_entry.get_by_text("Сантехника · Электрика",exact=True)).to_be_visible()
    expect(dispatch_entry.get_by_text("Подтверждение состава",exact=True)).to_be_visible(timeout=15000)
    wctx,worker=login("executor","Работа в бригаде")
    widget=worker.locator(".crew-entry").filter(has_text=label)
    widget.get_by_role("button",name="Принять участие").click()
    expect(widget.get_by_text("Принял",exact=True)).to_be_visible(timeout=15000)
    w2ctx,worker2=login("executor2","Работа в бригаде",True)
    widget2=worker2.locator(".crew-entry").filter(has_text=label)
    widget2.get_by_role("button",name="Принять участие").click()
    expect(widget2.get_by_text("Состав согласован",exact=True)).to_be_visible(timeout=15000)
    client.get_by_role("button",name="Обновить").click()
    expect(entry.get_by_text("Состав согласован",exact=True)).to_be_visible(timeout=15000)
    assert not errors,errors
    client.on("dialog",lambda d:d.accept())
    entry.get_by_role("button",name="Отменить заявку").click()
    expect(entry.get_by_text("Отменено",exact=True)).to_be_visible(timeout=15000)
    for context in [ctx,actx,wctx,w2ctx]: context.close()
    browser.close()
    print("PASS: Vue mobile creation with distinct specialties, automatic matching, administrator roster and both confirmations")
