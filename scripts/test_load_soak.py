import unittest
from load_soak import percentile, summarize


class SoakStatisticsTest(unittest.TestCase):
    def test_percentile_nearest_rank(self):
        self.assertIsNone(percentile([], .95))
        self.assertEqual(percentile([5], .95), 5)
        self.assertEqual(percentile([10, 2, 1, 5], .5), 2)
        self.assertEqual(percentile(list(range(1, 101)), .95), 95)

    def test_errors_counted_and_not_hidden_by_latency(self):
        groups = summarize([("read", 1, True), ("read", 100, False), ("write", 5, False)])
        self.assertEqual(groups["read"]["requests"], 2)
        self.assertEqual(groups["read"]["errors"], 1)
        self.assertEqual(groups["read"]["p95_ms"], 1)
        self.assertIsNone(groups["write"]["p95_ms"])
        self.assertEqual(groups["write"]["errors"], 1)


if __name__ == "__main__":
    unittest.main()
