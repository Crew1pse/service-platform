"""Simulate a committed crew order with a lost HTTP response in Chromium."""
import os
from datetime import datetime, timedelta
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright
from check_frontend_mock import BASE, MockAPI, SERVICES, assert_page, no_overflow


class CrewAPI(MockAPI):
    def __init__(self):
        super().__init__("client")
        self.sent = []
        self.entries = {}

    def __call__(self, route):
        path = urlsplit(route.request.url).path.removeprefix("/api/v1")
        if path == "/catalog":
            return route.fulfill(json=[*SERVICES, dict(id=14, name="Монтаж", description="Работы",
                                                       skill="general", base_minor=50000, hourly_minor=90000, active=True)])
        if path == "/crew-requests/quote":
            data = route.request.post_data_json
            return route.fulfill(json=dict(
                revision="ab"*32, price_minor=200000, net_minor=160000,
                organization_minor=20000, commission_minor=20000,
                lines=[dict(position=i+1,service_name="Монтаж",gross_minor=100000)
                       for i in range(len(data["service_ids"]))]))
        if path == "/crew-requests":
            if route.request.method == "GET":
                return route.fulfill(json=dict(items=list(self.entries.values()),next_after_id=0))
            payload = route.request.post_data_json
            self.sent.append(payload)
            key = payload["request_key"]
            if key not in self.entries:
                self.entries[key] = dict(**payload, id=71, client_id=1, status="requested",
                                         match_state="idle", match_attempts=0, attempt_id=None,
                                         attempt_status="", provider_name="", planned_start=None,
                                         expires_at=None, resolution_note="", members=[], late_at=None,
                                         price_minor=payload["quote_price_minor"], my_net_minor=None)
                # The DB commit happened, but the client never receives 201.
                return route.abort("connectionreset")
            return route.fulfill(status=201, json=self.entries[key])
        return super().__call__(route)


def run(browser):
    context = browser.new_context(viewport={"width":390,"height":844}, has_touch=True)
    api = CrewAPI()
    context.route("**/api/v1/**", api)
    page = context.new_page()
    errors = []
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.goto(BASE)
    assert_page(page,"Главная")
    page.get_by_role("button",name="Меню",exact=True).click()
    page.locator(".sidebar").get_by_role("button",name="Сложные заказы").click()
    assert_page(page,"Сложные заказы")
    page.get_by_role("button",name="Создать заявку",exact=True).click()
    page.get_by_label("Описание работ").fill("Две позиции")
    page.get_by_label("Адрес",exact=True).fill("Тестовый объект 48")
    page.get_by_label("Широта").fill("50.11")
    page.get_by_label("Долгота").fill("8.68")
    # Use browser local time, not Python host timezone.
    start, end = page.evaluate("""() => {
      const fmt = date => new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,16);
      return [fmt(new Date(Date.now()+3600000)),fmt(new Date(Date.now()+10800000))];
    }""")
    page.get_by_label("Можно начать с").fill(start)
    page.get_by_label("Необходимо закончить до").fill(end)
    page.get_by_role("button",name="Рассчитать стоимость").click()
    expect(page.get_by_text("Стоимость заказа:",exact=False).first).to_be_visible()
    page.get_by_role("button",name="Отправить заявку").click()
    expect(page.get_by_role("heading",name="Подтверждение отправки")).to_be_visible()
    expect(page.get_by_role("alert").first).to_contain_text("Нет связи")
    expect(page.get_by_role("button",name="Создать заявку",exact=True)).to_have_count(0)
    assert len(api.sent)==1 and len(api.entries)==1
    original=api.sent[0]
    no_overflow(page)
    page.reload()
    expect(page.get_by_role("heading",name="Подтверждение отправки")).to_be_visible()
    expect(page.get_by_role("status").filter(has_text="Тестовый объект 48")).to_be_visible()
    page.get_by_role("button",name="Повторить отправку").click()
    expect(page.get_by_text("Заявка сохранена.",exact=False)).to_be_visible()
    expect(page.get_by_role("heading",name="Подтверждение отправки")).to_have_count(0)
    expect(page.get_by_role("button",name="Создать заявку",exact=True)).to_be_visible()
    expect(page.get_by_text("Заявка №71",exact=False)).to_have_count(1)
    assert len(api.sent)==2 and api.sent[1]==original and len(api.entries)==1
    assert page.evaluate("sessionStorage.getItem('platform:pending-crew:1')") is None
    no_overflow(page)
    assert not errors, errors
    assert not api.unexpected, api.unexpected
    context.close()
    print("PASS: crew quote, committed/lost response, frozen request after reload, replay, one visible request, mobile layout.")


if __name__=="__main__":
    if urlsplit(BASE).scheme!="http" or urlsplit(BASE).hostname not in ("127.0.0.1","localhost","::1"):
        raise SystemExit("FRONTEND_URL must be a local HTTP preview")
    with sync_playwright() as pw:
        options={}
        if executable:=os.environ.get("CHROMIUM_EXECUTABLE"):
            options["executable_path"]=executable
        browser=pw.chromium.launch(**options)
        try:
            run(browser)
        finally:
            browser.close()
