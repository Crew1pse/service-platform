"""V10 automatic matching integration scenario for a fresh local test instance.

Use AUTO_MATCH_INTERVAL_SECONDS=1 and OFFER_TIMEOUT_SECONDS=10 for this test.
The normal Compose defaults are longer, so set these in the local .env before
running (only on a test database). The earlier smoke.py can run first.
"""
import datetime as dt
import time

from smoke import Session


def order_state(client, id_):
    return next(o for o in client.call("/orders") if o["id"] == id_)


def wait_until(fn, timeout=40):
    until = time.monotonic() + timeout
    while time.monotonic() < until:
        result = fn()
        if result:
            return result
        time.sleep(0.5)
    raise RuntimeError("Timed out waiting for matching transition")


def main():
    client, admin, first, second = [Session() for _ in range(4)]
    client.login("client@demo.local")
    admin.login("admin@demo.local")
    a = first.login("executor@demo.local")
    b = second.login("executor2@demo.local")
    workers = {a["name"]: first, b["name"]: second}
    now = dt.datetime.now(dt.timezone.utc)
    for worker, data, lat in ((first,a,50.11),(second,b,50.125)):
        worker.call("/location", "PUT", {"latitude":lat,"longitude":8.68})
        worker.call("/availability", "PUT", {"online":True})
        if not any(dt.datetime.fromisoformat(s["starts_at"].replace("Z","+00:00")) <= now and dt.datetime.fromisoformat(s["ends_at"].replace("Z","+00:00")) >= now+dt.timedelta(hours=2) for s in worker.call("/shifts")):
            worker.call("/shifts", "POST", {"starts_at":(now-dt.timedelta(minutes=5)).isoformat(),"ends_at":(now+dt.timedelta(hours=8)).isoformat()},201)
        admin.call("/workers/"+str(data["id"])+"/competencies","PUT",{"codes":["leaks"]})
    first.call("/workers/"+str(a["id"])+"/competencies","PUT",{"codes":["drain"]},403)
    analysis=client.call("/catalog/analyze","POST",{"description":"Протекает труба под раковиной на кухне"})
    assert analysis["skill"]=="plumbing" and analysis["competency"]=="leaks"
    service=next(s for s in client.call("/catalog") if s["skill"]=="plumbing")
    quote=client.call("/catalog/quote","POST",{"service_id":service["id"],"duration_minutes":30})
    payload={"service_id":service["id"],"duration_minutes":30,"description":"Протечка",
      "competency":"leaks","auto_match":False,"address":"Тестовый адрес","latitude":50.12,"longitude":8.69,
      "window_start":now.isoformat(),"window_end":(now+dt.timedelta(hours=3)).isoformat(),
      "quote_revision":quote["revision"],"quote_price_minor":quote["price_minor"]}
    client.call("/orders","POST",{**payload,"competency":"lighting"},400)
    # Verify hard specialty filtering even when a worker has the primary category.
    admin.call("/workers/"+str(b["id"])+"/competencies","PUT",{"codes":[]})
    created=client.call("/orders","POST",payload,201)
    id_=created["id"]
    plan=admin.call("/dispatch/preview","POST")
    candidates=plan["candidates"][str(id_)]
    assert len(candidates)==1 and candidates[0]["executor_id"]==a["id"],plan
    assert len(candidates[0]["factors"])==8 and "availability" in candidates[0]["factors"] and 0<=candidates[0]["score"]<=10000
    admin.call("/workers/"+str(b["id"])+"/competencies","PUT",{"codes":["leaks"]})
    client.call(f"/orders/{id_}/automatic","PUT",{"enabled":True})
    def offered():
        state=order_state(client,id_)
        return state if state["status"]=="offered" else None
    original=wait_until(offered)
    selected=workers[original["executor"]]
    selected.call(f"/orders/{id_}","PATCH",{"status":"created"})
    def reassigned():
        state=offered()
        return state if state and state["executor"]!=original["executor"] else None
    next_offer=wait_until(reassigned)
    assert next_offer["offer_expires_at"]
    # Do not reply: automatic expiration must release the second worker, and
    # neither rejected nor expired worker may receive the same order again.
    wait_until(lambda: order_state(client,id_)["status"]=="created")
    time.sleep(2)
    assert order_state(client,id_)["status"]=="created"
    client.call(f"/orders/{id_}","PATCH",{"status":"cancelled"})
    history=admin.call("/admin/matching/history")
    assert len([s for s in history["samples"] if not s["completed"]])>=2
    assert all(set(s)=={"features","completed","observed_at"} for s in history["samples"])
    client.call("/admin/matching/history",expected=403)
    print("PASS: classifier, hard specialty, explanations, automatic offer, decline, retry, timeout, anonymous history")


if __name__=="__main__":
    main()
