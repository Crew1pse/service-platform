"""Mixed individual/crew calendar regression, on disposable demo data only."""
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
    org_name="Mixed calendar "+uuid4().hex[:8]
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
            "crew_size":2,"skill":"general","description":"Два мастера V25",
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

    # A crew can follow an ordinary offer, then another ordinary job and crew.
    a=single(10,30);offer(a)
    too_soon=crew(10,30);assign(too_soon,409);act(owner,too_soon,"cancel")
    b=crew(40,70);assign(b)
    c=single(80,110);offer(c)
    d=crew(120,150);assign(d)
    # Accept later appointments first: prefixes include both job types.
    accept_crew(d);patch(first,c,"accepted");accept_crew(b);patch(first,a,"accepted")
    patch(first,c,"on_the_way",409)
    health=admin.call("/schedule/health")["visits"]
    own=[v for v in health if v["worker_id"]==users[0]["id"]]
    assert [(v["source"],v["order_id"]) for v in own]==[("order",a),("crew",b),("order",c),("crew",d)],own
    assert all(not v["can_requeue"] for v in own)
    work=owner.call(root+"/workload")
    assert work["eligible_workers"]==2 and work["ready_workers"]==2
    assert work["booked_workers"]==2 and work["engaged_workers"]==0
    assert work["single_jobs"]==2 and work["crew_jobs"]==2 and work["reserved_person_minutes"]==90,work
    first.call(root+"/workload",expected=403)
    # Calendar intervals for one physical worker are disjoint.
    schedule=first.call("/schedule?"+urlencode({"from":at(0),"to":at(180)}))
    visits=sorted(schedule["orders"]+schedule["crew"],key=lambda w:w["planned_start"])
    assert len(visits)==4,visits
    for prev,nxt in zip(visits,visits[1:]):
        assert datetime.fromisoformat(nxt["planned_start"])>=datetime.fromisoformat(prev["planned_start"])+timedelta(minutes=prev["duration_minutes"]+5)
    if getenv("MIXED_BROWSER"):
        from check_mixed_browser import check_mixed_browser
        check_mixed_browser(org_name)
    finish_single(a)
    patch(first,c,"on_the_way",409)  # intervening crew is still reserved
    act(owner,b,"cancel")
    finish_single(c)
    act(owner,d,"cancel")

    # Two competing dispatch requests for the same tight window: only one
    # transaction wins, even across different kinds of plan.
    e=single(10,32);f=crew(10,32)
    def race(fn):
        try:
            fn()
            return True
        except RuntimeError as err:
            if "409, expected 200" not in str(err):
                raise
            return False
    with ThreadPoolExecutor(2) as pool:
        results=list(pool.map(race,[lambda:offer(e),lambda:assign(f,session=admin2)]))
    assert sum(results)==1,results
    patch(owner,e,"cancelled")
    act(owner,f,"cancel")

    # A group can be followed by an individual order before all group
    # members have accepted. Work cannot start out of sequence.
    g=crew(10,40);assign(g)
    h=single(50,85);offer(h)
    patch(first,h,"accepted");accept_crew(g)
    patch(first,h,"on_the_way",409)
    act(first,g,"arrive");act(second,g,"arrive")
    lead_id=next(m["worker_id"] for m in get(g)["members"] if m["position"]==1)
    lead=first if lead_id==users[0]["id"] else second
    act(lead,g,"start")
    patch(first,h,"on_the_way",409)
    act(first,g,"done")
    patch(first,h,"on_the_way",409)
    act(second,g,"done")
    assert get(g)["status"]=="awaiting_confirmation"
    # The group no longer consumes the physical resource while the client
    # deliberates; accounting still waits for customer confirmation.
    finish_single(h)
    act(owner,g,"confirm")
    assert owner.call(root+"/workload")["booked_workers"]==0
    owner.call(root+f"/providers/{provider}/status","PUT",{"enabled":False})
    print("PASS: mixed booking in both directions, common group windows, route order, cross-kind race, workload/permissions, release and finance")


if __name__=="__main__":
    main()
