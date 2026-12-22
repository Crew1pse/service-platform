"""End-to-end crew workflow. Use a fresh, disposable demo database only."""
from datetime import datetime, timedelta, timezone
from os import getenv
from time import monotonic, sleep
from uuid import uuid4
from urllib.parse import urlencode

from smoke import Session


def main():
    client, first, second, admin = [Session() for _ in range(4)]
    client.login("client@demo.local")
    users = [first.login("executor@demo.local"), second.login("executor2@demo.local")]
    admin.login("admin@demo.local")
    workers = [first, second]
    now = datetime.now(timezone.utc)
    for worker, user in zip(workers, users):
        worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
        worker.call("/availability", "PUT", {"online": True})
        admin.call(f"/workers/{user['id']}", "PUT", {"skill": "general", "rating": 90})
        worker.call("/shifts", "POST", {"starts_at": (now-timedelta(minutes=2)).isoformat(),
                    "ends_at": (now+timedelta(hours=5)).isoformat()}, 201)
    org = client.call("/organizations", "POST", {"kind": "company", "name": "Crew " + uuid4().hex[:8]}, 201)["id"]
    root = f"/organizations/{org}"
    provider = client.call(root + "/providers")["items"][0]["id"]
    consent = root + f"/providers/{provider}/consent"
    for worker, user in zip(workers, users):
        invite = client.call(root + "/invitations","POST",{"email":user["email"],"role":"master"},201)["id"]
        worker.call(f"/organizations/invitations/{invite}/decision","POST",{"accept":True})
        worker.call(consent,"PUT",{"enabled":True})
    client.call(root+f"/providers/{provider}/status","PUT",{"enabled":True})
    payload = {"skill":"general","description":"Два мастера для монтажа","address":"Тестовый объект",
               "latitude":50.11,"longitude":8.68,"duration_minutes":30,"crew_size":2,"provider_kind":"company",
               "window_start":(now+timedelta(minutes=10)).isoformat(),"window_end":(now+timedelta(hours=1)).isoformat()}

    def create():
        return client.call("/crew-requests","POST",payload,201)["id"]

    def get(job, session=client):
        return next(r for r in session.call("/crew-requests")["items"] if r["id"]==job)

    def act(session, job, action, expected=200, attempt=None):
        if attempt is None:
            attempt=get(job)["attempt_id"] or 0
        return session.call(f"/crew-requests/{job}/action","POST",
                            {"action":action,"attempt_id":attempt},expected)

    def assign(job,expected=200):
        return admin.call(f"/crew-requests/{job}/assign","POST",expected=expected)

    client.call("/crew-requests","POST",{**payload,"crew_size":1},400)
    job=create()
    client.call(f"/crew-requests/{job}/assign","POST",expected=403)
    assert first.call("/crew-requests")["items"]==[]
    assign(job)
    offered=get(job)
    assert offered["status"]=="offered" and len(offered["members"])==2 and offered["provider_name"]
    assert {m["worker_id"] for m in offered["members"]}=={u["id"] for u in users}
    assign(job,409)
    first.call(consent,"PUT",{"enabled":False},409)
    org_list=client.call(root+"/crew-jobs")["items"]
    assert org_list[0]["request_id"]==job and len(org_list[0]["members"])==2 and "address" not in org_list[0]
    first.call(root+"/crew-jobs",expected=403)
    schedule="/schedule?"+urlencode({"from":now.isoformat(),"to":(now+timedelta(days=1)).isoformat()})
    assert len([w for w in admin.call(schedule)["crew"] if w["id"]==job])==2
    assert len([w for w in first.call(schedule)["crew"] if w["id"]==job])==1

    service=next(s for s in client.call("/catalog") if s["skill"]=="general")
    quote=client.call("/catalog/quote","POST",{"service_id":service["id"],"duration_minutes":30})
    single=client.call("/orders","POST",{"service_id":service["id"],"quote_revision":quote["revision"],
        "quote_price_minor":quote["price_minor"],"address":"Тест обычного заказа","latitude":50.11,"longitude":8.68,
        "duration_minutes":30,"auto_match":False,"window_start":payload["window_start"],"window_end":payload["window_end"]},201)
    assert single["id"] in admin.call("/dispatch/preview","POST")["unassigned"]
    admin.call(f"/orders/{single['id']}","PATCH",{"status":"offered","executor":users[0]["email"]},409)
    first.call("/availability","PUT",{"online":False})
    act(first,job,"accept",409)
    first.call("/availability","PUT",{"online":True})
    act(first,job,"accept")
    assert get(job)["status"]=="offered"
    act(first,job,"start",409)
    act(second,job,"decline")
    assert get(job)["status"]=="requested" and all(m["released"] for m in get(job)["members"])
    assign(job,409)  # a real refusal is not retried on the same request
    act(client,job,"cancel")
    # Release both physical masters. The ordinary order becomes assignable.
    assert single["id"] in {item["order_id"] for item in admin.call("/dispatch/preview","POST")["assignments"]}
    client.call(f"/orders/{single['id']}","PATCH",{"status":"cancelled"})

    job=create()
    assign(job)
    attempt=get(job)["attempt_id"]
    act(first,job,"accept",409,attempt+999)
    act(first,job,"accept")
    act(second,job,"accept")
    assert get(job)["status"]=="confirmed"
    act(client,job,"confirm",409)
    act(first,job,"arrive")
    act(second,job,"arrive")
    lead_id=next(m["worker_id"] for m in get(job)["members"] if m["position"]==1)
    lead=workers[next(i for i,u in enumerate(users) if u["id"]==lead_id)]
    other=second if lead is first else first
    act(other,job,"start",409)
    act(lead,job,"start")
    act(first,job,"done")
    assert get(job)["status"]=="in_progress"
    act(second,job,"done")
    assert get(job)["status"]=="awaiting_confirmation"
    assert all(m["released"] for m in get(job)["members"])
    act(client,job,"confirm")
    assert get(job)["status"]=="completed"
    assert get(job,first)["status"]=="completed"
    assert not [w for w in admin.call(schedule)["crew"] if w["id"]==job]
    job=create(); assign(job); act(first,job,"accept"); act(second,job,"accept")
    act(first,job,"arrive"); act(second,job,"arrive")
    lead_id=next(m["worker_id"] for m in get(job)["members"] if m["position"]==1)
    lead=workers[next(i for i,u in enumerate(users) if u["id"]==lead_id)]
    act(lead,job,"start")
    act(client,job,"abort",403)
    act(admin,job,"abort",400)
    admin.call(f"/crew-requests/{job}/action","POST",{"action":"abort","attempt_id":get(job)["attempt_id"],"reason":"Тест остановки"})
    assert get(job)["status"]=="cancelled" and get(job)["resolution_note"]=="Тест остановки"
    assert all(m["released"] for m in get(job)["members"])

    if getenv("CREW_TEST_EXPIRY_SECONDS"):
        job=create(); assign(job); act(first,job,"accept")
        deadline=monotonic()+int(getenv("CREW_TEST_EXPIRY_SECONDS","30"))
        while monotonic()<deadline and get(job)["status"]=="offered": sleep(.5)
        assert get(job)["status"]=="requested",get(job)
        assert all(m["released"] for m in get(job)["members"])
        act(client,job,"cancel")
    first.call(consent,"PUT",{"enabled":False})
    second.call(consent,"PUT",{"enabled":False})
    print("PASS: group matching, permissions, single-order exclusion, partial acceptance, decline, release, shared work and completion")


if __name__=="__main__":
    main()
