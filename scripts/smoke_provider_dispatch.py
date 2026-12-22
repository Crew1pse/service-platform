"""Provider-aware assignment, consent, stale plan and physical-resource safety.
Run against a fresh disposable demo database.
"""
from datetime import datetime, timedelta, timezone
from time import sleep, monotonic
from uuid import uuid4

from smoke import Session


def main():
    owner, worker, other, admin = [Session() for _ in range(4)]
    owner.login("client@demo.local")
    master = worker.login("executor@demo.local")
    other.login("executor2@demo.local")
    admin.login("admin@demo.local")
    now = datetime.now(timezone.utc)
    worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
    worker.call("/availability", "PUT", {"online": True})
    admin.call(f"/workers/{master['id']}", "PUT", {"skill": "general", "rating": 90})
    worker.call("/shifts", "POST", {"starts_at": (now-timedelta(minutes=2)).isoformat(),
                                   "ends_at": (now+timedelta(hours=8)).isoformat()}, 201)
    tag = uuid4().hex[:8]
    a = owner.call("/organizations", "POST", {"kind": "company", "name": "Company "+tag}, 201)["id"]
    b = other.call("/organizations", "POST", {"kind": "company", "name": "Other "+tag}, 201)["id"]
    A, B = f"/organizations/{a}", f"/organizations/{b}"
    company = owner.call(A+"/providers")["items"][0]
    other_company = other.call(B+"/providers")["items"][0]
    C, O = A+f"/providers/{company['id']}", B+f"/providers/{other_company['id']}"
    owner.call(C+"/status", "PUT", {"enabled": True}, 409)
    owner.call(C+"/consent", "PUT", {"enabled": True}, 403)
    worker.call(C+"/consent", "PUT", {"enabled": True}, 404)
    for manager, path in [(owner, A), (other, B)]:
        invite = manager.call(path+"/invitations","POST",{"email":"executor@demo.local","role":"master"},201)["id"]
        worker.call(f"/organizations/invitations/{invite}/decision","POST",{"accept":True})
    worker.call(C+"/status","PUT",{"enabled":True},403)
    worker.call(C+"/consent","PUT",{"enabled":True})
    worker.call(O+"/consent","PUT",{"enabled":True})
    owner.call(C+"/status","PUT",{"enabled":True})
    other.call(O+"/status","PUT",{"enabled":True})
    owner.call(B+f"/providers/{other_company['id']}/status","PUT",{"enabled":False},404)
    team_id=owner.call(A+"/teams","POST",{"name":"Crew "+tag},201)["id"]
    T=A+f"/teams/{team_id}"
    team=next(p for p in owner.call(A+"/providers")["items"] if p["kind"]=="team")
    P=A+f"/providers/{team['id']}"
    worker.call(P+"/consent","PUT",{"enabled":True},403)
    owner.call(T+"/members","POST",{"email":"executor@demo.local","role":"leader"})
    worker.call(P+"/consent","PUT",{"enabled":True})
    owner.call(P+"/status","PUT",{"enabled":True})
    assert owner.call(A+"/providers")["items"][0]["eligible_workers"] == 1
    worker.call(A+"/jobs",expected=403)
    owner.call(B+"/jobs",expected=404)

    service=next(s for s in owner.call("/catalog") if s["skill"]=="general")
    quote=owner.call("/catalog/quote","POST",{"service_id":service["id"],"duration_minutes":30})
    base={"service_id":service["id"],"quote_revision":quote["revision"],"quote_price_minor":quote["price_minor"],
          "address":"Provider test","latitude":50.11,"longitude":8.68,"duration_minutes":30,
          "auto_match":False,"window_start":(now+timedelta(minutes=30)).isoformat(),
          "window_end":(now+timedelta(minutes=61)).isoformat()}
    owner.call("/orders","POST",{**base,"provider_preference":"invalid"},400)
    def create(kind, **kwargs):
        return owner.call("/orders","POST",{**base,"provider_preference":kind,**kwargs},201)
    def preview():
        return admin.call("/dispatch/preview","POST")
    def apply(plan,expected=200):
        return admin.call("/dispatch/apply","POST",{"plan_id":plan["plan_id"]},expected)
    def get(order):
        return owner.call(f"/orders/{order['id']}")
    def cancel(order):
        owner.call(f"/orders/{order['id']}","PATCH",{"status":"cancelled"})

    # Both company and team (and solo) can refer to the same worker.
    jobs=[create(kind) for kind in ("company","team","solo")]
    plan=preview()
    assert len(plan["assignments"])==1,plan
    assert {j["id"] for j in jobs} == {plan["assignments"][0]["order_id"], *plan["unassigned"]}
    for job,kind in zip(jobs,("company","team","solo")):
        assert plan["candidates"][str(job["id"])][0]["provider_kind"]==kind,plan
    # Cancel unassigned jobs and recalculate; test company snapshot deterministically.
    for job in jobs: cancel(job)
    company_job=create("company")
    plan=preview()
    chosen=plan["assignments"][0]
    assert chosen["provider_id"]==company["id"] and chosen["executor_id"]==master["id"],chosen
    owner.call(C+"/status","PUT",{"enabled":False})
    apply(plan,409)
    assert get(company_job)["status"]=="created"
    owner.call(C+"/status","PUT",{"enabled":True})
    plan=preview();apply(plan);apply(plan,409)
    assert get(company_job)["provider_kind"]=="company"
    assert get(company_job)["provider_id"]==company["id"]
    assert owner.call(A+"/jobs")["items"][0]["id"]==company_job["id"]
    assert not other.call(B+"/jobs")["items"]
    # Physical reservation blocks same time through another provider.
    overlap=create("team")
    assert overlap["id"] in preview()["unassigned"]
    admin.call(f"/orders/{overlap['id']}","PATCH",{"status":"offered","executor":"executor@demo.local"},409)
    worker.call(C+"/consent","PUT",{"enabled":False},409)
    owner.call(A+f"/members/{master['id']}","DELETE",expected=409)
    worker.call(A+"/leave","POST",expected=409)
    owner.call(C+"/status","PUT",{"enabled":False})
    worker.call(f"/orders/{company_job['id']}","PATCH",{"status":"accepted"})
    # Pausing doesn't invalidate an existing accepted assignment.
    for status in ("on_the_way","arrived","in_progress","awaiting_confirmation"):
        worker.call(f"/orders/{company_job['id']}","PATCH",{"status":status})
    owner.call(f"/orders/{company_job['id']}","PATCH",{"status":"completed"})
    assert get(company_job)["provider_id"]==company["id"]
    worker.call(C+"/consent","PUT",{"enabled":False})
    # The team may now offer. Its roster cannot be removed while reserved.
    plan=preview();assert plan["assignments"][0]["provider_id"]==team["id"];apply(plan)
    owner.call(T,"DELETE",expected=409)
    owner.call(T+f"/members/{master['id']}","DELETE",expected=409)
    worker.call(f"/orders/{overlap['id']}","PATCH",{"status":"created"})
    assert get(overlap)["provider_id"] is None and get(overlap)["provider_name"]==""
    assert overlap["id"] in preview()["unassigned"]  # not re-offered via the same person
    cancel(overlap)
    owner.call(T+f"/members/{master['id']}","DELETE")
    owner.call(T+"/members","POST",{"email":"executor@demo.local","role":"member"})
    assert not next(p for p in worker.call(A+"/providers")["items"] if p["id"]==team["id"])["consented"]
    # Auto applies company preference and the eligible alternate company.
    auto=create("company",auto_match=True,window_start=(now+timedelta(hours=2)).isoformat(),
                window_end=(now+timedelta(hours=3)).isoformat())
    deadline=monotonic()+35
    while monotonic()<deadline and get(auto)["status"]=="created": sleep(0.5)
    assert get(auto)["provider_id"]==other_company["id"],get(auto)
    owner.call(f"/orders/{auto['id']}","PATCH",{"status":"cancelled"})
    worker.call(O+"/consent","PUT",{"enabled":False})
    worker.call(B+"/leave","POST")
    print("PASS: real provider selection, consent, roles, mixed-kind no-overlap, stale plan, lifecycle, roster guards, cancellation/rejection, automatic assignment")

if __name__=="__main__":
    main()
