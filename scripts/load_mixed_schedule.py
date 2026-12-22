"""Concurrent read-only benchmark after seed_schedule_load.sql in a test DB."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from copy import copy
from datetime import datetime, timedelta, timezone
from math import ceil
from time import perf_counter
from urllib.parse import urlencode
from urllib.request import HTTPCookieProcessor

from smoke import Session


def cookies(session):
    return next(h.cookiejar for h in session.http.handlers if isinstance(h, HTTPCookieProcessor))


def main(org, concurrency, repeats):
    owner, admin = Session(), Session()
    owner.login("client@demo.local")
    admin.login("admin@demo.local")
    now = datetime.now(timezone.utc)
    paths = [
        (admin, "/schedule?" + urlencode({"from":now.isoformat(),"to":(now+timedelta(days=1)).isoformat()})),
        (admin, "/schedule/health"),
        (owner, f"/organizations/{org}/workload"),
    ]
    baseline = owner.call(paths[2][1])
    assert baseline["eligible_workers"] == 1000, baseline
    assert baseline["booked_workers"] == 200 and baseline["single_jobs"] == 400 and baseline["crew_jobs"] == 50, baseline
    assert len(admin.call(paths[1][1])["visits"]) == 500
    def lane(index):
        clients = {}
        for template in [admin,owner]:
            s = Session()
            for item in cookies(template):
                cookies(s).set_cookie(copy(item))
            clients[template] = s
        values=[]
        for i in range(repeats):
            path_index=(index+i)%len(paths)
            template,path=paths[path_index]
            start=perf_counter()
            result=clients[template].call(path)
            elapsed=(perf_counter()-start)*1000
            assert isinstance(result,dict)
            values.append((path_index,elapsed))
        return values
    start=perf_counter()
    with ThreadPoolExecutor(max_workers=concurrency) as pool:
        results=[value for values in pool.map(lane,range(concurrency)) for value in values]
    print(f"PASS: {len(results)} requests, {concurrency} lanes, {len(results)/(perf_counter()-start):.1f} req/s; 1000 workers, 10400 orders, 50 crew bookings, 500 active worker reservations")
    for idx,(_,path) in enumerate(paths):
        values=sorted(ms for i,ms in results if i==idx)
        if values:
            print(f"{path.split('?')[0]}: n={len(values)} p50={values[ceil(.5*len(values))-1]:.1f} ms p95={values[ceil(.95*len(values))-1]:.1f} ms")


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--organization-id",required=True,type=int)
    parser.add_argument("--concurrency",type=int,default=8)
    parser.add_argument("--repeats",type=int,default=12)
    args=parser.parse_args()
    if not 1<=args.concurrency<=32 or not 1<=args.repeats<=100:
        parser.error("Use 1–32 lanes and 1–100 requests per lane")
    main(args.organization_id,args.concurrency,args.repeats)
