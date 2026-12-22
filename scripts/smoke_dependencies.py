"""Health of real dependencies, including a worker ping through Redis."""
from time import monotonic, sleep

from smoke import Session


def main():
    admin, client = Session(), Session()
    admin.login("admin@demo.local")
    client.login("client@demo.local")
    client.call("/admin/integrations", expected=403)
    required = {"PostgreSQL", "Python / FastAPI", "Redis", "Celery"}
    deadline = monotonic() + 30
    while True:
        states = {item["name"]: item["status"] for item in admin.call("/admin/integrations")}
        missing = {name: states.get(name, "missing") for name in required if states.get(name) != "healthy"}
        if not missing:
            break
        if monotonic() >= deadline:
            raise RuntimeError(f"Dependencies not ready: {missing}")
        sleep(1)
    result = admin.call("/optimization/demo", "POST", {"costs": [[1, 50], [50, 2]]})
    assert result["total_cost"] == 3, result
    assert {(a["order_index"], a["executor_index"]) for a in result["assignments"]} == {(0, 0), (1, 1)}
    print("PASS: real PostgreSQL, FastAPI, Redis PING, live Celery worker, role access, and optimal assignment")


if __name__ == "__main__":
    main()
