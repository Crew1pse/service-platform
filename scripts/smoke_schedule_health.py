"""Integration: estimated completion, delay propagation, authorized requeue."""
import datetime as dt

from smoke import Session


def timestamp(value):
    return dt.datetime.fromisoformat(value.replace("Z", "+00:00"))


def main():
    admin, client, worker, other = [Session() for _ in range(4)]
    admin.login("admin@demo.local")
    client.login("client@demo.local")
    master = worker.login("executor@demo.local")
    other.login("executor2@demo.local")
    other.call("/availability", "PUT", {"online": False})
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

    def create(offset):
        return client.call("/orders", "POST", {"service_id": service["id"], "duration_minutes": 30,
            "address": f"Контроль расписания {offset}", "latitude": 50.11, "longitude": 8.68,
            "window_start": (now+dt.timedelta(minutes=offset)).isoformat(),
            "window_end": (now+dt.timedelta(minutes=offset+45)).isoformat(),
            "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"]}, 201)["id"]

    ids = [create(30), create(100), create(170)]
    plan = admin.call("/dispatch/preview", "POST")
    assert [a["order_id"] for a in plan["assignments"] if a["order_id"] in ids] == ids, plan
    admin.call("/dispatch/apply", "POST", {"plan_id": plan["plan_id"]})
    def health(session, query=""):
        return {v["order_id"]: v for v in session.call("/schedule/health"+query)["visits"]}

    before = health(admin)
    assert all(before[i]["level"] == "ok" for i in ids), before
    client.call("/schedule/health", expected=403)
    assert not any(i in health(other, f"?worker_id={master['id']}") for i in ids)
    assert all(i in health(worker) for i in ids)
    endpoint = f"/orders/{ids[0]}"
    worker.call(endpoint+"/progress-estimate", "PUT", {"remaining_minutes": 200}, 409)
    worker.call(f"/orders/{ids[2]}", "PATCH", {"status": "accepted"})
    for status in ("accepted", "on_the_way", "arrived", "in_progress"):
        worker.call(endpoint, "PATCH", {"status": status})
    client.call(endpoint+"/progress-estimate", "PUT", {"remaining_minutes": 200}, 403)
    other.call(endpoint+"/progress-estimate", "PUT", {"remaining_minutes": 200}, 404)
    worker.call(endpoint+"/progress-estimate", "PUT", {"remaining_minutes": 481}, 400)
    response = worker.call(endpoint+"/progress-estimate", "PUT", {"remaining_minutes": 200})
    worker.call(endpoint+"/progress-estimate", "PUT", {"remaining_minutes": 201}, 429)
    assert timestamp(client.call(endpoint)["estimated_finish_at"]) == timestamp(response["estimated_finish_at"])
    after = health(admin)
    assert after[ids[0]]["level"] == "risk" and "overrun" in after[ids[0]]["reasons"]
    inbox = admin.call("/notifications")
    assert any("превышении планового времени" in entry["message"] for entry in inbox["entries"])
    assert after[ids[1]]["can_requeue"] and after[ids[1]]["delay_minutes"] > 0, after
    assert not after[ids[2]]["can_requeue"] and after[ids[2]]["level"] == "risk"
    payload = {"order_id": ids[1], "worker_id": master["id"], "offer_id": after[ids[1]]["offer_id"]}
    worker.call("/dispatch/replan", "POST", payload, 403)
    admin.call("/dispatch/replan", "POST", {**payload, "offer_id": payload["offer_id"]+100000}, 409)
    admin.call("/dispatch/replan", "POST", {**payload, "order_id": ids[2]}, 409)
    admin.call("/dispatch/replan", "POST", payload)
    admin.call("/dispatch/replan", "POST", payload, 409)
    assert client.call(f"/orders/{ids[1]}")["status"] == "created"
    unchanged = client.call(f"/orders/{ids[2]}")
    assert unchanged["status"] == "accepted" and unchanged["planned_start"] == before[ids[2]]["planned_start"]
    assert ids[1] not in health(admin)
    worker.call(endpoint, "PATCH", {"status": "awaiting_confirmation"})
    assert ids[0] not in health(admin)
    assert health(admin)[ids[2]]["delay_minutes"] == 0
    assert client.call(endpoint)["estimated_finish_at"] is None
    client.call(endpoint, "PATCH", {"status": "completed"})
    client.call(f"/orders/{ids[1]}", "PATCH", {"status": "cancelled"})
    for status in ("on_the_way", "arrived", "in_progress", "awaiting_confirmation"):
        worker.call(f"/orders/{ids[2]}", "PATCH", {"status": status})
    client.call(f"/orders/{ids[2]}", "PATCH", {"status": "completed"})
    print("PASS: completion report, downstream forecast, role isolation, stale-offer protection, safe requeue, recovery")


if __name__ == "__main__":
    main()
