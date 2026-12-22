"""Small repeatable HTTP read-load check; not a production capacity estimate.
Run against a disposable local demo deployment. Does not create orders.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from math import ceil
from time import perf_counter

from smoke import Session


def run(concurrency, repeats):
    day=datetime.now(timezone.utc).date().isoformat()
    paths=["/finance","/organization-finance","/crew-requests",f"/admin/analytics?from={day}&to={day}"]
    # Reuse an authenticated session for each lane, avoiding login load in the
    # measurement. Separate cookie jars for independent concurrent HTTP clients.
    template=Session()
    template.login("admin@demo.local")
    from urllib.request import HTTPCookieProcessor
    from copy import copy
    source=next(h.cookiejar for h in template.http.handlers if isinstance(h,HTTPCookieProcessor))

    def lane(index):
        session=Session()
        jar=next(h.cookiejar for h in session.http.handlers if isinstance(h,HTTPCookieProcessor))
        for cookie in source:
            jar.set_cookie(copy(cookie))
        measurements=[]
        for i in range(repeats):
            path=paths[(index+i)%len(paths)]
            start=perf_counter()
            result=session.call(path)
            elapsed=(perf_counter()-start)*1000
            assert isinstance(result,dict)
            measurements.append((path,elapsed))
        return measurements
    start=perf_counter()
    with ThreadPoolExecutor(max_workers=concurrency) as pool:
        results=[item for batch in pool.map(lane,range(concurrency)) for item in batch]
    elapsed=perf_counter()-start
    print(f"PASS: {len(results)} requests, {concurrency} concurrent lanes, {len(results)/elapsed:.1f} req/s")
    for path in paths:
        samples=sorted(t for p,t in results if p==path)
        if samples:
            print(f"{path}: n={len(samples)}, p50={samples[ceil(len(samples)*.50)-1]:.1f} ms, "
                  f"p95={samples[ceil(len(samples)*.95)-1]:.1f} ms, max={samples[-1]:.1f} ms")


if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--concurrency",type=int,default=8)
    parser.add_argument("--repeats",type=int,default=25)
    args=parser.parse_args()
    if not 1<=args.concurrency<=32 or not 1<=args.repeats<=100:
        parser.error("Use 1–32 lanes and 1–100 requests per lane")
    run(args.concurrency,args.repeats)
