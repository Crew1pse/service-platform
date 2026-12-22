import unittest
from assignment import Candidate, assign, penalty

class AssignmentTests(unittest.TestCase):
    def test_penalty(self):
        self.assertEqual(penalty(Candidate(1, 1, 10, 90, 20, 5), [1, 1, 1, 1]), 45)

    def test_capacity_and_eligibility(self):
        result = assign([1, 2, 3], [Candidate(1, 1, 1, 100, 0, 0),
            Candidate(2, 1, 2, 100, 0, 0), Candidate(2, 2, 4, 100, 0, 0),
            Candidate(3, 3, 0, 100, 0, 0, False)], [1, 1, 1, 1])
        self.assertEqual(result['unassigned'], [3])
        self.assertEqual(len(result['assignments']), 2)
        self.assertEqual(result['total_penalty'], 5)



class SolverRegressionTests(unittest.TestCase):
    def test_empty_candidates(self):
        result = assign([1, 2], [], [40, 20, 0, 0])
        self.assertEqual(result["unassigned"], [1, 2])
        self.assertEqual(result["assignments"], [])

    def test_global_solution_beats_local_greedy(self):
        result = assign([1, 2], [
            Candidate(1, 1, 1, 100, 0, 0), Candidate(1, 2, 2, 100, 0, 0),
            Candidate(2, 1, 2, 100, 0, 0), Candidate(2, 2, 99, 100, 0, 0),
        ], [1, 0, 0, 0])
        self.assertEqual(result["status"], "OPTIMAL")
        self.assertEqual(result["total_penalty"], 4)

    def test_duplicate_pair_rejected(self):
        edge = Candidate(1, 2, 1, 100, 0, 0)
        with self.assertRaises(ValueError):
            assign([1], [edge, edge], [1, 0, 0, 0])

if __name__ == '__main__':
    unittest.main()
