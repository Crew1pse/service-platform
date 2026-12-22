"""V14 HTTP regression: idempotent ordering, chat access, paging and closure.

Use a disposable local demo database. Creates one order and messages,
then cancels the accepted order as admin to release the executor.
"""
import datetime as dt
from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

from smoke import Session


def main():
    client, retry, worker, stranger, admin, guest = (Session() for _ in range(6))
    client.login("client@demo.local")
    retry.login("client@demo.local")
    worker_account = worker.login("executor@demo.local")
    stranger.login("executor2@demo.local")
    admin.login("admin@demo.local")
    now = dt.datetime.now(dt.timezone.utc)
    worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
    worker.call("/availability", "PUT", {"online": True})
    admin.call(f"/workers/{worker_account['id']}", "PUT", {"skill": "general", "rating": 90})
    if not any(dt.datetime.fromisoformat(s["starts_at"]) <= now and dt.datetime.fromisoformat(s["ends_at"]) >= now + dt.timedelta(hours=3) for s in worker.call("/shifts")):
        worker.call("/shifts", "POST", {"starts_at": (now-dt.timedelta(minutes=5)).isoformat(), "ends_at": (now+dt.timedelta(hours=8)).isoformat()}, 201)
    service = next(s for s in client.call("/catalog") if s["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 30}
    quote = client.call("/catalog/quote", "POST", quote_body)
    payload = {
        **quote_body, "request_key": uuid4().hex,
        "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"],
        "address": "V14 " + uuid4().hex, "description": "Согласование времени",
        "latitude": 50.12, "longitude": 8.69,
        "window_start": now.isoformat(), "window_end": (now+dt.timedelta(hours=3)).isoformat(),
        "auto_match": False,
    }
    client.call("/orders", "POST", {**payload, "request_key": "bad"}, 400)
    # A location-less legacy manual order must never enter the automatic queue.
    missing_location = {**payload, "request_key": uuid4().hex, "latitude": None, "longitude": None}
    client.call("/orders", "POST", {**missing_location, "auto_match": True}, 400)
    manual = client.call("/orders", "POST", missing_location, 201)
    client.call(f"/orders/{manual['id']}/automatic", "PUT", {"enabled": True}, 409)
    assert not client.call(f"/orders/{manual['id']}")["auto_match"]
    client.call(f"/orders/{manual['id']}", "PATCH", {"status": "cancelled"})
    # A rejected transaction must not permanently consume the key.
    client.call("/orders", "POST", {**payload, "quote_price_minor": 1}, 409)
    before = client.call("/orders/summary")["total"]
    with ThreadPoolExecutor(max_workers=2) as pool:
        first = pool.submit(client.call, "/orders", "POST", payload, 201)
        second = pool.submit(retry.call, "/orders", "POST", payload, 201)
        one, two = first.result(), second.result()
    assert one["id"] == two["id"]
    order_id = one["id"]
    assert client.call("/orders/summary")["total"] == before + 1
    assert client.call("/orders", "POST", {**payload, "address": " " + payload["address"] + " "}, 201)["id"] == order_id
    client.call("/orders", "POST", {**payload, "description": "Другая задача"}, 409)
    assert [event["status"] for event in client.call(f"/orders/{order_id}/history")] == ["created"]
    # Retry even if the price revision is no longer current.
    changed = admin.call(f"/catalog/{service['id']}", "PUT", {**service, "base_minor": service["base_minor"]+100})
    assert client.call("/orders", "POST", payload, 201)["id"] == order_id
    admin.call(f"/catalog/{service['id']}", "PUT", {**changed, "base_minor": service["base_minor"]})

    endpoint = f"/orders/{order_id}"
    chat = endpoint + "/chat"
    client.call(chat, expected=409)
    worker.call(chat, expected=404)
    guest.call(chat, expected=401)
    admin.call(chat, expected=403)
    admin.call(endpoint, "PATCH", {"status": "offered", "executor": "executor@demo.local"})
    client.call(chat, expected=409)
    worker.call(chat, expected=409)
    worker.call(endpoint, "PATCH", {"status": "accepted"})
    assert client.call(chat) == {"messages": [], "has_more": False, "writable": True}
    stranger.call(chat, expected=404)
    admin.call(chat, "POST", {"body": "нет доступа", "request_key": uuid4().hex}, 403)
    stranger.call(chat, "POST", {"body": "нет доступа", "request_key": uuid4().hex}, 404)
    client.call(chat+"?after=0", expected=400)
    client.call(chat+"?after=5&before=8", expected=400)
    client.call(chat, "POST", {"body": " ", "request_key": uuid4().hex}, 400)
    client.call(chat, "POST", {"body": "я"*2001, "request_key": uuid4().hex}, 400)
    notification_count = len([n for n in worker.call("/notifications")["entries"] if n["kind"]=="chat" and n["entity_id"]==order_id])
    message = {"body": "  Добрый день! <b>Текст</b>  ", "request_key": uuid4().hex}
    first = client.call(chat, "POST", message, 201)
    repeated = retry.call(chat, "POST", message, 201)
    assert first["id"] == repeated["id"] and first["mine"] and first["body"] == "Добрый день! <b>Текст</b>"
    assert len([n for n in worker.call("/notifications")["entries"] if n["kind"]=="chat" and n["entity_id"]==order_id]) == notification_count+1
    client.call(chat, "POST", {**message, "body": "Другой текст"}, 409)
    assert worker.call(chat)["messages"][0]["mine"] is False
    ids = [first["id"]]
    for i in range(29):
        ids.append(client.call(chat, "POST", {"body": f"Клиент {i}", "request_key": uuid4().hex}, 201)["id"])
    client.call(chat, "POST", {"body": "Слишком много", "request_key": uuid4().hex}, 429)
    # Identical replay still succeeds after reaching the rate limit.
    assert client.call(chat, "POST", message, 201)["id"] == first["id"]
    for i in range(25):
        ids.append(worker.call(chat, "POST", {"body": f"Мастер {i}", "request_key": uuid4().hex}, 201)["id"])
    latest = client.call(chat)
    assert latest["has_more"] and [m["id"] for m in latest["messages"]] == ids[-50:]
    older = client.call(chat+f"?before={ids[-50]}")
    assert not older["has_more"] and [m["id"] for m in older["messages"]] == ids[:-50]
    updates = client.call(chat+f"?after={ids[0]}")
    assert updates["has_more"] and [m["id"] for m in updates["messages"]] == ids[1:51]
    assert [m["id"] for m in client.call(chat+f"?after={ids[50]}")["messages"]] == ids[51:]
    assert client.call(chat+f"?after={ids[-1]}")["messages"] == []
    admin.call(endpoint, "PATCH", {"status":"cancelled"})
    assert not client.call(chat)["writable"]
    assert not worker.call(chat)["writable"]
    assert worker.call(chat)["messages"][-1]["body"] == "Мастер 24"
    client.call(chat, "POST", {"body": "После закрытия", "request_key": uuid4().hex}, 409)
    assert client.call(chat, "POST", message, 201)["id"] == first["id"]
    assert client.call("/orders", "POST", payload, 201)["status"] == "cancelled"
    print("PASS: concurrent idempotent creation, stale quote replay, chat privacy, duplicate protection, rate limit, 55 messages, cursor paging, notifications, read-only closure")


if __name__ == "__main__":
    main()
