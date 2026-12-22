"""Role-specific teams and automatic crew queue, on disposable demo data only.

Run against V23. May also run after smoke_crew.py on the same test database.
Set CREW_TEST_EXPIRY_SECONDS=40 with OFFER_TIMEOUT_SECONDS=15 and
AUTO_MATCH_INTERVAL_SECONDS=2 to exercise non-response recovery.
"""
from datetime import datetime, timedelta, timezone
from os import getenv
from time import monotonic, sleep
from urllib.parse import urlencode
from uuid import uuid4

from smoke import Session


def main():
    owner, first, second, admin = [Session() for _ in range(4)]
    owner.login("client@demo.local")
    users=[first.login("executor@demo.local"),second.login("executor2@demo.local")]
    admin.login("admin@demo.local")
    now=datetime.now(timezone.utc)
    for worker,user,skill,competencies in [
        (first,users[0],"electrical",["leaks"]),
        (second,users[1],"plumbing",[]),
    ]:
        worker.call("/location","PUT",{"latitude":50.11,"longitude":8.68})
        worker.call("/availability","PUT",{"online":True})
        admin.call(f"/workers/{user['id']}","PUT",{"skill":skill,"rating":95})
        admin.call(f"/workers/{user['id']}/competencies","PUT",{"codes":competencies})
        if not any(datetime.fromisoformat(s["starts_at"])<=now<datetime.fromisoformat(s["ends_at"]) for s in worker.call("/shifts")):
            worker.call("/shifts","POST",{"starts_at":(now-timedelta(minutes=2)).isoformat(),
                        "ends_at":(now+timedelta(hours=5)).isoformat()},201)
    org=owner.call("/organizations","POST",{"kind":"company","name":"Mixed "+uuid4().hex[:8]},201)["id"]
    root=f"/organizations/{org}"
    provider=owner.call(root+"/providers")["items"][0]["id"]
    for worker,user in zip([first,second],users):
        invite=owner.call(root+"/invitations","POST",{"email":user["email"],"role":"master"},201)["id"]
        worker.call(f"/organizations/invitations/{invite}/decision","POST",{"accept":True})
        worker.call(root+f"/providers/{provider}/consent","PUT",{"enabled":True})
    owner.call(root+f"/providers/{provider}/status","PUT",{"enabled":True})

    payload={"skill":"plumbing","required_skills":["plumbing","electrical"],
             "description":"Сантехник и электрик","address":"Тестовый объект 23","latitude":50.11,"longitude":8.68,
             "crew_size":2,"duration_minutes":30,"provider_kind":"company","auto_match":False,
             "window_start":(now+timedelta(minutes=10)).isoformat(),
             "window_end":(now+timedelta(hours=1)).isoformat()}

    def create(**updates):
        return owner.call("/crew-requests","POST",{**payload,**updates},201)["id"]
    def get(job):
        return next(r for r in owner.call("/crew-requests")["items"] if r["id"]==job)
    def wait(job,predicate,seconds=25):
        deadline=monotonic()+seconds
        while monotonic()<deadline:
            value=get(job)
            if predicate(value):return value
            sleep(.4)
        raise AssertionError(f"Timed out: {get(job)}")
    def toggle(session,job,enabled,expected=200):
        return session.call(f"/crew-requests/{job}/automatic","PUT",{"enabled":enabled},expected)
    def act(session,job,action,expected=200):
        return session.call(f"/crew-requests/{job}/action","POST",
            {"action":action,"attempt_id":get(job)["attempt_id"] or 0},expected)

    owner.call("/crew-requests","POST",{**payload,"required_skills":["electrical","plumbing"]},400)
    owner.call("/crew-requests","POST",{**payload,"required_skills":["plumbing"]},400)
    owner.call("/crew-requests","POST",{**payload,"required_skills":["plumbing","unknown"]},400)

    job=create()
    assert not get(job)["auto_match"]
    toggle(first,job,True,403)
    toggle(owner,job,True)
    result=wait(job,lambda r:r["status"]=="offered")
    assert result["match_attempts"]>=1 and result["match_state"]=="offered"
    assert result["required_skills"]==["plumbing","electrical"]
    assert [(m["worker_id"],m["required_skill"]) for m in result["members"]]==[
        (users[1]["id"],"plumbing"),(users[0]["id"],"electrical")]
    toggle(owner,job,False,409)
    other=create(auto_match=True)
    no_match=wait(other,lambda r:r["match_state"]=="no_match")
    assert no_match["status"]=="requested"
    # Reservations are visible with their actual position/category.
    schedule="/schedule?"+urlencode({"from":now.isoformat(),"to":(now+timedelta(days=1)).isoformat()})
    assert {w["required_skill"] for w in admin.call(schedule)["crew"] if w["id"]==job}=={"plumbing","electrical"}
    assert any(item["request_id"]==job and item["required_skills"]==["plumbing","electrical"]
               for item in owner.call(root+"/crew-jobs")["items"])
    toggle(owner,other,False)
    act(owner,other,"cancel")
    act(admin,job,"release")
    assert get(job)["status"]=="requested" and not get(job)["auto_match"]
    assert all(m["released"] for m in get(job)["members"])
    admin.call(f"/crew-requests/{job}/assign","POST")
    act(first,job,"accept"); act(second,job,"accept")
    assert get(job)["status"]=="confirmed"
    act(first,job,"arrive"); act(second,job,"arrive")
    act(first,job,"start",409)
    act(second,job,"start")
    act(first,job,"done"); act(second,job,"done"); act(owner,job,"confirm")
    assert get(job)["status"]=="completed"

    # Rare specialization cannot be substituted by a higher rated worker.
    missing=create(skill="electrical",required_skills=["electrical","cleaning"],auto_match=True)
    result=wait(missing,lambda r:r["match_state"]=="no_match")
    assert result["last_match_attempt"] and result["next_match_at"]>result["last_match_attempt"]
    toggle(owner,missing,False)
    admin.call(f"/workers/{users[1]['id']}/competencies","PUT",{"codes":["deep_clean"]})
    toggle(owner,missing,True)
    result=wait(missing,lambda r:r["status"]=="offered")
    assert result["members"][1]["required_skill"]=="cleaning"
    act(owner,missing,"cancel")

    # An explicit release by a dispatcher pauses automatic search, while an
    # expired invitation does not keep sending to the same nonresponding worker.
    if getenv("CREW_TEST_EXPIRY_SECONDS"):
        timeout=create(auto_match=True)
        wait(timeout,lambda r:r["status"]=="offered")
        act(first,timeout,"accept")
        result=wait(timeout,lambda r:r["status"]=="requested" and r["match_state"]=="no_match",
                    int(getenv("CREW_TEST_EXPIRY_SECONDS","40")))
        assert all(m["released"] for m in result["members"])
        admin.call(f"/crew-requests/{timeout}/assign","POST",expected=409)
        act(owner,timeout,"cancel")

    print("PASS: ordered specialties, distinct workers, auto queue, concurrency exclusions, retry, pause/resume, schedule, organization register and completion")


if __name__=="__main__":
    main()
