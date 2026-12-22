"""Test complex order creation against a disposable local demo deployment."""
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from uuid import uuid4

from smoke import Session


def main():
    owner, retry, admin, worker = [Session() for _ in range(4)]
    owner.login("client@demo.local")
    retry.login("client@demo.local")
    admin.login("admin@demo.local")
    worker.login("executor@demo.local")
    services = owner.call("/catalog")
    service = next(s for s in services if s["skill"] == "plumbing")
    second = next(s for s in services if s["skill"] == "electrical")
    inputs = {"required_skills": ["plumbing", "electrical"],
              "service_ids": [service["id"], second["id"]],
              "duration_minutes": 30, "provider_kind": "company"}
    quote = owner.call("/crew-requests/quote", "POST", inputs)
    now = datetime.now(timezone.utc)
    body = {**inputs, "skill": "plumbing", "description": "Проверка повторной отправки",
            "address": "Тест V48 " + uuid4().hex[:8], "latitude": 50.11,
            "longitude": 8.68, "crew_size": 2, "auto_match": False,
            "window_start": (now + timedelta(minutes=10)).isoformat(),
            "window_end": (now + timedelta(hours=1)).isoformat(),
            "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"],
            "request_key": uuid4().hex}
    path = "/crew-requests"
    worker.call(path, "POST", body, 403)
    # A rejected transaction cannot retain its key or poison a future attempt.
    owner.call(path, "POST", {**body, "quote_price_minor": 1}, 409)
    with ThreadPoolExecutor(2) as pool:
        ids = list(pool.map(lambda session: session.call(path, "POST", body, 201)["id"], (owner, retry)))
    assert ids[0] == ids[1], ids
    job = ids[0]
    matches = [r for r in owner.call(path)["items"] if r["address"] == body["address"]]
    assert len(matches) == 1 and matches[0]["id"] == job
    assert matches[0]["price_minor"] == quote["price_minor"]
    conflict = owner.call(path, "POST", {**body, "address": "Changed"}, 409)
    assert conflict["code"] == "request_key_conflict"
    tariff_path = f"/catalog/{service['id']}"
    updated = admin.call(tariff_path, "PUT", {**service, "base_minor": service["base_minor"] + 100})
    try:
        replay = retry.call(path, "POST", body, 201)
        assert replay["id"] == job
        assert next(r for r in owner.call(path)["items"] if r["id"] == job)["price_minor"] == quote["price_minor"]
        owner.call(path, "POST", {**body, "request_key": uuid4().hex}, 409)
        owner.call(f"{path}/{job}/action", "POST", {"action": "cancel", "attempt_id": 0})
        replay = retry.call(path, "POST", body, 201)
        assert replay["id"] == job and replay["status"] == "cancelled"
    finally:
        admin.call(tariff_path, "PUT", {**updated, "base_minor": service["base_minor"]})
    print("PASS: real API concurrent creation, rejection rollback, key conflict, price retention and cancelled replay.")


if __name__ == "__main__":
    main()
