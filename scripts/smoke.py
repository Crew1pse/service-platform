"""Run against the local V9 instance; creates a test order/shift and preserves data."""
import datetime as dt
import http.cookiejar
import json
import os
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

BASE = os.getenv("PLATFORM_URL", "http://localhost:8080") + "/api/v1"
PASSWORD = os.getenv("DEMO_PASSWORD", "LocalDemo123!")

class Session:
    def __init__(self):
        self.http = urllib.request.build_opener(
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
        )

    def call(self, endpoint, method="GET", body=None, expected=200):
        req = urllib.request.Request(
            BASE + endpoint, method=method,
            headers={"Content-Type": "application/json", "X-Platform-Request": "1"},
            data=None if body is None else json.dumps(body).encode()
        )
        try:
            response = self.http.open(req, timeout=30)
        except urllib.error.HTTPError as error:
            response = error
        data = response.read()
        if response.code != expected:
            raise RuntimeError(f"{method} {endpoint}: {response.code}, expected {expected}: {data!r}")
        return json.loads(data) if data else None

    def login(self, email):
        return self.call("/login", "POST", {"email": email, "password": PASSWORD})

def main():
    client, worker, admin = Session(), Session(), Session()
    guest = Session()
    public = guest.call("/public/catalog")
    assert public and all(set(s) == {"id","name","description","skill","base_minor","hourly_minor"} for s in public)
    guest.call("/catalog", expected=401)
    user = worker.login("executor@demo.local")
    client.login("client@demo.local")
    admin.login("admin@demo.local")
    hidden = admin.call("/catalog", "POST", {"name":"Smoke hidden "+uuid4().hex,"description":"not published","skill":"general","base_minor":1000,"hourly_minor":1000,"active":False},201)
    assert hidden["id"] not in [s["id"] for s in guest.call("/public/catalog")]
    analysis = admin.call("/catalog/analyze", "POST", {"description":"Протекает труба под раковиной"})
    assert analysis["skill"] == "plumbing"
    worker.call("/catalog/analyze", "POST", {"description":"Протекает труба"}, 403)

    # Use a clean demo database with no active assignments.
    worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
    worker.call("/availability", "PUT", {"online": True})
    now = dt.datetime.now(dt.timezone.utc)
    def iso(delta): return (now + delta).isoformat()
    shifts = worker.call("/shifts")
    if not any(s["starts_at"] and dt.datetime.fromisoformat(s["starts_at"].replace("Z","+00:00")) <= now and dt.datetime.fromisoformat(s["ends_at"].replace("Z","+00:00")) >= now+dt.timedelta(hours=3) for s in shifts):
        worker.call("/shifts", "POST", {"starts_at": iso(-dt.timedelta(minutes=5)), "ends_at": iso(dt.timedelta(hours=8))}, 201)
    admin.call(f"/workers/{user['id']}", "PUT", {"skill": "general", "rating": 90})
    service = next(s for s in client.call("/catalog") if s["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 30}
    first = client.call("/catalog/quote", "POST", quote_body)
    assert admin.call("/catalog/quote", "POST", quote_body) == first
    worker.call("/catalog/quote","POST",quote_body,403)

    client.call("/catalog/" + str(service["id"]), "PUT", service, 403)
    changed = admin.call("/catalog/" + str(service["id"]), "PUT", {**service, "base_minor": service["base_minor"] + 100})
    order_body = {
        "address": "Демонстрационная точка", "latitude": 50.12, "longitude": 8.69,
        "window_start": iso(-dt.timedelta(minutes=1)), "window_end": iso(dt.timedelta(hours=3)),
        **quote_body, "quote_price_minor": first["price_minor"], "quote_revision": first["revision"],
    }
    client.call("/orders", "POST", order_body, 409)
    quote = client.call("/catalog/quote", "POST", quote_body)
    order_body.update(quote_price_minor=quote["price_minor"], quote_revision=quote["revision"])
    client.call("/orders", "POST", {**order_body, "quote_price_minor": 1}, 409)
    order = client.call("/orders", "POST", order_body, 201)
    history_endpoint = f"/orders/{order['id']}/history"
    guest.call(history_endpoint, expected=401)
    worker.call(history_endpoint, expected=404)
    assert [e["status"] for e in client.call(history_endpoint)] == ["created"]
    # Restore tariff; the order retains the accepted price and commission.
    admin.call("/catalog/" + str(service["id"]), "PUT", {**changed, "base_minor":service["base_minor"]})
    settings = admin.call("/commerce/commission")
    admin.call("/commerce/commission", "PUT", {**settings, "commission_bps": (settings["commission_bps"]+1)%5001})
    assert order["price_minor"] == quote["price_minor"]
    client.call("/dispatch/preview", "POST", expected=403)
    plan = admin.call("/dispatch/preview", "POST")
    assert any(item["order_id"] == order["id"] and item["executor_id"] == user["id"] for item in plan["assignments"]), plan
    admin.call("/dispatch/apply", "POST", {"plan_id": plan["plan_id"]})
    admin.call("/dispatch/apply", "POST", {"plan_id": plan["plan_id"]}, 409)
    endpoint = f"/orders/{order['id']}"
    from urllib.parse import urlencode
    plan_range = "/schedule?" + urlencode({"from":iso(-dt.timedelta(hours=1)),"to":iso(dt.timedelta(hours=8))})
    assert any(o["id"] == order["id"] for o in worker.call(plan_range)["orders"])
    other_worker = Session()
    other_worker.login("executor2@demo.local")
    assert not any(o["id"] == order["id"] for o in other_worker.call(plan_range)["orders"])
    shift = next(s for s in worker.call(plan_range)["shifts"] if s["executor_id"] == user["id"])
    worker.call(f"/shifts/{shift['id']}", "PUT", {"starts_at":shift["starts_at"],"ends_at":shift["ends_at"]},409)
    for status in ("accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation"):
        worker.call(endpoint, "PATCH", {"status": status, "executor": ""})
    client.call(endpoint, "PATCH", {"status": "completed", "executor": ""})
    assert any(o["id"] == order["id"] and o["status"] == "completed" for o in client.call("/orders"))
    client.call(endpoint, "PATCH", {"status": "completed"}, 409)
    events = client.call(history_endpoint)
    assert [event["status"] for event in events] == ["completed","awaiting_confirmation","in_progress","arrived","on_the_way","accepted","offered","created"]
    assert admin.call(history_endpoint) == events == worker.call(history_endpoint)
    assert all(set(event) == {"id","status","created_at"} for event in events)

    admin.call("/commerce/commission", "PUT", {**admin.call("/commerce/commission"), "commission_bps": settings["commission_bps"]})
    entry = next(s for s in worker.call("/finance")["entries"] if s["order_id"] == order["id"])
    fee = (quote["price_minor"] * settings["commission_bps"] + 5000) // 10000
    assert (entry["gross_minor"], entry["commission_minor"], entry["net_minor"]) == (quote["price_minor"], fee, quote["price_minor"]-fee)
    assert sum(s["order_id"] == order["id"] for s in worker.call("/finance")["entries"]) == 1
    client.call("/finance", expected=403)
    other = Session()
    other.login("executor2@demo.local")
    other.call(history_endpoint, expected=404)
    assert not any(s["order_id"] == order["id"] for s in other.call("/finance")["entries"])
    client.call(endpoint + "/review", "POST", {"rating": 5, "comment": "Тест отзыва"}, 201)
    client.call(endpoint + "/review", "POST", {"rating": 1, "comment": "Дубликат"}, 409)
    other.call(endpoint + "/review", "POST", {"rating": 5}, 403)
    assert next(w for w in admin.call("/workers") if w["id"] == user["id"])["customer_rating"] == 5

    amount = worker.call("/finance")["totals"]["available_minor"]
    keys = [uuid4().hex, uuid4().hex]
    def payout_attempt(key):
        session = Session()
        session.login("executor@demo.local")
        try:
            return session.call("/payouts", "POST", {"amount_minor": amount, "request_key": key}, 201)["id"], key
        except RuntimeError as err:
            if "409, expected 201" not in str(err): raise
            return None, key
    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(payout_attempt, keys))
    winners = [(id_, key) for id_, key in results if id_ is not None]
    assert len(winners) == 1, results
    pid, key = winners[0]
    assert worker.call("/finance")["totals"]["available_minor"] == 0
    assert worker.call("/payouts", "POST", {"amount_minor":amount,"request_key":key}) == {
        "id": pid, "amount_minor": amount, "status": "requested"}
    assert worker.call("/payouts", "POST", {"amount_minor":amount+1,"request_key":key},409)["code"] == "request_key_conflict"
    assert worker.call("/payouts", "POST", {"amount_minor":1,"request_key":uuid4().hex},409)["code"] == "insufficient_funds"
    worker.call("/payouts/" + str(pid), "PATCH", {"status":"paid"}, 403)
    admin.call("/payouts/" + str(pid), "PATCH", {"status":"rejected"})
    assert worker.call("/finance")["totals"]["available_minor"] == amount
    assert worker.call("/payouts", "POST", {"amount_minor":amount,"request_key":key}) == {
        "id": pid, "amount_minor": amount, "status": "rejected"}
    paid_key = uuid4().hex
    receipt = worker.call("/payouts", "POST", {"amount_minor":amount,"request_key":paid_key}, 201)
    pid = receipt["id"]
    assert receipt == {"id": pid, "amount_minor": amount, "status": "requested"}
    admin.call("/payouts/" + str(pid), "PATCH", {"status":"paid"})
    admin.call("/payouts/" + str(pid), "PATCH", {"status":"paid"}, 409)
    assert worker.call("/payouts", "POST", {"amount_minor":amount,"request_key":paid_key}) == {
        "id": pid, "amount_minor": amount, "status": "paid"}
    assert worker.call("/finance")["totals"]["available_minor"] == 0

    other.call("/tickets", "POST", {"kind":"dispute","order_id":order["id"],"subject":"Чужой заказ","body":"test"}, 404)
    ticket = client.call("/tickets", "POST", {"kind":"dispute","order_id":order["id"],"subject":"Проверка","body":"Тест обращения"}, 201)["id"]
    route = "/tickets/" + str(ticket)
    other.call(route, expected=404)
    admin.call(route + "/messages", "POST", {"body":"Ответ поддержки"}, 201)
    assert len(client.call(route)["messages"]) == 2
    client.call(route + "/close", "POST", expected=403)
    admin.call(route + "/close", "POST")
    client.call(route + "/messages", "POST", {"body":"Закрыто"}, 409)
    box = client.call("/notifications")
    assert any(n["kind"] == "order" and n["entity_id"] == order["id"] for n in box["entries"])
    assert any(n["kind"] == "ticket" and n["entity_id"] == ticket for n in box["entries"])
    client.call("/notifications/read", "POST", {"through_id":box["entries"][0]["id"]})
    assert client.call("/notifications")["unread"] == 0
    client.call("/team", expected=403)
    team_id = worker.call("/team", "POST", {"name":"Smoke Team"}, 201)["id"]
    invite = worker.call("/team/invite", "POST", {"email":"executor2@demo.local"}, 201)["id"]
    assert other.call("/team")["invites"][0]["id"] == invite
    worker.call("/team/invites/" + str(invite) + "/decision", "POST", {"accept":True}, 404)
    other.call("/team/invites/" + str(invite) + "/decision", "POST", {"accept":True})
    assert other.call("/team")["team"]["id"] == team_id
    assert len(worker.call("/team")["members"]) == 2
    worker.call("/team/leave", "POST", expected=409)
    other.call("/team/leave", "POST")
    worker.call("/team/leave", "POST")
    assert worker.call("/team")["team"] is None
    client.call("/admin/integrations", expected=403)
    assert next(item for item in admin.call("/admin/integrations") if item["name"] == "PostgreSQL")["status"] == "healthy"
    print("PASS: public catalog, admin price analysis, authorized status history, lifecycle, catalog/quote, price snapshot, atomic settlement, payout race, review, disputes, notifications, teams, integrations")


if __name__ == "__main__":
    main()
