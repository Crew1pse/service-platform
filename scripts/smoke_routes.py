"""Integration: multi-visit reservations, ordered work, withdrawal and stale plan."""
import datetime as dt

from smoke import Session


def timestamp(value):
    return dt.datetime.fromisoformat(value.replace("Z", "+00:00"))


def main():
    admin, client, worker, second = [Session() for _ in range(4)]
    admin.login("admin@demo.local")
    client.login("client@demo.local")
    master = worker.login("executor@demo.local")
    second.login("executor2@demo.local")
    second.call("/availability", "PUT", {"online": False})
    worker.call("/availability", "PUT", {"online": True})
    worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
    admin.call(f"/workers/{master['id']}", "PUT", {"skill": "general", "rating": 90})
    now = dt.datetime.now(dt.timezone.utc)
    if not any(timestamp(s["starts_at"]) <= now and timestamp(s["ends_at"]) >= now + dt.timedelta(hours=4)
               for s in worker.call("/shifts")):
        worker.call("/shifts", "POST", {"starts_at": (now-dt.timedelta(minutes=5)).isoformat(),
                                       "ends_at": (now+dt.timedelta(hours=8)).isoformat()}, 201)
    service = next(s for s in client.call("/catalog") if s["skill"] == "general")
    quote = client.call("/catalog/quote", "POST", {"service_id": service["id"], "duration_minutes": 30})

    def create(offset, latitude):
        return client.call("/orders", "POST", {"service_id": service["id"], "duration_minutes": 30,
            "address": f"Маршрут {offset}", "latitude": latitude, "longitude": 8.68,
            "window_start": (now+dt.timedelta(minutes=offset)).isoformat(),
            "window_end": (now+dt.timedelta(minutes=offset+45)).isoformat(),
            "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"]}, 201)["id"]

    ids = [create(30, 50.11), create(100, 50.115), create(170, 50.12)]
    plan = admin.call("/dispatch/preview", "POST")
    jobs = [a for a in plan["assignments"] if a["order_id"] in ids]
    assert [a["order_id"] for a in jobs] == ids, plan
    assert {a["executor_id"] for a in jobs} == {master["id"]}
    assert [a["sequence"] for a in jobs] == [1, 2, 3]
    for first, later in zip(jobs, jobs[1:]):
        assert timestamp(later["planned_start"]) >= timestamp(first["planned_start"]) + dt.timedelta(
            minutes=first["duration_minutes"]+later["eta_minutes"]+5)
    admin.call("/dispatch/apply", "POST", {"plan_id": plan["plan_id"]})
    states = {o["id"]: o for o in worker.call("/orders")}
    for job in jobs:
        before = states[job["order_id"]]
        assert before["status"] == "offered" and timestamp(before["planned_start"]) == timestamp(job["planned_start"])
    # A separate manual reservation must append behind the already saved route.
    appended = create(220, 50.125)
    admin.call(f"/orders/{appended}", "PATCH", {"status": "offered", "executor": "executor@demo.local"})
    fourth = next(o for o in worker.call("/orders") if o["id"] == appended)
    assert timestamp(fourth["planned_start"]) >= timestamp(jobs[-1]["planned_start"]) + dt.timedelta(minutes=35)
    worker.call(f"/orders/{appended}", "PATCH", {"status": "created"})
    client.call(f"/orders/{appended}", "PATCH", {"status": "cancelled"})
    for order_id in reversed(ids[:2]):
        worker.call(f"/orders/{order_id}", "PATCH", {"status": "accepted"})
    worker.call(f"/orders/{ids[1]}", "PATCH", {"status": "on_the_way"}, 409)
    client.call(f"/orders/{ids[2]}", "PATCH", {"status": "created"}, 409)
    admin.call(f"/orders/{ids[2]}", "PATCH", {"status": "created"})
    admin.call(f"/orders/{ids[0]}", "PATCH", {"status": "created"}, 409)
    for status in ("on_the_way", "arrived", "in_progress", "awaiting_confirmation"):
        worker.call(f"/orders/{ids[0]}", "PATCH", {"status": status})
    # Customer confirmation is not required for the worker to proceed.
    for status in ("on_the_way", "arrived", "in_progress", "awaiting_confirmation"):
        worker.call(f"/orders/{ids[1]}", "PATCH", {"status": status})
    for order_id in ids[:2]:
        client.call(f"/orders/{order_id}", "PATCH", {"status": "completed"})
    preview = admin.call("/dispatch/preview", "POST")
    assert not any(a["order_id"] == ids[2] for a in preview["assignments"])
    client.call(f"/orders/{ids[2]}", "PATCH", {"status": "cancelled"})
    stale = create(45, 50.11)
    plan = admin.call("/dispatch/preview", "POST")
    assert any(a["order_id"] == stale for a in plan["assignments"])
    worker.call("/availability", "PUT", {"online": False})
    admin.call("/dispatch/apply", "POST", {"plan_id": plan["plan_id"]}, 409)
    client.call(f"/orders/{stale}", "PATCH", {"status": "cancelled"})
    print("PASS: three visits, manual append, travel gaps, immutable slots, ordered execution, confirmation independence, withdrawal, stale plan")


if __name__ == "__main__":
    main()
