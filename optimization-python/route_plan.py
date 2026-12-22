"""Bounded shift scheduling with travel-dependent separation of service slots."""
from collections import defaultdict
from itertools import combinations

from ortools.sat.python import cp_model

from matching import Features, POLICY_VERSION, score

BUFFER = 5
# Cost of each pair of new appointments assigned to the same person (score points).
# This is a soft tie-break, not a cap on jobs or a change to eligibility.
CONCENTRATION_COST = 150


def schedule(order_ids, rows, travel, learned_model=None):
    if (len(set(order_ids)) != len(order_ids) or not 1 <= len(order_ids) <= 25
            or len(travel) != len(order_ids)
            or any(len(row) != len(order_ids)
                   or any(v is not None and not 0 <= v <= 1440 for v in row)
                   for row in travel)):
        raise ValueError("Invalid route matrix")
    indices = {order_id: i for i, order_id in enumerate(order_ids)}
    model = cp_model.CpModel()
    by_order = defaultdict(list)
    by_worker = defaultdict(list)
    candidates = {}
    scores = []
    objective = []
    epoch = min((row["earliest"] for row in rows), default=0)
    # Maximizing coverage dominates utility; utility dominates total waiting.
    horizon = 2880
    utility_weight = len(order_ids) * horizon + 1
    max_concentration = CONCENTRATION_COST * len(order_ids) * (len(order_ids) - 1) // 2
    coverage_weight = (len(order_ids) * 10000 + max_concentration + 1) * utility_weight
    for row in rows:
        order_id, worker_id = row["order_id"], row["executor_id"]
        key = (order_id, worker_id)
        provider_id = row.get("provider_id", 0)
        if not isinstance(provider_id, int) or provider_id < 0:
            raise ValueError("Invalid provider identity")
        lo, hi, duration = row["earliest"] - epoch, row["latest"] - epoch, row["duration"]
        if (order_id not in indices or worker_id <= 0 or key in candidates
                or not 0 <= lo <= hi <= horizon or not 15 <= duration <= 480):
            raise ValueError("Invalid candidate slot")
        windows = row.get("windows") or [{"earliest": row["earliest"], "latest": row["latest"]}]
        intervals = [(w["earliest"] - epoch, w["latest"] - epoch) for w in windows]
        if (len(intervals) > 97 or any(not lo <= a <= b <= hi for a, b in intervals)
                or any(right[0] <= left[1] for left, right in zip(intervals, intervals[1:]))):
            raise ValueError("Invalid candidate windows")
        utility, factors = score(Features(**row["features"]), learned_model)
        scores.append({"order_id": order_id, "executor_id": worker_id,
                       "score": utility, "factors": factors, "provider_id": provider_id})
        chosen = model.NewBoolVar(f"use_{order_id}_{worker_id}")
        start = model.NewIntVar(0, hi, f"start_{order_id}_{worker_id}")
        model.AddLinearExpressionInDomain(start, cp_model.Domain.FromIntervals(intervals)).OnlyEnforceIf(chosen)
        model.Add(start == 0).OnlyEnforceIf(chosen.Not())
        item = (order_id, chosen, start, duration)
        by_order[order_id].append(chosen)
        by_worker[worker_id].append(item)
        candidates[key] = (chosen, start, utility, provider_id)
        objective.append((coverage_weight + utility_weight * utility) * chosen - start)
    for choices in by_order.values():
        model.AddAtMostOne(choices)
    for worker_id, jobs in by_worker.items():
        # A convex penalty discourages piling equally suitable work onto
        # one person. One extra covered order still dominates ALL soft costs.
        if len(jobs) > 1:
            count = model.NewIntVar(0, len(jobs), f"count_{worker_id}")
            model.Add(count == sum(job[1] for job in jobs))
            penalties = [CONCENTRATION_COST * n * (n - 1) // 2 for n in range(len(jobs) + 1)]
            concentration = model.NewIntVar(0, penalties[-1], f"concentration_{worker_id}")
            model.AddElement(count, penalties, concentration)
            objective.append(-utility_weight * concentration)
        for (a, use_a, start_a, dur_a), (b, use_b, start_b, dur_b) in combinations(jobs, 2):
            ab, ba = travel[indices[a]][indices[b]], travel[indices[b]][indices[a]]
            if ab is None and ba is None:
                model.AddBoolOr([use_a.Not(), use_b.Not()])
                continue
            if ab is None:
                model.Add(start_a >= start_b + dur_b + ba + BUFFER).OnlyEnforceIf([use_a, use_b])
            elif ba is None:
                model.Add(start_b >= start_a + dur_a + ab + BUFFER).OnlyEnforceIf([use_a, use_b])
            else:
                forward = model.NewBoolVar(f"before_{a}_{b}_{len(objective)}")
                model.Add(start_b >= start_a + dur_a + ab + BUFFER).OnlyEnforceIf([use_a, use_b, forward])
                model.Add(start_a >= start_b + dur_b + ba + BUFFER).OnlyEnforceIf([use_a, use_b, forward.Not()])
    model.Maximize(sum(objective))
    solver = cp_model.CpSolver()
    solver.parameters.max_time_in_seconds = 3
    solver.parameters.num_search_workers = 4
    status = solver.Solve(model)
    assignments = []
    if status in (cp_model.OPTIMAL, cp_model.FEASIBLE):
        for (order_id, worker_id), (chosen, start, utility, provider_id) in candidates.items():
            if solver.Value(chosen):
                assignments.append({"order_id": order_id, "executor_id": worker_id,
                                    "penalty": 10000 - utility, "provider_id": provider_id,
                                    "start_minute": epoch + solver.Value(start)})
    policy = POLICY_VERSION if learned_model is None else f"{POLICY_VERSION}+{learned_model.version}"
    return {"status": solver.StatusName(status), "policy_version": policy + "-route",
            "assignments": assignments, "scores": scores}
