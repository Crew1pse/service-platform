"""Prove actual results and queued-job recovery, not just worker ping."""
import argparse
import json
import os
from pathlib import Path
from time import monotonic, sleep
from uuid import uuid4

from smoke import Session
from verify_release import local_origin, read_state


def main(args):
    origin = local_origin(os.getenv("PLATFORM_URL", "http://localhost:8080"))
    if read_state(origin, "config").get("demo_mode") is not True:
        raise RuntimeError("Expected disposable demo API")
    admin, client = Session(), Session()
    admin.login("admin@demo.local")
    client.login("client@demo.local")
    matrix = {"costs": [[1, 50], [50, 2]], "request_key": uuid4().hex}
    if args.phase in ("basic", "prepare"):
        client.call("/optimization/jobs", "POST", matrix, 403)
        admin.call("/optimization/jobs", "POST", {"costs": [[1], [2]], "request_key": uuid4().hex}, 422)
        admin.call("/optimization/jobs", "POST", {"costs": [[1]]}, 422)
        admin.call("/optimization/jobs/" + str(uuid4()), expected=404)
        response = admin.call("/optimization/jobs", "POST", matrix, 202)
        job_id = response["job_id"]
        replay = admin.call("/optimization/jobs", "POST", matrix, 202)
        assert replay["job_id"] == job_id
        admin.call("/optimization/jobs", "POST", {**matrix, "costs": [[2, 50], [50, 2]]}, 409)
        client.call("/optimization/jobs/" + job_id, expected=403)
        if args.phase == "prepare":
            if admin.call("/optimization/jobs/" + job_id)["status"] != "queued":
                raise RuntimeError("Expected task queued with workers stopped")
            with args.state.open("x", encoding="utf-8") as file:
                json.dump({"origin": origin, "job_id": job_id}, file)
            print("PASS: actual queued job with worker stopped", flush=True)
            return
    else:
        state = json.loads(args.state.read_text(encoding="utf-8"))
        if state["origin"] != origin:
            raise RuntimeError("Origin changed")
        job_id = state["job_id"]
    deadline = monotonic()+60
    while monotonic() < deadline:
        job = admin.call("/optimization/jobs/" + job_id)
        if job["status"] == "completed":
            result = job["result"]
            if result["total_cost"] != 3 or {(a["order_index"], a["executor_index"]) for a in result["assignments"]} != {(0, 0), (1, 1)}:
                raise RuntimeError("Incorrect background result")
            if args.phase == "verify":
                args.state.unlink()
            print("PASS: worker executed optimum and result is accessible by admin", flush=True)
            return
        if job["status"] not in ("queued", "running"):
            raise RuntimeError("Background task did not complete: " + job["status"])
        sleep(.5)
    raise RuntimeError("Timed out waiting for background calculation")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    parser.add_argument("--state", type=Path)
    parser.add_argument("phase", choices=("basic", "prepare", "verify"))
    args = parser.parse_args()
    if args.phase != "basic" and not args.state:
        parser.error("--state is required")
    main(args)
