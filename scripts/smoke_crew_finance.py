"""V24 end-to-end financial checks. Use only a disposable demo database."""
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from uuid import uuid4

from smoke import Session


def main():
    owner, first, second, admin, duplicate = [Session() for _ in range(5)]
    owner.login("client@demo.local")
    duplicate.login("client@demo.local")
    users = [first.login("executor@demo.local"), second.login("executor2@demo.local")]
    admin.login("admin@demo.local")
    now = datetime.now(timezone.utc)
    for worker, user, skill in zip([first, second], users, ["plumbing", "electrical"]):
        worker.call("/location", "PUT", {"latitude": 50.11, "longitude": 8.68})
        worker.call("/availability", "PUT", {"online": True})
        admin.call(f"/workers/{user['id']}", "PUT", {"skill": skill, "rating": 95})
        admin.call(f"/workers/{user['id']}/competencies", "PUT", {"codes": []})
        if not any(datetime.fromisoformat(s["starts_at"]) <= now < datetime.fromisoformat(s["ends_at"])
                   for s in worker.call("/shifts")):
            worker.call("/shifts", "POST", {"starts_at": (now-timedelta(minutes=2)).isoformat(),
                        "ends_at": (now+timedelta(hours=5)).isoformat()}, 201)
    # Isolate the chosen provider from organizations left by earlier smoke tests.
    for o in owner.call("/organizations")["items"]:
        if o["role"] != "owner":
            continue
        for p in owner.call(f"/organizations/{o['id']}/providers")["items"]:
            if p["status"] == "active":
                owner.call(f"/organizations/{o['id']}/providers/{p['id']}/status","PUT",{"enabled":False})
    org = owner.call("/organizations","POST",{"kind":"company","name":"Finance "+uuid4().hex[:8]},201)["id"]
    root = f"/organizations/{org}"
    provider = owner.call(root+"/providers")["items"][0]["id"]
    for worker,user in zip([first,second],users):
        invite = owner.call(root+"/invitations","POST",{"email":user["email"],"role":"master"},201)["id"]
        worker.call(f"/organizations/invitations/{invite}/decision","POST",{"accept":True})
        worker.call(root+f"/providers/{provider}/consent","PUT",{"enabled":True})
    owner.call(root+f"/providers/{provider}/status","PUT",{"enabled":True})
    catalog=owner.call("/catalog")
    services=[next(s for s in catalog if s["skill"]==skill) for skill in ["plumbing","electrical"]]
    inputs={"required_skills":["plumbing","electrical"],"service_ids":[s["id"] for s in services],
            "duration_minutes":30,"provider_kind":"company"}
    payload={**inputs,"skill":"plumbing","description":"Комплексные работы","address":"Тест V24",
             "latitude":50.11,"longitude":8.68,"crew_size":2,"auto_match":False,
             "window_start":(now+timedelta(minutes=10)).isoformat(),
             "window_end":(now+timedelta(hours=1)).isoformat()}
    quote_path="/crew-requests/quote"
    first.call(quote_path,"POST",inputs,403)
    owner.call(quote_path,"POST",{**inputs,"service_ids":inputs["service_ids"][::-1]},400)
    old=owner.call(quote_path,"POST",inputs)
    settings=admin.call("/commerce/crew-rate")
    owner.call("/commerce/crew-rate",expected=403)
    owner.call("/commerce/crew-rate","PUT",settings,403)
    changed=admin.call("/commerce/crew-rate","PUT",{**settings,"organization_bps":(settings["organization_bps"]+1)%5001})
    owner.call("/crew-requests","POST",{**payload,"quote_revision":old["revision"],"quote_price_minor":old["price_minor"]},409)
    quote=owner.call(quote_path,"POST",inputs)
    assert quote["price_minor"] == quote["commission_minor"]+quote["organization_minor"]+quote["net_minor"]
    body={**payload,"quote_revision":quote["revision"],"quote_price_minor":quote["price_minor"]}
    owner.call("/crew-requests","POST",{**body,"quote_price_minor":1},409)
    owner.call("/crew-requests","POST",payload,400)
    before=[w.call("/finance")["totals"] for w in [first,second,admin]]
    def get(job,session=owner):
        return next(r for r in session.call("/crew-requests")["items"] if r["id"]==job)
    def action(session,job,value,expected=200):
        return session.call(f"/crew-requests/{job}/action","POST",
                            {"action":value,"attempt_id":get(job)["attempt_id"] or 0},expected)
    cancelled=owner.call("/crew-requests","POST",body,201)["id"]
    action(owner,cancelled,"cancel")
    assert owner.call(root+"/finance")["totals"]["net_minor"]==0
    assert [w.call("/finance")["totals"] for w in [first,second,admin]]==before
    keyed={**body,"request_key":uuid4().hex}
    with ThreadPoolExecutor(2) as pool:
        created=list(pool.map(lambda session: session.call("/crew-requests","POST",keyed,201)["id"],[owner,duplicate]))
    assert created[0]==created[1]
    job=created[0]
    assert get(job)["price_minor"]==quote["price_minor"]
    conflict=owner.call("/crew-requests","POST",{**keyed,"address":"Different address"},409)
    assert conflict["code"]=="request_key_conflict"
    # Revert the organization rate and revise retail tariff after quotation.
    admin.call("/commerce/crew-rate","PUT",{**changed,"organization_bps":settings["organization_bps"]})
    service=services[0]
    new_service=admin.call(f"/catalog/{service['id']}","PUT",{**service,"base_minor":service["base_minor"]+100})
    assert get(job)["price_minor"]==quote["price_minor"]
    # A committed key must replay even when the quote would now be rejected.
    assert duplicate.call("/crew-requests","POST",keyed,201)["id"]==job
    admin.call(f"/catalog/{service['id']}","PUT",{**new_service,"base_minor":service["base_minor"]})
    admin.call(f"/crew-requests/{job}/assign","POST")
    offered=get(job)
    assert offered["provider_name"].startswith("Finance ")
    assert get(job,first)["my_net_minor"]==quote["lines"][0]["net_minor"]
    assert get(job,second)["my_net_minor"]==quote["lines"][1]["net_minor"]
    action(first,job,"accept"); action(second,job,"accept")
    action(first,job,"arrive"); action(second,job,"arrive")
    action(first,job,"start")
    action(first,job,"done"); action(second,job,"done")
    assert get(job)["status"]=="awaiting_confirmation"
    assert [w.call("/finance")["totals"] for w in [first,second,admin]]==before

    attempt=get(job)["attempt_id"]
    # Independent sessions race the same confirmation, only one may win.
    def confirm(session):
        try:
            session.call(f"/crew-requests/{job}/action","POST",{"action":"confirm","attempt_id":attempt})
            return True
        except RuntimeError as err:
            if "409, expected 200" not in str(err):
                raise
            return False
    with ThreadPoolExecutor(2) as pool:
        assert sorted(pool.map(confirm,[owner,duplicate])) == [False,True]
    replay=duplicate.call("/crew-requests","POST",keyed,201)
    assert replay["id"]==job and replay["status"]=="completed"
    for worker,old_balance,line in zip([first,second],before,quote["lines"]):
        f=worker.call("/finance")
        assert f["totals"]["net_minor"]-old_balance["net_minor"]==line["net_minor"]
        hits=[e for e in f["entries"] if e["source"]=="crew" and e["order_id"]==job]
        assert len(hits)==1 and hits[0]["net_minor"]==line["net_minor"]
    balance=admin.call("/finance")["totals"]
    for key,amount in [("gross_minor",quote["price_minor"]),("commission_minor",quote["commission_minor"]),
                       ("organization_minor",quote["organization_minor"]),("net_minor",quote["net_minor"])]:
        assert balance[key]-before[-1][key]==amount
    f=owner.call(root+"/finance")
    assert f["totals"]["net_minor"]==quote["organization_minor"] and len(f["entries"])==1
    assert any(e["request_id"]==job for e in admin.call("/organization-finance")["entries"])
    first.call(root+"/finance",expected=403)
    first.call(root+"/payouts","POST",{"amount_minor":1,"request_key":uuid4().hex},403)
    # Owner/accountant permissions and organization payout idempotency.
    owner.call(root+f"/members/{users[1]['id']}","PATCH",{"role":"accountant"})
    assert second.call(root+"/finance")["totals"]["net_minor"]==quote["organization_minor"]
    second.call(root+"/payouts","POST",{"amount_minor":1,"request_key":uuid4().hex},403)
    amount=f["totals"]["available_minor"]
    request={"amount_minor":amount,"request_key":uuid4().hex}
    receipt=owner.call(root+"/payouts","POST",request,201)
    payout=receipt["id"]
    assert receipt=={"id":payout,"amount_minor":amount,"status":"requested"}
    assert owner.call(root+"/payouts","POST",request)==receipt
    assert owner.call(root+"/payouts","POST",{**request,"amount_minor":amount+1},409)["code"]=="request_key_conflict"
    assert owner.call(root+"/payouts","POST",{"amount_minor":1,"request_key":uuid4().hex},409)["code"]=="insufficient_funds"
    admin.call(f"/organization-payouts/{payout}","PATCH",{"status":"rejected"})
    assert owner.call(root+"/finance")["totals"]["available_minor"]==amount
    assert owner.call(root+"/payouts","POST",request)=={"id":payout,"amount_minor":amount,"status":"rejected"}
    paid_request={**request,"request_key":uuid4().hex}
    payout=owner.call(root+"/payouts","POST",paid_request,201)["id"]
    admin.call(f"/organization-payouts/{payout}","PATCH",{"status":"paid"})
    admin.call(f"/organization-payouts/{payout}","PATCH",{"status":"paid"},409)
    assert owner.call(root+"/payouts","POST",paid_request)=={"id":payout,"amount_minor":amount,"status":"paid"}
    assert owner.call(root+"/finance")["totals"]["available_minor"]==0
    # Group income is withdrawable through the normal worker wallet.
    worker_amount=first.call("/finance")["totals"]["available_minor"]
    request={"amount_minor":worker_amount,"request_key":uuid4().hex}
    p=first.call("/payouts","POST",request,201)["id"]
    assert first.call("/payouts","POST",request)["id"]==p
    first.call("/payouts","POST",{"amount_minor":1,"request_key":uuid4().hex},409)
    admin.call(f"/payouts/{p}","PATCH",{"status":"rejected"})
    day=now.date().isoformat()
    report=admin.call(f"/admin/analytics?from={day}&to={day}")
    assert report["finance"]["gross_minor"]==report["finance"]["commission_minor"]+report["finance"]["net_minor"]+report["finance"]["organization_minor"]
    # Restore role and disable provider to avoid affecting later test cases.
    owner.call(root+f"/members/{users[1]['id']}","PATCH",{"role":"master"})
    owner.call(root+f"/providers/{provider}/status","PUT",{"enabled":False})
    print("PASS: idempotent crew creation, quote roll-forward and snapshot, cancellation, concurrent confirmation, three-way reconciliation, permissions, idempotent demo payouts, analytics")


if __name__=="__main__":
    main()
