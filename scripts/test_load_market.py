import unittest
from unittest.mock import Mock

from load_market import all_pages


class MarketPaginationTest(unittest.TestCase):
    def test_all_pages(self):
        client = Mock()
        client.call.side_effect = [
            {"items": [{"id": 1}, {"id": 2}], "next_after_id": 2},
            {"items": [{"id": 3}], "next_after_id": 0},
        ]
        self.assertEqual([v["id"] for v in all_pages(client, "/workers?paged=1")], [1, 2, 3])
        self.assertEqual(client.call.call_args.args[0], "/workers?paged=1&after_id=2")

    def test_repeated_row_rejected(self):
        client = Mock()
        client.call.side_effect = [
            {"items": [{"id": 1}], "next_after_id": 1},
            {"items": [{"id": 1}], "next_after_id": 0},
        ]
        with self.assertRaises(RuntimeError):
            all_pages(client, "/workers")

    def test_invalid_cursor_rejected(self):
        client = Mock()
        client.call.return_value = {"items": [{"id": 1}], "next_after_id": 2}
        with self.assertRaises(RuntimeError):
            all_pages(client, "/workers")
