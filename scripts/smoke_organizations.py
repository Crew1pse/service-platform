"""Organization and tenant isolation tests. Use only a disposable demo database."""
from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4
from smoke import Session

def main():
    owner, master, other, admin = [Session() for _ in range(4)]
    owner.login("client@demo.local")
    worker = master.login("executor@demo.local")
    other.login("executor2@demo.local")
    admin.login("admin@demo.local")
    tag = uuid4().hex[:8]
    a = owner.call("/organizations", "POST", {"kind": "company", "name": "Company A "+tag}, 201)["id"]
    b = other.call("/organizations", "POST", {"kind": "company", "name": "Company B "+tag}, 201)["id"]
    A, B = f"/organizations/{a}", f"/organizations/{b}"
    owner.call(B, expected=404)
    master.call(A, expected=404)
    admin.call(A, expected=404)
    admin.call("/organizations", "POST", {"kind":"company","name":"Admin"}, 403)
    owner.call("/admin/organizations", expected=403)
    assert a in [o["id"] for o in admin.call("/admin/organizations")["items"]]
    owner.call("/organizations", "POST", {"kind":"independent_team","name":"Forbidden"}, 403)
    inv = owner.call(A+"/invitations","POST",{"email":"executor@demo.local","role":"master"},201)["id"]
    owner.call(A+"/invitations","POST",{"email":"executor@demo.local","role":"master"},409)
    assert inv in [i["id"] for i in master.call("/organizations/invitations")["items"]]
    decision = f"/organizations/invitations/{inv}/decision"
    other.call(decision,"POST",{"accept":True},404)
    second = Session()
    second.login("executor@demo.local")
    def accept(s):
        try:
            s.call(decision,"POST",{"accept":True})
            return True
        except RuntimeError as err:
            assert ": 404, expected" in str(err), err
            return False
    with ThreadPoolExecutor(max_workers=2) as pool:
        assert sorted(pool.map(accept,[master,second])) == [False, True]
    assert master.call(A)["role"] == "master"
    assert owner.call(A)["member_count"] == 2
    assert all("email" not in m for m in master.call(A+"/members")["items"])
    master.call(A+"/teams","POST",{"name":"Forbidden"},403)
    master.call(A+"/invitations",expected=403)
    owner.call(A+"/archive","POST",expected=409)
    team = owner.call(A+"/teams","POST",{"name":"Installation"},201)["id"]
    owner.call(A+"/teams","POST",{"name":"installation"},409)
    team2 = other.call(B+"/teams","POST",{"name":"Installation"},201)["id"]
    T = A+f"/teams/{team}"
    owner.call(A+f"/teams/{team2}/members",expected=404)
    owner.call(T+"/members","POST",{"email":"executor2@demo.local","role":"leader"},400)
    owner.call(T+"/members","POST",{"email":"executor@demo.local","role":"leader"})
    assert master.call(T+"/members")["items"][0]["role"] == "leader"
    inv2 = other.call(B+"/invitations","POST",{"email":"executor@demo.local","role":"master"},201)["id"]
    master.call(f"/organizations/invitations/{inv2}/decision","POST",{"accept":True})
    assert {a,b} <= {o["id"] for o in master.call("/organizations")["items"]}
    assert other.call(B)["member_count"] == 2
    owner.call(A+f"/members/{worker['id']}","PATCH",{"role":"manager"})
    assert master.call(A)["role"] == "manager"
    master.call(A+"/invitations","POST",{"email":"executor2@demo.local","role":"accountant"},403)
    pending = master.call(A+"/invitations","POST",{"email":"executor2@demo.local","role":"master"},201)["id"]
    master.call(A+f"/invitations/{pending}","DELETE")
    other.call(f"/organizations/invitations/{pending}/decision","POST",{"accept":True},404)
    owner.call(A+f"/members/{worker['id']}","DELETE")
    master.call(A,expected=404)
    assert not owner.call(T+"/members")["items"]
    assert master.call(B)["role"] == "master"
    owner.call(T,"DELETE")
    owner.call(T+"/members",expected=404)
    owner.call(A+"/archive","POST")
    owner.call(A,expected=404)
    master.call(B+"/leave","POST")
    other.call(B+"/archive","POST")
    assert a not in [o["id"] for o in owner.call("/organizations")["items"]]
    # Two independent teams: one active membership per account.
    solo = master.call("/team","POST",{"name":"Independent "+tag},201)["id"]
    another = other.call("/organizations","POST",{"kind":"independent_team","name":"Other "+tag},201)["id"]
    master.call("/team","POST",{"name":"Duplicate"},409)
    attempt = other.call(f"/organizations/{another}/invitations","POST",{"email":"executor@demo.local","role":"master"},201)["id"]
    master.call(f"/organizations/invitations/{attempt}/decision","POST",{"accept":True},409)
    assert master.call("/team")["team"]["id"] == solo
    master.call("/team/leave","POST")
    master.call(f"/organizations/invitations/{attempt}/decision","POST",{"accept":True})
    assert master.call("/team")["team"]["id"] == another
    master.call("/team/leave","POST")
    other.call("/team/leave","POST")
    # Verify a second page uses a stable cursor instead of OFFSET.
    created = [owner.call("/organizations","POST",{"kind":"company","name":f"Page {tag} {n}"},201)["id"] for n in range(32)]
    page = owner.call("/organizations")
    assert len(page["items"]) == 30 and page["next_after_id"]
    tail = owner.call("/organizations?after_id="+str(page["next_after_id"]))
    assert [o["id"] for o in page["items"]+tail["items"]] == created
    assert tail["next_after_id"] == 0
    owner.call("/organizations?after_id=-1",expected=400)
    for oid in created:
        owner.call(f"/organizations/{oid}/archive","POST")
    print("PASS: role rules, tenant isolation, concurrent acceptance, multiple companies, team roster, unique brigade, archive, legacy adapter, keyset pagination")

if __name__ == "__main__":
    main()
