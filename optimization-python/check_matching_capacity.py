"""Repeatable synthetic check at the current route-planner input limit.

This measures only the local optimizer, not database, routing or HTTP traffic.
"""
import json
from collections import Counter
from time import perf_counter

from main import RouteInput, plan_route


def main():
    orders = list(range(1, 26))
    features = {
        "qualification": 100, "eta_minutes": 5, "rating": 80,
        "experience": 1, "recent_jobs": 0, "successful": 0,
        "decided": 0, "on_time": 0, "arrivals": 0, "reserved_minutes": 0,
    }
    rows = [
        {"order_id": order, "executor_id": worker, "earliest": 1000,
         "latest": 1150, "duration": 30, "features": features}
        for order in orders for worker in range(1, 31)
    ]
    travel = [[0 if a == b else 10 for b in orders] for a in orders]
    started = perf_counter()
    result = plan_route(RouteInput(order_ids=orders, candidates=rows, travel_minutes=travel))
    elapsed = perf_counter() - started
    counts = Counter(a["executor_id"] for a in result["assignments"])
    report = {
        "status": result["status"], "orders": len(orders), "candidate_pairs": len(rows),
        "assigned": len(result["assignments"]), "max_new_jobs_per_worker": max(counts.values(), default=0),
        "elapsed_seconds": round(elapsed, 2),
    }
    print(json.dumps(report, indent=2))
    if result["status"] not in {"OPTIMAL", "FEASIBLE"} or report["assigned"] != len(orders):
        raise SystemExit("Synthetic coverage check failed; inspect solver resources and time limit")
    if len(result["scores"]) != len(rows) or not all("availability" in row["factors"] for row in result["scores"]):
        raise SystemExit("Incomplete candidate explanations")


if __name__ == "__main__":
    main()
