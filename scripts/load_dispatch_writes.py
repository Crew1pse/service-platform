"""Concurrent manual offers for distinct physical masters on the synthetic load DB.

Run only after seed_schedule_load.sql. Uses actual authenticated API writes,
then cancels each generated order. Never run on production data.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from copy import copy
from datetime import datetime, timedelta, timezone
from math import ceil
from time import perf_counter
from urllib.parse import urlencode

from load_mixed_schedule import cookies
from smoke import Session


def clone(session):
    result = Session()
    for cookie in cookies(session):
        cookies(result).set_cookie(copy(cookie))
    return result


def main(concurrency, count):
    admin, owner = Session(), Session()
    admin.login("admin@demo.local")
    owner.login("client@demo.local")
    # Use workers beyond the first 200, which hold the fixture appointments.
    workers=[]
    cursor=0
    while len(workers)<200+count:
        page=admin.call("/workers?"+urlencode({"paged":1,"limit":100,"q":"load-worker-","after_id":cursor}))
        workers.extend(page["items"])
        cursor=page["next_after_id"]
        if not cursor:break
    workers=workers[200:200+count]
    assert len(workers)==count and all(w["email"].endswith("@example.invalid") for w in workers)
    service=next(s for s in owner.call("/catalog") if s["skill"]=="general")
    quote=owner.call("/catalog/quote","POST",{"service_id":service["id"],"duration_minutes":15})
    now=datetime.now(timezone.utc)
    payload={"service_id":service["id"],"duration_minutes":15,"quote_revision":quote["revision"],
             "quote_price_minor":quote["price_minor"],"address":"Synthetic write benchmark",
             "latitude":50.11,"longitude":8.68,"provider_preference":"company","auto_match":False,
             "window_start":(now+timedelta(minutes=30)).isoformat(),
             "window_end":(now+timedelta(minutes=120)).isoformat()}
    ids=[owner.call("/orders","POST",payload,201)["id"] for _ in workers]

    def assign(pair):
        id,worker=pair
        session=clone(admin)
        start=perf_counter()
        session.call(f"/orders/{id}","PATCH",{"status":"offered","executor":worker["email"]})
        return (perf_counter()-start)*1000

    try:
        start=perf_counter()
        with ThreadPoolExecutor(max_workers=concurrency) as pool:
            latencies=sorted(pool.map(assign,zip(ids,workers)))
        elapsed=perf_counter()-start
        print(f"PASS: {count} committed offers, {concurrency} lanes, {count/elapsed:.1f} offers/s; p50={latencies[ceil(.5*count)-1]:.1f} ms p95={latencies[ceil(.95*count)-1]:.1f} ms")
    finally:
        for id in ids:
            owner.call(f"/orders/{id}","PATCH",{"status":"cancelled"})


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--concurrency",type=int,default=8)
    parser.add_argument("--count",type=int,default=64)
    args=parser.parse_args()
    if not 1<=args.concurrency<=32 or not 1<=args.count<=200:
        parser.error("Use 1–32 lanes and 1–200 orders")
    main(args.concurrency,args.count)
