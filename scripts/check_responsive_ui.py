"""Responsive UI checks using the production frontend and a synthetic API.

Start Vite preview on loopback; no server or database is required.
"""
import os
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

from check_frontend_mock import BASE, MockAPI, ORDER, assert_page, no_overflow


def context_for(browser, role, width=390, height=740):
    context = browser.new_context(viewport={"width": width, "height": height})
    api = MockAPI(role)
    context.route("**/api/v1/**", api)
    page = context.new_page()
    errors = []
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    page.goto(BASE)
    return context, page, api, errors


def verify(context, api, errors):
    assert not errors, errors
    assert not api.unexpected, api.unexpected
    context.close()


def viewport_matrix(browser):
    for role, heading in (
        (None, "Найдите мастера для вашей задачи"),
        ("client", "Главная"),
        ("executor", "Доступные заявки"),
        ("admin", "Диспетчерская"),
    ):
        for width in (320, 390, 768, 900, 901, 1440):
            context, page, api, errors = context_for(browser, role, width)
            if role:
                assert_page(page, heading)
                menu = page.get_by_role("button", name="Меню", exact=True)
                if width <= 900:
                    expect(menu).to_be_visible()
                    expect(page.locator(".sidebar")).to_be_hidden()
                else:
                    expect(menu).to_be_hidden()
                    expect(page.locator(".sidebar-account")).to_be_visible()
            else:
                expect(page.locator(".public-hero h1")).to_be_visible()
            no_overflow(page)
            verify(context, api, errors)
    print("PASS: 24 initial layouts (four roles, six viewport widths).")


def mobile_navigation(browser):
    context, page, api, errors = context_for(browser, "client")
    assert_page(page, "Главная")
    toggle = page.get_by_role("button", name="Меню", exact=True)
    expect(page.locator(".recent-order")).to_have_count(1)
    page.evaluate("window.scrollTo(0, document.documentElement.scrollHeight)")
    assert page.evaluate("scrollY > 0"), "Home did not scroll"
    scroll_before = page.evaluate("scrollY")
    # Click the visible sticky control without Playwright's automatic scrolling.
    box = toggle.bounding_box()
    assert box is not None
    page.mouse.click(box["x"] + box["width"] / 2, box["y"] + box["height"] / 2)
    sidebar = page.locator(".sidebar")
    expect(sidebar).to_be_in_viewport()
    expect(page.locator(".sidebar-account")).to_be_in_viewport()
    expect(page.locator(".workspace-main")).to_have_attribute("inert", "")
    expect(page.locator(".mobile-quick-nav")).to_have_attribute("inert", "")
    expect(sidebar.locator("[aria-current=page]")).to_be_focused()
    assert abs(page.evaluate("scrollY") - scroll_before) <= 1, (scroll_before, page.evaluate("scrollY"))
    page.keyboard.press("Escape")
    expect(toggle).to_be_focused()
    expect(sidebar).to_be_hidden()
    assert abs(page.evaluate("scrollY") - scroll_before) <= 1
    assert not page.locator(".workspace-main").evaluate("el => el.inert")
    toggle.click()
    page.locator(".menu-toggle").focus()
    page.keyboard.press("Shift+Tab")
    expect(sidebar.get_by_role("button", name="Выйти из аккаунта")).to_be_focused()
    page.keyboard.press("Tab")
    expect(page.locator(".menu-toggle")).to_be_focused()
    page.locator(".drawer-backdrop").click(position={"x": 380, "y": 120})
    expect(toggle).to_be_focused()
    toggle.click()
    sidebar.get_by_role("button", name="Мои заказы").click()
    assert_page(page, "Мои заказы")
    expect(page.locator("#workspace-title")).to_be_focused()
    expect(sidebar).to_be_hidden()
    expect(page.locator(".order-row")).to_have_count(1)
    page.locator(".order-row").click()
    expect(page.locator(".order-detail h2")).to_have_text(ORDER["title"])
    expect(page.locator(".order-detail h2")).to_be_focused()
    expect(page.locator(".order-list")).to_be_hidden()
    page.get_by_role("button", name="К списку заявок").click()
    expect(page.locator(".order-row")).to_be_focused()
    expect(page.locator(".order-detail")).to_be_hidden()
    page.set_viewport_size({"width": 768, "height": 900})
    expect(toggle).to_be_visible()
    page.locator(".order-row").click()
    expect(page.locator(".order-detail")).to_be_visible()
    expect(page.locator(".order-list")).to_be_hidden()
    toggle.click()
    page.set_viewport_size({"width": 1440, "height": 900})
    expect(page.locator(".menu-toggle")).to_be_hidden()
    expect(page.locator(".drawer-backdrop")).to_have_count(0)
    expect(sidebar).to_be_visible()
    assert not page.locator(".workspace-main").evaluate("el => el.inert")
    expect(page.locator(".order-list")).to_be_visible()
    no_overflow(page)
    verify(context, api, errors)
    print("PASS: scrolled mobile drawer, focus cycle, Escape, backdrop, order list/detail, tablet and desktop resize.")


def admin_navigation(browser):
    context, page, api, errors = context_for(browser, "admin", 1440, 720)
    assert_page(page, "Диспетчерская")
    nav = page.locator(".sidebar nav")
    assert nav.evaluate("el => el.scrollHeight > el.clientHeight")
    expect(page.locator(".sidebar-account")).to_be_in_viewport()
    nav.evaluate("el => el.scrollTop = el.scrollHeight")
    expect(page.locator(".sidebar-account")).to_be_in_viewport()
    page.set_viewport_size({"width": 320, "height": 600})
    page.get_by_role("button", name="Меню", exact=True).click()
    expect(page.locator(".sidebar-account")).to_be_in_viewport()
    page.get_by_label("Поиск раздела").fill("Диспетчерская")
    expect(nav.get_by_role("button")).to_have_count(1)
    page.keyboard.press("Escape")
    expect(page.get_by_role("button", name="Меню", exact=True)).to_be_focused()
    no_overflow(page)
    verify(context, api, errors)
    print("PASS: administrator navigation scrolls independently; account and search stay available.")


def catalog(browser):
    context, page, api, errors = context_for(browser, None)
    expect(page.get_by_role("heading", name="Что нужно сделать?")).to_be_visible()
    plumbing = page.get_by_role("button", name="Сантехника Услуг: 1")
    plumbing.click()
    expect(page.get_by_text("Ремонт крана", exact=True)).to_be_visible()
    expect(page.get_by_text("Замена розетки", exact=True)).to_have_count(0)
    page.get_by_role("button", name="Подробнее").click()
    page.get_by_role("button", name="К каталогу").click()
    expect(plumbing).to_have_attribute("aria-pressed", "true")
    plumbing.click()
    expect(page.get_by_text("Замена розетки", exact=True)).to_be_visible()
    plumbing.click()
    page.get_by_role("navigation", name="Публичная навигация").get_by_role("button", name="Услуги", exact=True).click()
    expect(page.get_by_text("Замена розетки", exact=True)).to_be_visible()
    expect(page.get_by_label("Категория")).to_have_value("")
    no_overflow(page)
    verify(context, api, errors)
    print("PASS: catalog filter toggle, detail return, full catalog reset.")


def run(browser):
    viewport_matrix(browser)
    mobile_navigation(browser)
    admin_navigation(browser)
    catalog(browser)


if __name__ == "__main__":
    origin = urlsplit(BASE)
    if origin.scheme != "http" or origin.hostname not in ("127.0.0.1", "localhost", "::1"):
        raise SystemExit("FRONTEND_URL must be a local HTTP preview")
    with sync_playwright() as playwright:
        options = {}
        if executable := os.environ.get("CHROMIUM_EXECUTABLE"):
            options["executable_path"] = executable
        browser = playwright.chromium.launch(**options)
        try:
            run(browser)
        finally:
            browser.close()
