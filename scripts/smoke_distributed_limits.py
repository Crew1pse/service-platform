"""Two running demo API instances, same DB, API_READ_LIMIT=5/API_WRITE_LIMIT=3.
Run against a fresh database. Use separate ports, same hostname.
"""
import json
import os
import urllib.error
import urllib.request
from http.cookiejar import CookieJar

PASSWORD=os.getenv("DEMO_PASSWORD","LocalDemo123!")
BASE=[os.getenv("PLATFORM_URL","http://127.0.0.1:8080"),os.getenv("SECOND_API_URL","http://127.0.0.1:18081")]


class Session:
    def __init__(self):
        self.http=urllib.request.build_opener(urllib.request.HTTPCookieProcessor(CookieJar()))

    def call(self, replica, path, method="GET", body=None, expected=200):
        req=urllib.request.Request(BASE[replica]+"/api/v1"+path, method=method,
             data=None if body is None else json.dumps(body).encode(),
             headers={"Content-Type":"application/json","X-Platform-Request":"1"})
        try:
            response=self.http.open(req,timeout=10)
        except urllib.error.HTTPError as error:
            response=error
        with response:
            data=response.read()
            assert response.code==expected,(replica,path,response.code,expected,data)
            if expected==429:assert response.headers.get("Retry-After")=="60"
            return json.loads(data) if data else None

    def login(self,replica,email):
        return self.call(replica,"/login","POST",{"email":email,"password":PASSWORD})


def main():
    client,worker,admin,guest=[Session() for _ in range(4)]
    client.login(0,"client@demo.local")
    worker.login(1,"executor@demo.local")
    admin.login(0,"admin@demo.local")
    for i in range(5):client.call(i%2,"/me")
    client.call(1,"/me",expected=429)
    worker.call(0,"/me")
    worker.call(1,"/admin/operations",expected=403)
    for i in range(3):worker.call(i%2,"/availability","PUT",{"online":bool(i%2)})
    worker.call(1,"/availability","PUT",{"online":True},429)
    # Quotas are isolated between accounts and shared between replicas.
    worker.call(0,"/logout","POST")
    worker.call(1,"/me",expected=401)
    for i in range(2):
        report=admin.call(i,"/admin/operations")
        assert "pool" in report and "queue" in report and "regions" in report
    assert admin.call(1,"/admin/operations")["rate_limited"]>=2
    for i in range(2):
        guest.call(i,"/health/live")
        guest.call(i,"/health")
    for i in range(20):
        target = "quota-target@example.test" if i % 2 == 0 else " QUOTA-TARGET@EXAMPLE.TEST "
        guest.call(i % 2, "/login", "POST", {"email": target, "password": "IntentionallyWrong123!"}, 401)
    guest.call(1, "/login", "POST", {"email": "quota-target@example.test", "password": "IntentionallyWrong123!"}, 429)
    guest.call(0, "/login", "POST", {"email": "independent-target@example.test", "password": "IntentionallyWrong123!"}, 401)
    print("PASS: shared read/write and login-target quotas, separate accounts, logout, role restriction, liveness and readiness")


if __name__=="__main__":
    main()
