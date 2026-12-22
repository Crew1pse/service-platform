"""Constrained batch assignment. Costs are integer penalty points, not currency."""
from dataclasses import dataclass
from typing import Sequence


@dataclass(frozen=True)
class Candidate:
    order_id: int
    executor_id: int
    eta_minutes: int
    rating: int  # 0..100
    load: int  # 0..100
    cost_points: int
    eligible: bool = True


def penalty(candidate: Candidate, weights: Sequence[int]) -> int:
    return sum(a * b for a, b in zip(weights, (
        candidate.eta_minutes, 100 - candidate.rating,
        candidate.load, candidate.cost_points)))


def assign(order_ids: list[int], candidates: list[Candidate], weights: list[int],
           timeout: float = 3.0) -> dict:
    from ortools.sat.python import cp_model

    if not order_ids or any(i <= 0 for i in order_ids) or len(set(order_ids)) != len(order_ids) or len(order_ids) > 200:
        raise ValueError('Expected 1..200 unique orders')
    if len(weights) != 4 or any(not 0 <= w <= 100 for w in weights) or not any(weights):
        raise ValueError('Expected four weights in 0..100, at least one positive')
    if not 0 < timeout <= 10 or len(candidates) > 10000:
        raise ValueError('Invalid optimization limits')
    orders = set(order_ids)
    edges = {}
    for c in candidates:
        key = (c.order_id, c.executor_id)
        if key in edges or c.order_id not in orders or c.executor_id <= 0:
            raise ValueError('Duplicate or unknown candidate')
        if not (0 <= c.eta_minutes <= 1440 and 0 <= c.rating <= 100 and
                0 <= c.load <= 100 and 0 <= c.cost_points <= 10000):
            raise ValueError('Candidate metrics outside bounds')
        edges[key] = c
    model = cp_model.CpModel()
    variables = {key: model.NewBoolVar(f'a_{key[0]}_{key[1]}')
                 for key, c in sorted(edges.items()) if c.eligible}
    missed = {i: model.NewBoolVar(f'missed_{i}') for i in order_ids}
    by_order = {i: [] for i in order_ids}
    by_executor = {}
    for (i, j), var in variables.items():
        by_order[i].append(var)
        by_executor.setdefault(j, []).append(var)
    for i, group in by_order.items():
        model.Add(sum(group) + missed[i] == 1)
    for group in by_executor.values():
        model.AddAtMostOne(group)
    costs = {key: penalty(edges[key], weights) for key in variables}
    # One additional assignment dominates every possible secondary cost difference.
    big = len(order_ids) * max(costs.values(), default=0) + 1
    model.Minimize(big * sum(missed.values()) + sum(costs[k] * v for k, v in variables.items()))
    solver = cp_model.CpSolver()
    solver.parameters.max_time_in_seconds = timeout
    solver.parameters.num_search_workers = 1
    status = solver.Solve(model)
    if status not in (cp_model.OPTIMAL, cp_model.FEASIBLE):
        return {'status': solver.StatusName(status), 'assignments': [], 'unassigned': order_ids}
    selected = [{'order_id': i, 'executor_id': j, 'penalty': costs[i, j]}
                for (i, j), v in variables.items() if solver.Value(v)]
    return {'status': solver.StatusName(status), 'assignments': selected,
            'unassigned': [i for i in order_ids if solver.Value(missed[i])],
            'total_penalty': sum(a['penalty'] for a in selected)}
