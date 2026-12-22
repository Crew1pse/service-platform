"""Browser E2E for quoted mixed crews and financial dashboards."""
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
for o in owner.call("/organizations")["items"]:
    if o["role"]=="owner":
        for p in owner.call(f"/organizations/{o['id']}/providers")["items"]:
            if p["status"]=="active":
                owner.call(f"/organizations/{o['id']}/providers/{p['id']}/status","PUT",{"enabled":False})
org_name="Browser finance "+uuid4().hex[:8]
org = owner.call("/organizations","POST",{"kind":"company","name":org_name},201)["id"]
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
        ctx = browser.new_context(timezone_id="UTC",viewport={"width":390,"height":844} if mobile else {"width":1440,"height":1000})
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
    client.get_by_label("Можно начать с").fill((now+timedelta(minutes=10)).strftime("%Y-%m-%dT%H:%M"))
    client.get_by_label("Необходимо закончить до").fill((now+timedelta(hours=2)).strftime("%Y-%m-%dT%H:%M"))
    client.get_by_label("Длительность, мин").fill("30")
    expect(client.get_by_role("button",name="Отправить заявку")).to_be_disabled()
    expect(client.get_by_label("Услуга позиции 1")).not_to_have_value("0")
    expect(client.get_by_label("Услуга позиции 2")).not_to_have_value("0")
    client.get_by_role("button",name="Рассчитать стоимость").click()
    client.get_by_text("Стоимость заказа:", exact=False).wait_for()
    client.get_by_label("Длительность, мин").fill("31")
    expect(client.get_by_role("button",name="Отправить заявку")).to_be_disabled()
    client.get_by_role("button",name="Рассчитать стоимость").click()
    expect(client.get_by_role("button",name="Отправить заявку")).to_be_enabled()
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
    expect(widget.get_by_text("Ваше вознаграждение при завершении",exact=True)).to_be_visible()
    expect(widget2.get_by_text("Ваше вознаграждение при завершении",exact=True)).to_be_visible()
    widget.get_by_role("button",name="Прибыл на объект").click()
    widget2.get_by_role("button",name="Прибыл на объект").click()
    worker2.get_by_role("button",name="Обновить").click()
    expect(widget2.get_by_role("button",name="Начать работы")).to_be_enabled(timeout=15000)
    widget2.get_by_role("button",name="Начать работы").click()
    worker.get_by_role("button",name="Обновить").click()
    widget.get_by_role("button",name="Завершил работу").click()
    expect(widget.get_by_role("button",name="Завершил работу")).to_have_count(0,timeout=15000)
    worker2.get_by_role("button",name="Обновить").click()
    widget2.get_by_role("button",name="Завершил работу").click()
    expect(widget2.get_by_role("button",name="Завершил работу")).to_have_count(0,timeout=15000)
    client.get_by_role("button",name="Обновить").click()
    expect(entry.get_by_text("Ожидает клиента",exact=True)).to_be_visible(timeout=15000)
    # The live feed may refresh between locator resolution and click.
    # Retry only while the same action is visible; the backend rejects replays.
    for _ in range(3):
        confirmation=entry.get_by_role("button",name="Подтвердить завершение")
        if not confirmation.count():
            break
        expect(confirmation).to_be_enabled(timeout=15000)
        confirmation.scroll_into_view_if_needed()
        confirmation.click()
        client.wait_for_timeout(350)
        if entry.get_by_text("Завершено",exact=True).count():
            break
    expect(entry.get_by_text("Завершено",exact=True)).to_be_visible(timeout=15000)
    worker.locator(".nav-link").filter(has_text="Доходы").click()
    expect(worker.get_by_text("Доля организаций",exact=True)).to_be_visible(timeout=15000)
    dispatcher.locator(".nav-link").filter(has_text="Финансовый учёт").click()
    expect(dispatcher.get_by_role("heading",name="Финансы организаций")).to_be_visible()
    expect(dispatcher.get_by_text(org_name,exact=False).first).to_be_visible(timeout=15000)
    client.get_by_role("button",name="Меню",exact=True).click()
    client.locator(".nav-link").filter(has_text="Организации").click()
    client.get_by_role("button",name=org_name,exact=False).click()
    client.get_by_role("button",name="Финансы",exact=True).click()
    expect(client.get_by_role("heading",name="Финансы организации")).to_be_visible()
    expect(client.get_by_role("heading",name="Запросить выплату организации")).to_be_visible(timeout=15000)
    amount = owner.call(root+"/finance")["totals"]["available_minor"]
    assert amount > 0
    sent = []
    def lose_payout_response(route):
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
    client.route("**/api/v1"+root+"/payouts", lose_payout_response)
    client.get_by_label("Сумма, ₽").fill(f"{amount/100:.2f}")
    client.get_by_role("button", name="Создать заявку", exact=True).click()
    expect(client.get_by_role("button", name="Повторить отправку выплаты")).to_be_enabled()
    client.reload()
    client.get_by_role("button",name=org_name,exact=False).click()
    client.get_by_role("button",name="Финансы",exact=True).click()
    expect(client.get_by_role("button", name="Повторить отправку выплаты")).to_be_enabled()
    assert owner.call(root+"/finance")["totals"]["available_minor"] == 0
    client.get_by_role("button", name="Повторить отправку выплаты").click()
    expect(client.get_by_text("Заявка на выплату организации создана", exact=True)).to_be_visible()
    assert len(sent) == 2 and sent[0] == sent[1]
    payouts = owner.call(root+"/finance")["payouts"]
    assert len(payouts) == 1 and payouts[0]["amount_minor"] == amount
    assert client.evaluate("document.documentElement.scrollWidth <= innerWidth+1")
    assert not errors,errors
    for context in [ctx,actx,wctx,w2ctx]: context.close()
    browser.close()
    print("PASS: mobile service selection, stale input invalidation, full group workflow, worker balance, administrator and owner finance screens, organization payout recovery")
