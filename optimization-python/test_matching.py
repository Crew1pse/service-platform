import unittest

from dataclasses import replace

from matching import FEATURE_NAMES, WEIGHTS, Features, Model, match, score
from text_analysis import analyze
from train_matching import train


def feature(eta=15, rating=90, qualification=100):
    return Features(qualification, eta, rating, 5, 2, 8, 10, 7, 9)


class MatchingTests(unittest.TestCase):
    def test_scoring_and_priors(self):
        good, factors = score(feature())
        poor, _ = score(feature(eta=120, rating=50))
        self.assertGreater(good, poor)
        self.assertEqual(len(factors), 8)
        cold = Features(90, 0, 80, 0, 0, 0, 0, 0, 0).factors()
        self.assertEqual(cold["reliability"], 80)
        self.assertEqual(cold["punctuality"], 80)
        self.assertEqual(cold["experience"], 50)

    def test_reserved_minutes_affect_only_policy_availability(self):
        unknown = feature()
        free = replace(unknown, reserved_minutes=0)
        booked = replace(unknown, reserved_minutes=300)
        full = replace(unknown, reserved_minutes=600)
        self.assertEqual(sum(WEIGHTS.values()), 100)
        self.assertEqual(free.factors(), full.factors())
        self.assertEqual(tuple(free.factors()), FEATURE_NAMES)
        self.assertEqual(score(free)[1]["availability"], 100)
        self.assertEqual(score(unknown)[1]["availability"], 50)
        self.assertEqual(score(booked)[1]["availability"], 50)
        self.assertEqual(score(full)[1]["availability"], 0)
        self.assertEqual(score(free)[0] - score(full)[0], 1000)
        self.assertGreater(score(free)[0], score(booked)[0])

    def test_schema_one_model_remains_compatible(self):
        model = Model(tuple(1.0 for _ in FEATURE_NAMES), -2.0, "legacy")
        free = replace(feature(), reserved_minutes=0)
        busy = replace(feature(), reserved_minutes=600)
        self.assertEqual(model.probability(free.policy_factors()), model.probability(busy.policy_factors()))
        self.assertEqual(score(free, model)[0] - score(busy, model)[0], 800)

    def test_invalid_load_rejected(self):
        for minutes in (-1, 601):
            with self.subTest(minutes=minutes), self.assertRaises(ValueError):
                score(replace(feature(), reserved_minutes=minutes))

    def test_global_assignment_not_greedy(self):
        from dataclasses import asdict
        rows = [
            {"order_id": 1, "executor_id": 10, "features": asdict(feature(eta=5))},
            {"order_id": 1, "executor_id": 11, "features": asdict(feature(eta=20))},
            {"order_id": 2, "executor_id": 10, "features": asdict(feature(eta=10))},
        ]
        result = match([1, 2], rows)
        self.assertEqual({(a["order_id"], a["executor_id"]) for a in result["assignments"]}, {(1,11),(2,10)})
        self.assertEqual(result["policy_version"], "rules-v2")

    def test_description(self):
        result = analyze("На кухне протекает труба под раковиной")
        self.assertEqual(result["skill"], "plumbing")
        self.assertEqual(result["competency"], "leaks")
        self.assertEqual(analyze("Помогите пожалуйста")["skill"], "")
        self.assertEqual(analyze("Почистить кухню и сделать уборку")["skill"], "cleaning")

    def test_training_refuses_empty_or_small_data(self):
        with self.assertRaises(ValueError):
            train({"schema_version": 1, "samples": []})

    def test_offline_training_on_synthetic_fixture(self):
        # Synthetic rows are used only for testing the trainer. They are
        # never included in the exported history or shipped as a model.
        from dataclasses import asdict
        samples = []
        for i in range(120):
            success = i % 2 == 0
            f = Features(100, 1, 100, 10, 0, 100, 100, 100, 100) if success else Features(80, 500, 0, 0, 30, 0, 100, 0, 100)
            samples.append({"features": asdict(f), "completed": success, "observed_at": f"{i:04d}"})
        result = train({"schema_version": 1, "samples": samples})
        self.assertLess(result["validation"]["brier"], result["validation"]["constant_baseline_brier"])


if __name__ == "__main__":
    unittest.main()
