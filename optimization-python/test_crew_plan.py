import itertools
import random
import unittest

from crew_plan import CrewCandidate, find_crew


class CrewPlanTests(unittest.TestCase):
    def test_requires_common_provider_and_time(self):
        candidates = [
            CrewCandidate(1, 1, 10, 20, 100, 1),
            CrewCandidate(1, 2, 21, 30, 100, 1),
            CrewCandidate(2, 1, 10, 20, 90, 1),
            CrewCandidate(2, 3, 15, 20, 80, 1),
        ]
        self.assertEqual(find_crew(2, candidates), {
            "provider_id": 2, "worker_ids": [1, 3], "start": 15, "score": 338,
        })
        self.assertIsNone(find_crew(3, candidates))

    def test_rejects_duplicate_members_and_invalid_intervals(self):
        c = CrewCandidate(1, 1, 10, 20, 100, 1)
        with self.assertRaises(ValueError):
            find_crew(2, [c, c])
        with self.assertRaises(ValueError):
            find_crew(2, [CrewCandidate(1, 1, 20, 10, 100, 1)])

    def test_matches_exhaustive_search(self):
        rng = random.Random(603)
        for _ in range(150):
            candidates = [
                CrewCandidate(p, w, start := rng.randint(1, 15),
                              start + rng.randint(0, 10), rng.randint(0, 100), rng.randint(0, 50))
                for p in (1, 2, 3) for w in range(1, 7)
            ]
            size = rng.randint(2, 4)
            keys = []
            for group in itertools.combinations(candidates, size):
                if len({c.provider_id for c in group}) != 1:
                    continue
                start = max(c.earliest for c in group)
                if start <= min(c.latest for c in group):
                    keys.append((-sum(c.score for c in group), start,
                                 group[0].provider_id, sorted(c.worker_id for c in group)))
            result = find_crew(size, candidates)
            if not keys:
                self.assertIsNone(result)
            else:
                self.assertEqual((-result["score"], result["start"], result["provider_id"],
                                  sorted(result["worker_ids"])), min(keys))

class CrewPositionTests(unittest.TestCase):
    def test_multi_skill_master_does_not_fill_two_positions(self):
        candidates = [
            CrewCandidate(1,1,10,20,99,1,("electrical","plumbing")),
            CrewCandidate(1,2,10,20,80,1,("electrical",)),
            CrewCandidate(2,3,10,20,100,1,("plumbing",)),
        ]
        result=find_crew(2,candidates,["electrical","plumbing"])
        self.assertEqual(result["worker_ids"],[2,1])
        self.assertIsNone(find_crew(2,candidates[:1],["electrical","plumbing"]))

    def test_heterogeneous_matches_exhaustive_search(self):
        rng=random.Random(231)
        skills=["general","electrical","plumbing","cleaning"]
        for _ in range(120):
            size=rng.randint(2,4)
            required=rng.choices(skills,k=size)
            candidates=[
                CrewCandidate(p,w,start:=rng.randint(1,15),start+rng.randint(0,12),
                    rng.randint(0,100),rng.randint(0,40),tuple(rng.sample(skills,rng.randint(1,4))))
                for p in (1,2) for w in range(1,7)
            ]
            best=None
            for provider in (1,2):
                for ordered in itertools.permutations([c for c in candidates if c.provider_id==provider],size):
                    if any(skill not in c.skills for skill,c in zip(required,ordered)):
                        continue
                    start=max(c.earliest for c in ordered)
                    if start>min(c.latest for c in ordered):
                        continue
                    key=(-sum(c.score for c in ordered),start,provider,tuple(c.worker_id for c in ordered))
                    if best is None or key<best: best=key
            actual=find_crew(size,candidates,required)
            if actual is None: self.assertIsNone(best)
            else: self.assertEqual((-actual["score"],actual["start"],actual["provider_id"],tuple(actual["worker_ids"])),best)


if __name__ == "__main__":
    unittest.main()


class WorkloadTests(unittest.TestCase):
    def test_equal_candidates_prefer_less_reserved_time(self):
        candidates = [
            CrewCandidate(1, 1, 60, 120, 90, 10, ("general",), 180),
            CrewCandidate(1, 2, 60, 120, 90, 10, ("general",), 0),
            CrewCandidate(1, 3, 60, 120, 90, 10, ("electrical",), 0),
        ]
        result = find_crew(2, candidates, ["general", "electrical"])
        self.assertEqual(result["worker_ids"], [2, 3])
        self.assertEqual(result["score"], 340)

    def test_common_later_window(self):
        candidates = [
            CrewCandidate(1, 1, 10, 50, 90, 1, windows=(
                {"earliest": 10, "latest": 20}, {"earliest": 40, "latest": 50})),
            CrewCandidate(1, 2, 25, 47, 90, 1, windows=(
                {"earliest": 25, "latest": 30}, {"earliest": 45, "latest": 47})),
        ]
        self.assertEqual(find_crew(2, candidates)["start"], 45)
        self.assertIsNone(find_crew(2,[candidates[0],CrewCandidate(1,2,25,30,90,1)]))
