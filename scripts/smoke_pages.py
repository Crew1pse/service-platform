"""Regression of V13 server pagination, period reports and calendar evolution.

Run after scripts/smoke.py on a disposable demo database. Creates 105 orders
with automatic matching disabled and two future shifts.
"""
import datetime as dt
from urllib.parse import urlencode
from uuid import uuid4

from smoke import Session


def url(path, **params):
    return path + "?" + urlencode(params)


def main():
    admin, client, worker = Session(), Session(), Session()
    admin.login("admin@demo.local")
    client.login("client@demo.local")
    account = worker.login("executor@demo.local")
    now = dt.datetime.now(dt.timezone.utc)
    today = now.date().isoformat()
    report_url = url("/admin/analytics", **{"from": today, "to": today})
    baseline = admin.call(report_url)
    initial_summary = client.call("/orders/summary")
    client.call(report_url, expected=403)
    worker.call(report_url, expected=403)
    admin.call(url("/admin/analytics", **{"from": "2026-02-02", "to": "2026-01-01"}), expected=400)
    service = next(s for s in client.call("/catalog") if s["skill"] == "general")
    quote_body = {"service_id": service["id"], "duration_minutes": 30}
    quote = client.call("/catalog/quote", "POST", quote_body)
    prefix = "Pagination " + uuid4().hex
    payload = {
        **quote_body, "quote_price_minor": quote["price_minor"], "quote_revision": quote["revision"],
        "window_start": (now+dt.timedelta(days=1)).isoformat(),
        "window_end": (now+dt.timedelta(days=1,hours=4)).isoformat(),
        "auto_match": False,
    }
    ids = []
    for i in range(105):
        order = client.call("/orders", "POST", {**payload, "address": f"{prefix} {i} literal_%",}, 201)
        ids.append(order["id"])

    seen = []
    for offset in range(0,105,20):
        page = client.call(url("/orders/page",q=prefix,limit=20,offset=offset,skill="general",status="created"))
        assert page["total"] == 105 and page["offset"] == offset
        assert all(o["net_minor"] is None for o in page["items"])
        seen.extend(o["id"] for o in page["items"])
    assert seen == ids[::-1]
    summary = client.call("/orders/summary")
    assert summary["total"] == initial_summary["total"]+105 and summary["active"] == initial_summary["active"]+105
    assert ids[0] not in [x["id"] for x in client.call("/orders")]
    assert client.call(f"/orders/{ids[0]}")["id"] == ids[0]
    worker.call(f"/orders/{ids[0]}",expected=404)
    assert worker.call(url("/orders/page",q=prefix))["total"] == 0
    assert admin.call(url("/orders/page",q=prefix))["total"] == 105
    assert client.call(url("/orders/page",q=prefix+" 0 literal_%"))["total"] == 1
    assert client.call(url("/orders/page",q=prefix+" 0 literal_xxx"))["total"] == 0
    assert client.call(url("/orders/page",q=f"#{ids[0]}"))["items"][0]["id"] == ids[0]
    assert client.call(url("/orders/page",id=ids[0]))["total"] == 1
    assert client.call(url("/orders/page",q=prefix,scope="history"))["total"] == 0
    for extra in ("limit=101","offset=-1","scope=invalid","skill=invalid","status=invalid","id=-1"):
        client.call("/orders/page?"+extra,expected=400)

    report = admin.call(report_url)
    assert report["total"] == baseline["total"] + 105, report
    assert len(report["daily"]) == 1 and report["daily"][0]["created"] == report["total"]
    assert sum(x["count"] for x in report["statuses"]) == report["total"]
    assert sum(x["count"] for x in report["skills"]) == report["total"]
    assert report["finance"] == baseline["finance"]
    empty = admin.call(url("/admin/analytics", **{"from":"2000-01-01","to":"2000-01-03"}))
    assert empty["total"] == 0 and len(empty["daily"]) == 3 and not any(d["created"] for d in empty["daily"])

    # Half-open overlapping range: the first shift begins on the previous day.
    start = now + dt.timedelta(days=10)
    first = worker.call("/shifts","POST",{"starts_at":start.isoformat(),"ends_at":(start+dt.timedelta(hours=3)).isoformat()},201)["id"]
    second = worker.call("/shifts","POST",{"starts_at":(start+dt.timedelta(hours=4)).isoformat(),"ends_at":(start+dt.timedelta(hours=7)).isoformat()},201)["id"]
    schedule = url("/schedule", **{"from":(start+dt.timedelta(hours=1)).isoformat(),"to":(start+dt.timedelta(hours=4)).isoformat()})
    assert [s["id"] for s in worker.call(schedule)["shifts"]] == [first]
    assert [s["id"] for s in admin.call(schedule)["shifts"] if s["executor_id"]==account["id"]] == [first]
    client.call(schedule,expected=403)
    client.call(f"/shifts/{first}","PUT",{},403)
    worker.call(f"/shifts/{first}","PUT",{"starts_at":start.isoformat(),"ends_at":(start+dt.timedelta(hours=5)).isoformat()},409)
    worker.call(f"/shifts/{first}","PUT",{"starts_at":start.isoformat(),"ends_at":(start+dt.timedelta(hours=2)).isoformat()})
    assert dt.datetime.fromisoformat(worker.call(schedule)["shifts"][0]["ends_at"]) == start+dt.timedelta(hours=2)
    worker.call(f"/shifts/{first}","DELETE")
    worker.call(f"/shifts/{second}","DELETE")
    print("PASS: 105 orders, six pages, exact ID, literal search, role isolation, UTC reports, interval overlap, shift conflicts and edit.")


if __name__ == "__main__":
    main()
