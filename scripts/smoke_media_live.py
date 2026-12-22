"""Authenticated photo storage and real SSE smoke test (disposable demo DB)."""
import datetime as dt
import json
import os
import time
import struct
import urllib.error
import urllib.request
import uuid
import zlib

from smoke import Session, BASE


def png(color=100):
    def chunk(name, data):
        return struct.pack(">I", len(data)) + name + data + struct.pack(">I", zlib.crc32(name + data) & 0xFFFFFFFF)
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 2, 2, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(bytes([0, color, 90, 80, 20, 30, 40])*2)) + chunk(b"IEND", b""))


def raw(session, path, method="GET", body=None, expected=200):
    req = urllib.request.Request(BASE + path, method=method, data=body,
                                 headers={"X-Platform-Request": "1", "Content-Type": "image/png"})
    try:
        response = session.http.open(req, timeout=10)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        data = response.read()
        assert response.code == expected, (method, path, response.code, data[:300])
        return data, response.headers


def upload(session, path, data, expected=201):
    result, _ = raw(session, path, "POST", data, expected)
    return json.loads(result) if result else None


def stream(session, timeout=6):
    response = session.http.open(urllib.request.Request(BASE+"/events"), timeout=timeout)
    assert response.headers["Content-Type"].startswith("text/event-stream")
    assert response.headers["X-Accel-Buffering"] == "no"
    event(response)
    return response


def event(response):
    seen = []
    while True:
        line = response.readline()
        if not line:
            raise EOFError("Live stream closed")
        if line == b"\n" and b"event: refresh\n" in seen:
            assert b"data: {}\n" in seen, seen
            return
        if line == b"\n":
            seen = []
        else:
            seen.append(line)


def main():
    admin, client, worker, other, guest = [Session() for _ in range(5)]
    admin.login("admin@demo.local")
    client.login("client@demo.local")
    master = worker.login("executor@demo.local")
    other.login("executor2@demo.local")
    guest.call("/events", expected=401)
    other.call("/availability", "PUT", {"online": False})
    worker.call("/availability", "PUT", {"online": True})
    worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
    admin.call(f"/workers/{master['id']}", "PUT", {"skill": "general", "rating": 90})
    now = dt.datetime.now(dt.timezone.utc)
    if not any(dt.datetime.fromisoformat(s["starts_at"]) <= now and dt.datetime.fromisoformat(s["ends_at"]) >= now + dt.timedelta(hours=3)
               for s in worker.call("/shifts")):
        worker.call("/shifts", "POST", {"starts_at": (now-dt.timedelta(minutes=5)).isoformat(),
                                       "ends_at": (now+dt.timedelta(hours=8)).isoformat()}, 201)
    service = next(s for s in client.call("/catalog") if s["skill"] == "general")
    quote = client.call("/catalog/quote", "POST", {"service_id": service["id"], "duration_minutes": 30})
    order = client.call("/orders", "POST", {"service_id": service["id"], "duration_minutes": 30,
        "address": "Проверка фото", "latitude": 50.11, "longitude": 8.68, "auto_match": False,
        "window_start": (now+dt.timedelta(minutes=30)).isoformat(),
        "window_end": (now+dt.timedelta(hours=3)).isoformat(),
        "quote_revision": quote["revision"], "quote_price_minor": quote["price_minor"]}, 201)
    path = f"/orders/{order['id']}"
    gallery = path + "/photos"
    assert client.call(gallery)["photos"] == []
    other.call(gallery, expected=404)
    guest.call(gallery, expected=401)
    marker = b"private trailing metadata"
    photo = upload(client, gallery, png()+marker)
    assert photo["kind"] == "issue" and photo["mine"]
    assert upload(client, gallery, png()+marker, 200)["id"] == photo["id"]
    upload(client, gallery, b"<svg>not a photograph</svg>", 422)
    raw(client, gallery, "POST", b"x"*(5*1024*1024+1), 413)
    blob = gallery+f"/{photo['id']}"
    image, headers = raw(client, blob)
    assert image.startswith(b"\x89PNG") and marker not in image
    assert headers["Cache-Control"] == "private, no-store" and headers["X-Content-Type-Options"] == "nosniff"
    raw(other, blob, expected=404)
    assert admin.call(gallery)["photos"][0]["mine"] is False
    raw(admin, gallery, "POST", png(), 409)
    raw(admin, blob, "DELETE", expected=409)

    for index in range(7):
        upload(client, gallery, png(index))
    upload(client, gallery, png(200), 409)
    assert len(client.call(gallery)["photos"]) == 8
    for extra in client.call(gallery)["photos"][1:]:
        client.call(gallery+f"/{extra['id']}", "DELETE")
    admin.call(path, "PATCH", {"status": "offered", "executor": "executor@demo.local"})
    assert len(worker.call(gallery)["photos"]) == 1
    upload(worker, gallery, png(201), 409)
    worker.call(path, "PATCH", {"status": "accepted"})
    assert raw(worker, blob)[0] == image
    client_stream = stream(client, timeout=30 if os.getenv("LIVE_HEARTBEAT_TEST") == "1" else 6)
    try:
        if os.getenv("LIVE_HEARTBEAT_TEST") == "1":
            started = time.monotonic()
            beats = 0
            while beats < 2:
                line = client_stream.readline()
                assert line, "Stream closed before heartbeat"
                if line.startswith(b": heartbeat"):
                    beats += 1
            assert time.monotonic() - started > 30
            print("PASS: SSE remains live beyond the ordinary HTTP write timeout", flush=True)
        result = upload(worker, gallery, png(203))
        assert result["kind"] == "result"
        event(client_stream)
        assert any(p["id"] == result["id"] for p in client.call(gallery)["photos"])
        client.call(gallery+f"/{result['id']}", "DELETE", expected=404)
        worker.call(path+"/chat", "POST", {"body": "Фото работы готово", "request_key": uuid.uuid4().hex}, 201)
        event(client_stream)
        assert client.call(path+"/chat")["messages"][-1]["body"] == "Фото работы готово"
        # Revocation must also close an existing streaming connection on
        # the next relevant invalidation, not keep sending account events.
        client.call("/logout", "POST")
        worker.call(path+"/chat", "POST", {"body": "Проверка выхода", "request_key": uuid.uuid4().hex}, 201)
        try:
            event(client_stream)
        except EOFError:
            pass
        else:
            raise AssertionError("Revoked session still received events")
    finally:
        client_stream.close()
    client.login("client@demo.local")
    for status in ("on_the_way", "arrived", "in_progress", "awaiting_confirmation"):
        worker.call(path, "PATCH", {"status": status})
    client.call(path, "PATCH", {"status": "completed"})
    assert not worker.call(gallery)["writable"]
    upload(worker, gallery, png(204), 409)
    worker.call(gallery+f"/{result['id']}", "DELETE", expected=409)
    assert raw(client, gallery+f"/{result['id']}")[0].startswith(b"\x89PNG")
    print("PASS: real SSE, session revocation, photo privacy, bounds, idempotency, metadata stripping, lifecycle and evidence lock")


if __name__ == "__main__":
    main()
