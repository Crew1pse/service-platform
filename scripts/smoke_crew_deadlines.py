"""Simulate elapsed deadlines in a disposable local demo database.

Requires psql, CREW_TEST_PG_DSN and CREW_TEST_ALLOW_CLOCK_FIXTURES=1. This test
intentionally changes timestamps of its own newly created test records.
Run only after smoke_crew_v23_browser.py on a temporary database.
"""
from datetime import datetime, timedelta, timezone
from os import getenv
from subprocess import run
from time import monotonic, sleep

from smoke import Session


def main():
    dsn=getenv("CREW_TEST_PG_DSN")
    if not dsn or getenv("CREW_TEST_ALLOW_CLOCK_FIXTURES")!="1":
        raise RuntimeError("Explicit disposable clock-fixture database required")
    owner,admin,first,second=[Session() for _ in range(4)]
    owner.login("client@demo.local")
    admin.login("admin@demo.local")
    u1=first.login("executor@demo.local")
    u2=second.login("executor2@demo.local")
    now=datetime.now(timezone.utc)
    payload={"skill":"plumbing","required_skills":["plumbing","electrical"],
             "provider_kind":"company","crew_size":2,"duration_minutes":30,"description":"Тест сроков V23",
             "address":"Тестовый объект","latitude":50.11,"longitude":8.68,
             "window_start":(now+timedelta(minutes=10)).isoformat(),
             "window_end":(now+timedelta(hours=1)).isoformat(),"auto_match":False}

    def sql(statement):
        run(["psql",dsn,"-v","ON_ERROR_STOP=1","-q","-c",statement],check=True)
    def create():
        return int(owner.call("/crew-requests","POST",payload,201)["id"])
    def get(job):
        return next(r for r in owner.call("/crew-requests")["items"] if r["id"]==job)
    def wait(job,predicate):
        deadline=monotonic()+15
        while monotonic()<deadline:
            value=get(job)
            if predicate(value):return value
            sleep(.4)
        raise AssertionError(get(job))
    def act(session,job,action,expected=200):
        return session.call(f"/crew-requests/{job}/action","POST",
            {"action":action,"attempt_id":get(job)["attempt_id"] or 0},expected)

    job=create()
    sql(f"UPDATE crew_requests SET window_start=now()-interval '2 hours',window_end=now()-interval '1 hour' WHERE id={job}")
    closed=wait(job,lambda r:r["status"]=="cancelled")
    assert closed["match_state"]=="window_closed" and not closed["auto_match"]

    job=create()
    admin.call(f"/crew-requests/{job}/assign","POST")
    act(first,job,"accept");act(second,job,"accept")
    attempt=int(get(job)["attempt_id"])
    sql(f"UPDATE crew_attempts SET planned_start=now()-interval '20 minutes' WHERE id={attempt}")
    late=wait(job,lambda r:r["late_at"] is not None)
    assert late["status"]=="confirmed" and all(not m["released"] for m in late["members"])
    first_warning=late["late_at"]
    sleep(3)
    assert get(job)["late_at"]==first_warning  # no repeated marking
    act(first,job,"arrive");act(second,job,"arrive")
    sql(f"UPDATE crew_requests SET window_start=now()-interval '2 hours',window_end=now()-interval '1 hour' WHERE id={job}")
    lead=next(m["worker_id"] for m in get(job)["members"] if m["position"]==1)
    act(first if lead==u1["id"] else second,job,"start",409)
    act(admin,job,"release")
    closed=wait(job,lambda r:r["status"]=="cancelled")
    assert closed["match_state"]=="window_closed" and all(m["released"] for m in closed["members"])
    print("PASS: overdue alert without releasing confirmed workers, reject late start, expire unserviceable requested job")


if __name__=="__main__":
    main()
