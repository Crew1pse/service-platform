"""Gap insertion, geographic filtering, scoped pagination and concurrency (demo only)."""
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from os import getenv
from urllib.parse import urlencode
from uuid import uuid4

from smoke import Session


def main():
    owner, first, second, admin, admin2 = [Session() for _ in range(5)]
    owner.login("client@demo.local")
    users=[first.login("executor@demo.local"),second.login("executor2@demo.local")]
    admin.login("admin@demo.local")
    admin2.login("admin@demo.local")
    now=datetime.now(timezone.utc)
    def at(minutes):
        return (now+timedelta(minutes=minutes)).isoformat()

    for worker,user in zip([first,second],users):
        worker.call("/location","PUT",{"latitude":50.11,"longitude":8.68})
        worker.call("/availability","PUT",{"online":True})
        admin.call(f"/workers/{user['id']}","PUT",{"skill":"general","rating":90})
        admin.call(f"/workers/{user['id']}/competencies","PUT",{"codes":[]})
        if not any(datetime.fromisoformat(s["starts_at"])<=now and datetime.fromisoformat(s["ends_at"])>=now+timedelta(hours=3)
                   for s in worker.call("/shifts")):
            worker.call("/shifts","POST",{"starts_at":at(-2),"ends_at":at(300)},201)
    # Isolate all prior company providers so only our two consenting masters
    # can form the requested crew.
    for o in owner.call("/organizations")["items"]:
        if o["role"]!="owner":
            continue
        for p in owner.call(f"/organizations/{o['id']}/providers")["items"]:
            if p["status"]=="active":
                owner.call(f"/organizations/{o['id']}/providers/{p['id']}/status","PUT",{"enabled":False})
    org_name="Gap calendar "+uuid4().hex[:8]
    org=owner.call("/organizations","POST",{"kind":"company","name":org_name},201)["id"]
    root=f"/organizations/{org}"
    provider=owner.call(root+"/providers")["items"][0]["id"]
    for worker,user in zip([first,second],users):
        invite=owner.call(root+"/invitations","POST",{"email":user["email"],"role":"master"},201)["id"]
        worker.call(f"/organizations/invitations/{invite}/decision","POST",{"accept":True})
        worker.call(root+f"/providers/{provider}/consent","PUT",{"enabled":True})
    owner.call(root+f"/providers/{provider}/status","PUT",{"enabled":True})
    service=next(s for s in owner.call("/catalog") if s["skill"]=="general")
    common={"address":"Тест единого расписания","latitude":50.11,"longitude":8.68,"auto_match":False,"duration_minutes":15}
    q=owner.call("/catalog/quote","POST",{"service_id":service["id"],"duration_minutes":15})
    group_input={"required_skills":["general","general"],"service_ids":[service["id"]]*2,
                 "provider_kind":"company","duration_minutes":15}
    gq=owner.call("/crew-requests/quote","POST",group_input)
    def single(start,end):
        return owner.call("/orders","POST",{**common,"provider_preference":"company",
            "service_id":service["id"],"quote_revision":q["revision"],"quote_price_minor":q["price_minor"],
            "window_start":at(start),"window_end":at(end)},201)["id"]
    def crew(start,end):
        return owner.call("/crew-requests","POST",{**common,**group_input,
            "crew_size":2,"skill":"general","description":"Два мастера V26",
            "quote_revision":gq["revision"],"quote_price_minor":gq["price_minor"],
            "window_start":at(start),"window_end":at(end)},201)["id"]
    def patch(session,id,status,expected=200,**body):
        return session.call(f"/orders/{id}","PATCH",{"status":status,**body},expected)
    def offer(id,expected=200,session=admin):
        return patch(session,id,"offered",expected,executor=users[0]["email"])
    def assign(id,expected=200,session=admin):
        return session.call(f"/crew-requests/{id}/assign","POST",expected=expected)
    def get(id):
        return next(r for r in owner.call("/crew-requests")["items"] if r["id"]==id)
    def act(session,id,action,expected=200):
        return session.call(f"/crew-requests/{id}/action","POST",
            {"action":action,"attempt_id":get(id)["attempt_id"] or 0},expected)
    def accept_crew(id):
        act(first,id,"accept");act(second,id,"accept")
    def finish_single(id):
        for status in ("on_the_way","arrived","in_progress","awaiting_confirmation"):
            patch(first,id,status)
        patch(owner,id,"completed")


    # Book the last appointment first. An earlier order and a common crew
    # should fit in the two free intervals, without moving that appointment.
    future=crew(120,150);assign(future);accept_crew(future)
    late_start=get(future)["planned_start"]
    early=single(20,46);offer(early);patch(first,early,"accepted")
    middle=crew(70,95);assign(middle);accept_crew(middle)
    assert get(future)["planned_start"]==late_start

    # Batch CP-SAT also uses the free interval before the fixed crew.
    last_gap=single(95,115)
    plan=admin.call("/dispatch/preview","POST")
    chosen=next(a for a in plan["assignments"] if a["order_id"]==last_gap)
    assert datetime.fromisoformat(chosen["planned_start"])<datetime.fromisoformat(late_start)
    admin.call("/dispatch/apply","POST",{"plan_id":plan["plan_id"]})
    executor=first if chosen["executor_id"]==users[0]["id"] else second
    patch(executor,last_gap,"accepted")
    assert get(future)["planned_start"]==late_start
    patch(executor,last_gap,"on_the_way",409)

    # Cancelling the middle crew releases its slot without moving the others.
    act(owner,middle,"cancel")
    replacement=single(70,93);offer(replacement);patch(first,replacement,"accepted")
    assert get(future)["planned_start"]==late_start
    scope="/schedule?"+urlencode({"from":at(0),"to":at(180),"worker_id":users[0]["id"]})
    calendar=admin.call(scope)
    assert all(v["executor_id"]==users[0]["id"] for v in calendar["orders"]+calendar["crew"]+calendar["shifts"])
    assert any(v["id"]==replacement for v in calendar["orders"])
    for id in (early,last_gap,replacement):patch(admin,id,"cancelled")
    act(owner,future,"cancel")

    # Independent resource writes succeed; only one request can win a race
    # on the very same physical resource and a tight slot.
    def attempt(args):
        id,master,session=args
        try:
            patch(session,id,"offered",executor=master["email"])
            return True
        except RuntimeError as err:
            if "409, expected 200" not in str(err):raise
            return False
    a,b=single(20,42),single(20,42)
    with ThreadPoolExecutor(2) as pool:
        assert all(pool.map(attempt,[(a,users[0],admin),(b,users[1],admin2)]))
    patch(owner,a,"cancelled");patch(owner,b,"cancelled")
    c,d=single(20,42),single(20,42)
    with ThreadPoolExecutor(2) as pool:
        assert sum(pool.map(attempt,[(c,users[0],admin),(d,users[0],admin2)]))==1
    patch(owner,c,"cancelled");patch(owner,d,"cancelled")

    # The automatic radius filters out a far-away worker even when the
    # appointment window would allow a long trip. Manual dispatch is separate.
    distant=owner.call("/orders","POST",{**common,"latitude":50.11,"longitude":9.7,"provider_preference":"company",
        "service_id":service["id"],"quote_revision":q["revision"],"quote_price_minor":q["price_minor"],
        "window_start":at(180),"window_end":at(280)},201)["id"]
    plan=admin.call("/dispatch/preview","POST")
    assert distant in plan["unassigned"],plan
    patch(owner,distant,"cancelled")

    page=admin.call("/workers?paged=1&limit=1")
    assert len(page["items"])==1 and page["next_after_id"]
    next_page=admin.call("/workers?paged=1&limit=1&after_id="+str(page["next_after_id"]))
    assert len(next_page["items"])==1 and next_page["items"][0]["id"]>page["items"][0]["id"]
    found=admin.call("/workers?paged=1&"+urlencode({"q":users[1]["email"]}))
    assert [w["id"] for w in found["items"]]==[users[1]["id"]]
    assert [w["id"] for w in first.call("/workers?paged=1")["items"]]==[users[0]["id"]]
    owner.call("/workers?paged=1",expected=403)
    admin.call("/workers?paged=1&limit=101",expected=400)
    print("PASS: fixed visits preserved, manual/CP-SAT/crew gap insertion, cancellation reuse, races, geographic radius, pagination and permissions")


if __name__=="__main__":
    main()
