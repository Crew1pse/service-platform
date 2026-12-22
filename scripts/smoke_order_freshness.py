"""Verify stale order actions and role permissions on a disposable demo database."""
from datetime import datetime, timedelta, timezone
from uuid import uuid4

from smoke import Session


def order_state(order):
    return {"expected_status": order["status"],
            "expected_offer_attempts": order["offer_attempts"]}


def main():
    owner, admin, first, second = [Session() for _ in range(4)]
    owner.login("client@demo.local")
    admin.login("admin@demo.local")
    now = datetime.now(timezone.utc)
    for worker, email in ((first, "executor@demo.local"), (second, "executor2@demo.local")):
        user = worker.login(email)
        worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
        worker.call("/availability", "PUT", {"online": True})
        admin.call(f"/workers/{user['id']}", "PUT", {"skill": "general", "rating": 90})
        worker.call("/shifts", "POST", {"starts_at": (now-timedelta(minutes=2)).isoformat(),
                                        "ends_at": (now+timedelta(hours=5)).isoformat()}, 201)
    catalog = owner.call("/catalog")
    service = next(s for s in catalog if s["skill"] == "general")
    quote = owner.call("/catalog/quote", "POST", {"service_id": service["id"], "duration_minutes": 30})
    order = owner.call("/orders", "POST", {
        "service_id": service["id"], "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"],
        "address": "V49 " + uuid4().hex[:8], "latitude": 50.11, "longitude": 8.68,
        "duration_minutes": 30, "auto_match": False, "provider_preference": "solo",
        "window_start": (now+timedelta(minutes=30)).isoformat(),
        "window_end": (now+timedelta(hours=2)).isoformat(),
    }, 201)
    path = f"/orders/{order['id']}"
    def get():
        return owner.call(path)

    def act(session, status, snapshot, expected=200, **extra):
        return session.call(path, "PATCH", {"status": status, **order_state(snapshot), **extra}, expected)

    initial = get()
    assert initial["status"] == "created" and initial["offer_attempts"] == 0
    owner.call(path, "PATCH", {"status": "cancelled", "expected_status": "created"}, 400)
    act(admin, "offered", initial, executor="executor@demo.local")
    offered = get()
    assert offered["status"] == "offered" and offered["offer_attempts"] == 1
    assert act(owner, "cancelled", initial, 409)["code"] == "stale_order"
    act(admin, "created", offered)
    returned = get()
    assert returned["status"] == "created" and returned["offer_attempts"] == 1
    assert act(admin, "offered", initial, 409, executor="executor2@demo.local")["code"] == "stale_order"
    act(admin, "offered", returned, executor="executor2@demo.local")
    current = get()
    assert current["status"] == "offered" and current["offer_attempts"] == 2
    assert act(owner, "cancelled", offered, 409)["code"] == "stale_order"
    assert act(admin, "created", offered, 409)["code"] == "stale_order"
    act(first, "accepted", offered, 404)
    act(second, "accepted", current)
    accepted = get()
    assert accepted["status"] == "accepted"
    act(owner, "cancelled", accepted, 409)
    act(admin, "cancelled", accepted)
    assert get()["status"] == "cancelled"
    history = owner.call(path + "/history")
    assert [event["status"] for event in history] == [
        "cancelled", "accepted", "offered", "created", "offered", "created"]

    # A crew action from an old screen cannot cancel the current request.
    skills = ["plumbing", "electrical"]
    services = [next(s for s in catalog if s["skill"] == skill) for skill in skills]
    inputs = {"required_skills": skills, "service_ids": [s["id"] for s in services],
              "duration_minutes": 30, "provider_kind": "company"}
    quote = owner.call("/crew-requests/quote", "POST", inputs)
    crew = owner.call("/crew-requests", "POST", {
        **inputs, "skill": skills[0], "description": "Проверка устаревшего действия",
        "address": "V49 crew", "latitude": 50.11, "longitude": 8.68, "crew_size": 2,
        "auto_match": False, "window_start": (now+timedelta(minutes=30)).isoformat(),
        "window_end": (now+timedelta(hours=2)).isoformat(), "quote_revision": quote["revision"],
        "quote_price_minor": quote["price_minor"], "request_key": uuid4().hex,
    }, 201)
    action = f"/crew-requests/{crew['id']}/action"
    owner.call(action, "POST", {"action": "cancel", "attempt_id": 0, "expected_status": "offered"}, 409)
    owner.call(action, "POST", {"action": "cancel", "attempt_id": 123, "expected_status": "requested"}, 409)
    first.call(action, "POST", {"action": "cancel", "attempt_id": 0, "expected_status": "requested"}, 403)
    result = owner.call(action, "POST", {"action": "cancel", "attempt_id": 0, "expected_status": "requested"})
    assert result["status"] == "cancelled"
    print("PASS: stale status and repeated offer fencing, role isolation, admin cancellation, event history and crew guard.")


if __name__ == "__main__":
    main()
