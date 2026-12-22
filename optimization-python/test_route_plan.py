import unittest

from route_plan import schedule


def candidate(order, worker=1, earliest=1000, latest=1120):
    return {"order_id": order, "executor_id": worker, "earliest": earliest, "latest": latest,
            "duration": 30, "features": {"qualification": 100, "eta_minutes": 5, "rating": 80,
            "experience": 1, "recent_jobs": 0, "successful": 0, "decided": 0, "on_time": 0, "arrivals": 0}}


class RouteTests(unittest.TestCase):
    def test_multiple_visits(self):
        result = schedule([1, 2, 3], [candidate(i) for i in [1, 2, 3]],
                          [[0, 10, 10], [10, 0, 10], [10, 10, 0]])
        jobs = sorted(result["assignments"], key=lambda a: a["start_minute"])
        self.assertEqual(len(jobs), 3)
        self.assertTrue(all(b["start_minute"] - a["start_minute"] >= 45 for a, b in zip(jobs, jobs[1:])))

    def test_same_time_uses_second_worker(self):
        result = schedule([1, 2], [candidate(1, earliest=1000, latest=1000),
                                   candidate(2, earliest=1000, latest=1000),
                                   candidate(2, 2, earliest=1000, latest=1000)], [[0, 1], [1, 0]])
        self.assertEqual({a["executor_id"] for a in result["assignments"]}, {1, 2})

    def test_equivalent_resources_share_new_work(self):
        rows = [candidate(order, worker) for order in (1, 2) for worker in (1, 2)]
        result = schedule([1, 2], rows, [[0, 10], [10, 0]])
        self.assertEqual(len(result["assignments"]), 2)
        self.assertEqual({a["executor_id"] for a in result["assignments"]}, {1, 2})

    def test_coverage_takes_priority_over_concentration(self):
        rows = [candidate(i, 1, 1000, 1220) for i in (1, 2, 3)]
        result = schedule([1, 2, 3], rows, [[0, 1, 1], [1, 0, 1], [1, 1, 0]])
        self.assertEqual(len(result["assignments"]), 3)

    def test_current_load_breaks_equal_single_order_scores(self):
        busy = candidate(1, 1)
        busy["features"]["reserved_minutes"] = 600
        free = candidate(1, 2)
        free["features"]["reserved_minutes"] = 0
        result = schedule([1], [busy, free], [[0]])
        self.assertEqual(result["assignments"][0]["executor_id"], 2)

    def test_asymmetric_route(self):
        result = schedule([1, 2], [candidate(1), candidate(2)], [[0, None], [8, 0]])
        jobs = sorted(result["assignments"], key=lambda a: a["start_minute"])
        self.assertEqual([a["order_id"] for a in jobs], [2, 1])
        self.assertGreaterEqual(jobs[1]["start_minute"]-jobs[0]["start_minute"], 43)

    def test_impossible_overlap(self):
        result = schedule([1, 2], [candidate(1, latest=1000), candidate(2, latest=1000)], [[0, 0], [0, 0]])
        self.assertEqual(len(result["assignments"]), 1)

    def test_same_person_under_different_providers(self):
        rows = [dict(candidate(1, earliest=1000, latest=1000), provider_id=101),
                dict(candidate(2, earliest=1000, latest=1000), provider_id=202)]
        result = schedule([1, 2], rows, [[0, 0], [0, 0]])
        self.assertEqual(len(result["assignments"]), 1)
        selected = result["assignments"][0]
        self.assertEqual(selected["provider_id"], rows[selected["order_id"]-1]["provider_id"])

    def test_duplicate_resource_with_alternate_brand_is_rejected(self):
        rows = [dict(candidate(1), provider_id=101), dict(candidate(1), provider_id=202)]
        with self.assertRaises(ValueError):
            schedule([1], rows, [[0]])

    def test_invalid_matrix(self):
        with self.assertRaises(ValueError):
            schedule([1, 2], [], [[0]])

    def test_disjoint_windows_never_schedule_in_fixed_visit(self):
        row = dict(candidate(1, earliest=1000, latest=1100),
                   windows=[{"earliest": 1000, "latest": 1000}, {"earliest": 1100, "latest": 1100}])
        other = candidate(2, earliest=1000, latest=1000)
        result = schedule([1, 2], [row, other], [[0, 0], [0, 0]])
        assignments = {a["order_id"]: a["start_minute"] for a in result["assignments"]}
        self.assertEqual(assignments, {1: 1100, 2: 1000})

    def test_overlapping_windows_rejected(self):
        row = dict(candidate(1), windows=[{"earliest": 1000, "latest": 1050},
                                        {"earliest": 1049, "latest": 1100}])
        with self.assertRaises(ValueError):
            schedule([1], [row], [[0]])
